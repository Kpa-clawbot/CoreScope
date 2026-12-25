package users

import (
	"bytes"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// One test per invariant in relay_state.go's header, on both backends.

func testSecretBox(t *testing.T, b byte) *SecretBox {
	t.Helper()
	box, err := NewSecretBox(bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// newRelayTestStore is a store with a SecretBox, which Postgres needs for
// any credential.
func newRelayTestStore(t *testing.T, newTestStore storeFactory) (*Store, *fakeClock) {
	t.Helper()
	st, clk := newTestStore(t)
	st.SetSecretBox(testSecretBox(t, 1))
	return st, clk
}

func testEnrollment(analyzer string) *RelayEnrollment {
	return &RelayEnrollment{PublicOrigin: "https://scope.example.org", RelayOrigin: "https://relay.example.org",
		AnalyzerID: analyzer, SenderCredential: "cred-" + analyzer, Platforms: []string{"ios", "android"}}
}

func mustSetRelayState(t *testing.T, st *Store, expect int64, next RelayState, now time.Time) RelayState {
	t.Helper()
	got, err := st.SetRelayState(expect, next, now)
	if err != nil {
		t.Fatalf("SetRelayState(%d): %v", expect, err)
	}
	return got
}

func mustRelayState(t *testing.T, st *Store) RelayState {
	t.Helper()
	got, err := st.RelayState()
	if err != nil {
		t.Fatalf("RelayState: %v", err)
	}
	return got
}

// At most one row; the zero RelayState before it; compare-and-set on
// Revision, writing nothing on a conflict.
func TestRelayStateCompareAndSet(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newRelayTestStore(t, newTestStore)
		if got := mustRelayState(t, st); !reflect.DeepEqual(got, RelayState{}) {
			t.Fatalf("empty table: %+v", got)
		}
		if _, err := st.SetRelayState(1, RelayState{}, clk.Now()); !errors.Is(err, ErrRelayStateChanged) {
			t.Fatalf("expect 1 on an empty table: %v", err)
		}
		first := RelayState{Enrollment: testEnrollment("analyzer-a"), Phase: RelayActive}
		stored := mustSetRelayState(t, st, 0, first, clk.Now())
		want := RelayState{Enrollment: testEnrollment("analyzer-a"), Phase: RelayActive, Revision: 1, UpdatedAt: clk.Now()}
		if !reflect.DeepEqual(stored, want) {
			t.Fatalf("stored %+v; want %+v", stored, want)
		}
		if got := mustRelayState(t, st); !reflect.DeepEqual(got, want) {
			t.Fatalf("read %+v; want %+v", got, want)
		}

		clk.Advance(time.Minute)
		for _, stale := range []int64{0, 2} {
			if _, err := st.SetRelayState(stale, RelayState{Phase: RelayRevoked}, clk.Now()); !errors.Is(err, ErrRelayStateChanged) {
				t.Fatalf("stale expect %d: %v", stale, err)
			}
		}
		if got := mustRelayState(t, st); !reflect.DeepEqual(got, want) {
			t.Fatalf("a conflict wrote: %+v", got)
		}

		// Default platforms and not-enrolled both round-trip.
		e := testEnrollment("analyzer-a")
		e.Platforms = nil
		stored = mustSetRelayState(t, st, 1, RelayState{Enrollment: e, Phase: RelayPaused}, clk.Now())
		if got := mustRelayState(t, st); !reflect.DeepEqual(got, stored) || got.Revision != 2 || got.Enrollment.Platforms != nil {
			t.Fatalf("revision 2: read %+v, stored %+v", got, stored)
		}
		stored = mustSetRelayState(t, st, 2, RelayState{Phase: RelayRevoked}, clk.Now())
		if got := mustRelayState(t, st); !reflect.DeepEqual(got, stored) || got.Enrollment != nil || got.Revision != 3 {
			t.Fatalf("revision 3: read %+v, stored %+v", got, stored)
		}
		var rows int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM push_relay_state`).Scan(&rows); err != nil || rows != 1 {
			t.Fatalf("%d rows, %v", rows, err)
		}
	})
}

// Two replicas that read the same revision: exactly one write wins.
func TestRelayStateCompareAndSetConcurrent(t *testing.T) {
	for _, b := range concurrentBackends() {
		t.Run(b.name, func(t *testing.T) {
			s1, s2, clk := b.open(t)
			s1.SetSecretBox(testSecretBox(t, 1))
			s2.SetSecretBox(testSecretBox(t, 1))
			for expect := int64(0); expect < 10; expect++ {
				errs := runBoth(s1, s2, func(st *Store) error {
					_, err := st.SetRelayState(expect, RelayState{Enrollment: testEnrollment("analyzer-a")}, clk.Now())
					return err
				})
				won := 0
				for _, err := range errs {
					switch {
					case err == nil:
						won++
					case !errors.Is(err, ErrRelayStateChanged):
						t.Fatalf("expect %d: %v", expect, err)
					}
				}
				if won != 1 {
					t.Fatalf("expect %d: %d writes won", expect, won)
				}
			}
			if got := mustRelayState(t, s1); got.Revision != 10 {
				t.Fatalf("revision %d; want 10", got.Revision)
			}
		})
	}
}

// pushStateRows counts the rows of each push table per analyzer.
func pushStateRows(t *testing.T, st *Store) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range []string{"notification_push_bindings", "notification_push_intents", "notification_push_jobs"} {
		rows, err := st.db.Query(`SELECT analyzer_id, COUNT(*) FROM ` + table + ` GROUP BY analyzer_id`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var analyzer string
			var n int
			if err := rows.Scan(&analyzer, &n); err != nil {
				t.Fatal(err)
			}
			out[table+" "+analyzer] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// Changing the enrolled analyzer prunes every other analyzer's push state
// in the same transaction; any other change prunes nothing.
func TestRelayStatePrunesOnAnalyzerChange(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newRelayTestStore(t, newTestStore)
		u := activeUser(t, st, "a@example.org", "A")
		if err := st.AddWatch(u.ID, nPkA, 10); err != nil {
			t.Fatal(err)
		}
		rev := mustSetRelayState(t, st, 0, RelayState{Enrollment: testEnrollment("analyzer-a")}, clk.Now()).Revision
		for _, analyzer := range []string{"analyzer-a", "analyzer-b"} {
			binding, err := st.StagePushBinding(analyzer, "phone", u.ID, "binding", "proof")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.ActivatePushBinding(binding, analyzer+"-sub", clk.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, err := st.StagePushBinding(analyzer, "tablet", u.ID, "pending", "other-proof"); err != nil {
				t.Fatal(err)
			}
			event := PushEvent{UserID: u.ID, Event: NotifyNodeOffline, EventID: "event", Kind: "node.not_heard",
				NodePubkey: nPkA, OccurredAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}
			if err := st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushAnalyzerID: analyzer, PushEvents: []PushEvent{event},
				PushRelayRevision: rev}); err != nil {
				t.Fatal(err)
			}
		}
		all := map[string]int{}
		for _, a := range []string{"analyzer-a", "analyzer-b"} {
			for _, table := range []string{"notification_push_bindings", "notification_push_intents", "notification_push_jobs"} {
				all[table+" "+a] = 1
			}
		}
		if got := pushStateRows(t, st); !reflect.DeepEqual(got, all) {
			t.Fatalf("seeded %v; want %v", got, all)
		}

		// Same analyzer, other phase and credential: nothing pruned.
		e := testEnrollment("analyzer-a")
		e.SenderCredential = "rotated"
		rev = mustSetRelayState(t, st, rev, RelayState{Enrollment: e, Phase: RelayPaused}, clk.Now()).Revision
		if got := pushStateRows(t, st); !reflect.DeepEqual(got, all) {
			t.Fatalf("same analyzer pruned: %v", got)
		}

		// Another analyzer: only its state stays (no revoke left for the
		// retired one either).
		rev = mustSetRelayState(t, st, rev, RelayState{Enrollment: testEnrollment("analyzer-b")}, clk.Now()).Revision
		want := map[string]int{"notification_push_bindings analyzer-b": 1, "notification_push_intents analyzer-b": 1,
			"notification_push_jobs analyzer-b": 1}
		if got := pushStateRows(t, st); !reflect.DeepEqual(got, want) {
			t.Fatalf("after re-enrolling: %v; want %v", got, want)
		}

		// A conflicting write prunes nothing.
		if _, err := st.SetRelayState(rev-1, RelayState{}, clk.Now()); !errors.Is(err, ErrRelayStateChanged) {
			t.Fatalf("stale write: %v", err)
		}
		if got := pushStateRows(t, st); !reflect.DeepEqual(got, want) {
			t.Fatalf("a conflict pruned: %v", got)
		}

		// Not enrolled: no push state at all.
		mustSetRelayState(t, st, rev, RelayState{Phase: RelayRevoked}, clk.Now())
		if got := pushStateRows(t, st); len(got) != 0 {
			t.Fatalf("after unenrolling: %v", got)
		}
	})
}

// With a box, credentials and the proof seed are stored sealed and read
// back as they were.
func TestRelayCredentialsSealed(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newRelayTestStore(t, newTestStore)
		mustSetRelayState(t, st, 0, RelayState{Enrollment: testEnrollment("analyzer-a")}, clk.Now())
		seed := bytes.Repeat([]byte{7}, 32)
		pending := RelayPending{RelayOrigin: "https://relay.example.org", PublicOrigin: "https://scope.example.org",
			SenderCredential: "pending-cred", ProofSeed: seed, ProofUntil: clk.Now().Add(time.Minute), CreatedAt: clk.Now()}
		if err := st.PutRelayPending(pending); err != nil {
			t.Fatal(err)
		}
		var cred, pcred, pseed string
		if err := st.db.QueryRow(`SELECT sender_credential FROM push_relay_state`).Scan(&cred); err != nil {
			t.Fatal(err)
		}
		if err := st.db.QueryRow(`SELECT sender_credential, proof_seed FROM push_relay_pending`).Scan(&pcred, &pseed); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{cred, pcred, pseed} {
			if raw == "" || strings.HasPrefix(raw, relayPlainPrefix) || strings.Contains(raw, "cred") {
				t.Fatalf("stored unsealed: %q", raw)
			}
		}
		if got := mustRelayState(t, st); got.Enrollment.SenderCredential != "cred-analyzer-a" {
			t.Fatalf("credential read back %q", got.Enrollment.SenderCredential)
		}
		got, ok, err := st.RelayPendingFor(pending.RelayOrigin)
		if err != nil || !ok || !reflect.DeepEqual(got, pending) {
			t.Fatalf("pending read back %+v, %v, %v; want %+v", got, ok, err, pending)
		}
	})
}

// Without a box: "plain:" on SQLite; on Postgres a write with a credential
// is refused (and writes nothing), one without is fine.
func TestRelayCredentialsWithoutKey(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		pending := RelayPending{RelayOrigin: "https://relay.example.org", PublicOrigin: "https://scope.example.org",
			SenderCredential: "pending-cred", ProofSeed: []byte{1, 2, 3}, ProofUntil: clk.Now().Add(time.Minute), CreatedAt: clk.Now()}
		_, stateErr := st.SetRelayState(0, RelayState{Enrollment: testEnrollment("analyzer-a")}, clk.Now())
		pendingErr := st.PutRelayPending(pending)
		if st.pg {
			if !errors.Is(stateErr, ErrRelayKeyRequired) || !errors.Is(pendingErr, ErrRelayKeyRequired) {
				t.Fatalf("Postgres without a key: %v, %v", stateErr, pendingErr)
			}
			if got := mustRelayState(t, st); got.Revision != 0 {
				t.Fatalf("a refused write was stored: %+v", got)
			}
			if _, ok, err := st.RelayPendingFor(pending.RelayOrigin); err != nil || ok {
				t.Fatalf("a refused pending was stored: %v, %v", ok, err)
			}
			e := testEnrollment("analyzer-a")
			e.SenderCredential = ""
			if got := mustSetRelayState(t, st, 0, RelayState{Enrollment: e}, clk.Now()); got.Revision != 1 {
				t.Fatalf("no credential: %+v", got)
			}
			pending.SenderCredential, pending.ProofSeed, pending.ProofUntil = "", nil, time.Time{}
			if err := st.PutRelayPending(pending); err != nil {
				t.Fatalf("pending without credentials: %v", err)
			}
			return
		}
		if stateErr != nil || pendingErr != nil {
			t.Fatalf("SQLite without a key: %v, %v", stateErr, pendingErr)
		}
		var cred, pcred string
		if err := st.db.QueryRow(`SELECT sender_credential FROM push_relay_state`).Scan(&cred); err != nil {
			t.Fatal(err)
		}
		if err := st.db.QueryRow(`SELECT sender_credential FROM push_relay_pending`).Scan(&pcred); err != nil {
			t.Fatal(err)
		}
		if cred != "plain:cred-analyzer-a" || pcred != "plain:pending-cred" {
			t.Fatalf("stored %q, %q", cred, pcred)
		}
		if got := mustRelayState(t, st); got.Enrollment.SenderCredential != "cred-analyzer-a" {
			t.Fatalf("read back %q", got.Enrollment.SenderCredential)
		}
		if got, ok, err := st.RelayPendingFor(pending.RelayOrigin); err != nil || !ok || !reflect.DeepEqual(got, pending) {
			t.Fatalf("pending read back %+v, %v, %v", got, ok, err)
		}
	})
}

// Reads accept both forms; a sealed value with the wrong key or no key is
// an error, never garbage.
func TestRelayCredentialsWrongKey(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newRelayTestStore(t, newTestStore)
		mustSetRelayState(t, st, 0, RelayState{Enrollment: testEnrollment("analyzer-a")}, clk.Now())
		pending := RelayPending{RelayOrigin: "https://relay.example.org", SenderCredential: "c", CreatedAt: clk.Now()}
		if err := st.PutRelayPending(pending); err != nil {
			t.Fatal(err)
		}
		for _, box := range []*SecretBox{testSecretBox(t, 2), nil} {
			st.SetSecretBox(box)
			if got, err := st.RelayState(); !errors.Is(err, ErrRelayCredentialUnreadable) || got.Enrollment != nil {
				t.Fatalf("box %v: relay state %+v, %v", box != nil, got, err)
			}
			if _, _, err := st.RelayPendingFor(pending.RelayOrigin); !errors.Is(err, ErrRelayCredentialUnreadable) {
				t.Fatalf("box %v: pending: %v", box != nil, err)
			}
		}
		// A plain value (SQLite without a key) reads with or without a box
		// on SQLite; Postgres never stores one, so there it is an error.
		if _, err := st.db.Exec(`UPDATE push_relay_state SET sender_credential = 'plain:copied'`); err != nil {
			t.Fatal(err)
		}
		for _, box := range []*SecretBox{testSecretBox(t, 2), nil} {
			st.SetSecretBox(box)
			got, err := st.RelayState()
			if st.pg {
				if err == nil {
					t.Fatalf("Postgres read a plain value: %+v", got)
				}
				continue
			}
			if err != nil || got.Enrollment.SenderCredential != "copied" {
				t.Fatalf("plain read back %+v, %v", got, err)
			}
		}
	})
}

// An enrollment whose credential the store's key does not open (another
// key, or none) can still be read without it and cleared: RelayStateSealed
// opens nothing, and SetRelayState and DeleteRelayPending never open what
// is stored.
func TestRelayUnreadableCredentialCanBeClearedWithoutTheKey(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		for _, wrong := range []bool{true, false} {
			st, clk := newRelayTestStore(t, newTestStore)
			want := mustSetRelayState(t, st, 0, RelayState{Enrollment: testEnrollment("analyzer-a"), Phase: RelayPaused}, clk.Now())
			pending := RelayPending{RelayOrigin: "https://relay.example.org", SenderCredential: "c", CreatedAt: clk.Now()}
			if err := st.PutRelayPending(pending); err != nil {
				t.Fatal(err)
			}
			// With the key, the sealed read differs only in the credential.
			want.Enrollment.SenderCredential = ""
			if got, err := st.RelayStateSealed(); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("sealed read with the key: %+v, %v, want %+v", got, err, want)
			}
			if wrong {
				st.SetSecretBox(testSecretBox(t, 2))
			} else {
				st.SetSecretBox(nil)
			}
			if _, err := st.RelayState(); !errors.Is(err, ErrRelayCredentialUnreadable) {
				t.Fatalf("wrong key %v: RelayState: %v", wrong, err)
			}
			got, err := st.RelayStateSealed()
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("wrong key %v: sealed read %+v, %v, want %+v", wrong, got, err, want)
			}
			if err := st.DeleteRelayPending(pending.RelayOrigin); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := st.RelayPendingFor(pending.RelayOrigin); err != nil || ok {
				t.Fatalf("wrong key %v: pending after delete: %v, %v", wrong, ok, err)
			}
			cleared := mustSetRelayState(t, st, got.Revision, RelayState{}, clk.Now())
			if now := mustRelayState(t, st); now.Enrollment != nil || now.Revision != got.Revision+1 || !reflect.DeepEqual(now, cleared) {
				t.Fatalf("wrong key %v: cleared state %+v", wrong, now)
			}
			if sealed, err := st.RelayStateSealed(); err != nil || sealed.Enrollment != nil {
				t.Fatalf("wrong key %v: sealed read of a cleared state: %+v, %v", wrong, sealed, err)
			}
		}
	})
}

// RelayProofSigner returns the pending enrollment whose window is open
// (ProofUntil after now), the latest if several; Put replaces, Delete of
// a missing row is fine.
func TestRelayProofSignerWindow(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newRelayTestStore(t, newTestStore)
		now := clk.Now()
		signer := func(at time.Time) string {
			t.Helper()
			p, ok, err := st.RelayProofSigner(at)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				return ""
			}
			return p.RelayOrigin
		}
		put := func(origin string, until time.Time) {
			t.Helper()
			p := RelayPending{RelayOrigin: origin, PublicOrigin: "https://scope.example.org", SenderCredential: "c-" + origin,
				CreatedAt: now}
			if !until.IsZero() {
				p.ProofSeed, p.ProofUntil = bytes.Repeat([]byte{9}, 32), until
			}
			if err := st.PutRelayPending(p); err != nil {
				t.Fatal(err)
			}
		}
		if got := signer(now); got != "" {
			t.Fatalf("no pending: %q", got)
		}
		put("relay-1", now.Add(time.Minute))
		put("relay-2", time.Time{})
		if got := signer(now); got != "relay-1" {
			t.Fatalf("open window: %q", got)
		}
		if got := signer(now.Add(time.Minute)); got != "" {
			t.Fatalf("window closed at ProofUntil: %q", got)
		}
		put("relay-2", now.Add(2*time.Minute))
		if got := signer(now); got != "relay-2" {
			t.Fatalf("two open, latest wins: %q", got)
		}
		put("relay-2", time.Time{}) // replaced: the request finished
		p, ok, err := st.RelayPendingFor("relay-2")
		if err != nil || !ok || p.ProofSeed != nil || !p.ProofUntil.IsZero() || p.SenderCredential != "c-relay-2" {
			t.Fatalf("replaced pending: %+v, %v, %v", p, ok, err)
		}
		if got := signer(now); got != "relay-1" {
			t.Fatalf("after replace: %q", got)
		}
		for range 2 {
			if err := st.DeleteRelayPending("relay-1"); err != nil {
				t.Fatal(err)
			}
		}
		if got := signer(now); got != "" {
			t.Fatalf("after delete: %q", got)
		}
		if _, ok, err := st.RelayPendingFor("relay-1"); err != nil || ok {
			t.Fatalf("deleted pending: %v, %v", ok, err)
		}
	})
}

// A Connect Pushover token is single use, only for the user who started
// it, only before it expires; a new start replaces the user's earlier
// token and drops every expired one.
func TestPushoverSubscriptionTokens(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		v := activeUser(t, st, "b@example.org", "B")
		start := func(uid int64, hash string, ttl time.Duration) {
			t.Helper()
			if err := st.StartPushoverSubscription(uid, hash, clk.Now().Add(ttl), clk.Now()); err != nil {
				t.Fatal(err)
			}
		}
		finish := func(hash string, uid int64) bool {
			t.Helper()
			ok, err := st.FinishPushoverSubscription(hash, uid, clk.Now())
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		start(u.ID, "h1", 10*time.Minute)
		if finish("h1", v.ID) {
			t.Fatal("another user finished the round trip")
		}
		if finish("h1", u.ID) {
			t.Fatal("a token survived a failed use")
		}
		start(u.ID, "h2", 10*time.Minute)
		if !finish("h2", u.ID) {
			t.Fatal("valid token refused")
		}
		if finish("h2", u.ID) {
			t.Fatal("token used twice")
		}
		start(u.ID, "h3", 10*time.Minute)
		start(u.ID, "h4", 10*time.Minute)
		if finish("h3", u.ID) {
			t.Fatal("an earlier token survived a new start")
		}
		if !finish("h4", u.ID) {
			t.Fatal("the latest token was refused")
		}
		start(u.ID, "h5", time.Minute)
		clk.Advance(time.Minute)
		if finish("h5", u.ID) {
			t.Fatal("expired token accepted")
		}
		start(v.ID, "h6", time.Minute)
		clk.Advance(time.Minute)
		start(u.ID, "h7", time.Minute)
		var left []string
		rows, err := st.db.Query(`SELECT token_hash FROM notification_pushover_subscriptions ORDER BY token_hash`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				t.Fatal(err)
			}
			left = append(left, h)
		}
		rows.Close()
		if !reflect.DeepEqual(left, []string{"h7"}) {
			t.Fatalf("tokens left %v; want [h7]", left)
		}
	})
}

// ApplyNotifyChanges queues push events only under the revision they were
// staged under and while the relay is active; states and Pushover
// messages are written either way.
func TestApplyNotifyChangesChecksRelayState(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newRelayTestStore(t, newTestStore)
		u := activeUser(t, st, "a@example.org", "A")
		pushTestBinding(t, st, clk, u, "phone", "sub", nPkA)
		if _, err := st.SetPushoverKey(u.ID, "ukey"); err != nil {
			t.Fatal(err)
		}
		rev := mustSetRelayState(t, st, 0, RelayState{Enrollment: testEnrollment("analyzer")}, clk.Now()).Revision
		n := 0
		apply := func(revision int64) {
			t.Helper()
			n++
			id := string(rune('a' + n))
			state := nState(u.ID, NotifyNodeOffline, strings.Repeat(id, 64), NotifyBad, clk.Now())
			out := NotifyOutbox{PushAnalyzerID: "analyzer", PushRelayRevision: revision,
				PushEvents: []PushEvent{{UserID: u.ID, Event: NotifyNodeOffline, EventID: id, Kind: "node.not_heard",
					NodePubkey: nPkA, OccurredAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}},
				PushoverMessages: []PushoverMessage{pushoverMessage(u.ID, id, clk.Now().Add(time.Hour))}}
			if err := st.ApplyNotifyChanges(nil, []NotifyState{state}, out); err != nil {
				t.Fatal(err)
			}
			if got := statesByKey(t, st)[state.NotifyKey].State; got != NotifyBad {
				t.Fatalf("apply %d: state not written", n)
			}
			var queued int
			if err := st.db.QueryRow(`SELECT COUNT(*) FROM notification_pushover_jobs WHERE message = ?`, id).Scan(&queued); err != nil || queued != 1 {
				t.Fatalf("apply %d: %d Pushover message(s), %v", n, queued, err)
			}
		}
		apply(rev - 1) // staged under an older revision
		apply(rev)
		wantPushJobs(t, st, "deliver sub c")
		rev = mustSetRelayState(t, st, rev, RelayState{Enrollment: testEnrollment("analyzer"), Phase: RelayPaused}, clk.Now()).Revision
		apply(rev) // current revision, but paused
		wantPushJobs(t, st, "deliver sub c")
	})
}

// relaySecretColumns returns the stored credential and seed values.
func relaySecretColumns(t *testing.T, db interface {
	QueryRow(string, ...any) *sql.Row
}) []string {
	t.Helper()
	var state, cred, seed string
	if err := db.QueryRow(`SELECT sender_credential FROM push_relay_state`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT sender_credential, proof_seed FROM push_relay_pending`).Scan(&cred, &seed); err != nil {
		t.Fatal(err)
	}
	return []string{state, cred, seed}
}

func putRelaySecrets(t *testing.T, st *Store, now time.Time) RelayPending {
	t.Helper()
	mustSetRelayState(t, st, 0, RelayState{Enrollment: testEnrollment("analyzer-a")}, now)
	p := RelayPending{RelayOrigin: "https://relay.example.org", PublicOrigin: "https://scope.example.org",
		SenderCredential: "pending-cred", ProofSeed: bytes.Repeat([]byte{5}, 32), ProofUntil: now.Add(time.Minute), CreatedAt: now}
	if err := st.PutRelayPending(p); err != nil {
		t.Fatal(err)
	}
	return p
}

// ResealRelaySecrets seals the plain values once a key exists, keeping
// what they read as; without a box it changes nothing. On Postgres a plain
// value (a manual edit) is unreadable until resealed.
func TestResealRelaySecrets(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		box := testSecretBox(t, 3)
		var pending RelayPending
		if st.pg {
			st.SetSecretBox(box)
			pending = putRelaySecrets(t, st, clk.Now())
			st.SetSecretBox(nil)
			if _, err := st.db.Exec(`UPDATE push_relay_state SET sender_credential = 'plain:cred-analyzer-a'`); err != nil {
				t.Fatal(err)
			}
			st.SetSecretBox(box)
			if _, err := st.RelayState(); err == nil {
				t.Fatal("Postgres read a plain value")
			}
			st.SetSecretBox(nil)
		} else {
			pending = putRelaySecrets(t, st, clk.Now())
		}
		before := relaySecretColumns(t, st.db)
		if n, err := st.ResealRelaySecrets(); err != nil || n != 0 {
			t.Fatalf("without a box: %d, %v", n, err)
		}
		if got := relaySecretColumns(t, st.db); !reflect.DeepEqual(got, before) {
			t.Fatalf("without a box, changed %q to %q", before, got)
		}

		st.SetSecretBox(box)
		want := 3 // SQLite without a key: all three stored plain
		if st.pg {
			want = 1
		}
		if n, err := st.ResealRelaySecrets(); err != nil || n != want {
			t.Fatalf("reseal: %d, %v; want %d", n, err, want)
		}
		for _, v := range relaySecretColumns(t, st.db) {
			if v == "" || strings.HasPrefix(v, relayPlainPrefix) {
				t.Fatalf("left unsealed: %q", v)
			}
		}
		if got := mustRelayState(t, st); got.Enrollment.SenderCredential != "cred-analyzer-a" {
			t.Fatalf("credential after reseal %q", got.Enrollment.SenderCredential)
		}
		if got, ok, err := st.RelayPendingFor(pending.RelayOrigin); err != nil || !ok || !reflect.DeepEqual(got, pending) {
			t.Fatalf("pending after reseal %+v, %v, %v", got, ok, err)
		}
		if n, err := st.ResealRelaySecrets(); err != nil || n != 0 {
			t.Fatalf("second reseal: %d, %v", n, err)
		}
	})
}
