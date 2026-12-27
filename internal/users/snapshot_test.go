package users

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestSnapshotCopiesRows(t *testing.T) {
	st, _ := newSQLiteTestStore(t)
	u := mustCreate(t, st, "a@example.org", "Aaa")
	uid := u.ID
	if err := st.Audit(&uid, "user.register", &uid, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snap.db")
	if err := st.Snapshot(path); err != nil {
		t.Fatal(err)
	}
	cp, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	got, err := cp.GetByEmail("a@example.org")
	if err != nil || got.ID != u.ID || got.DisplayName != "Aaa" {
		t.Fatalf("user in snapshot = %+v, %v", got, err)
	}
	if v, err := cp.SchemaVersion(); err != nil || v != len(migrations) {
		t.Fatalf("snapshot schema version = %d, %v; want %d", v, err, len(migrations))
	}
	if e, err := cp.AuditAllFor(u.ID); err != nil || len(e) != 1 {
		t.Fatalf("audit in snapshot = %d, %v", len(e), err)
	}
}

func TestSnapshotFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes")
	}
	st, _ := newSQLiteTestStore(t)
	path := filepath.Join(t.TempDir(), "snap.db")
	if err := st.Snapshot(path); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v; want 0600", fi.Mode().Perm())
	}
}

func TestSnapshotRefusesExistingTarget(t *testing.T) {
	st, _ := newSQLiteTestStore(t)
	path := filepath.Join(t.TempDir(), "snap.db")
	// An empty file: VACUUM INTO alone would accept and fill it.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := st.Snapshot(path)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v; want already exists", err)
	}
	if fi, _ := os.Stat(path); fi == nil || fi.Size() != 0 {
		t.Fatal("the existing file was changed")
	}
}

func TestSnapshotFailureLeavesNoFile(t *testing.T) {
	st, _ := newSQLiteTestStore(t)
	st.Close()
	path := filepath.Join(t.TempDir(), "snap.db")
	if err := st.Snapshot(path); err == nil {
		t.Fatal("snapshot of a closed store succeeded")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("partial snapshot left behind: %v", err)
	}
}

// A snapshot leaves out the push relay secrets (in its rows and anywhere in
// the file); the live store keeps them.
func TestSnapshotScrubsRelaySecrets(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		st, clk := newSQLiteTestStore(t)
		if sealed {
			st.SetSecretBox(testSecretBox(t, 4))
		}
		pending := putRelaySecrets(t, st, clk.Now())
		stored := relaySecretColumns(t, st.db)
		path := filepath.Join(t.TempDir(), "snap.db")
		if err := st.Snapshot(path); err != nil {
			t.Fatal(err)
		}
		cp, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := relaySecretColumns(t, cp.db); got[0] != "" || got[1] != "" || got[2] != "" {
			t.Fatalf("sealed=%v: snapshot kept %q", sealed, got)
		}
		if p, ok, err := cp.RelayProofSigner(clk.Now()); err != nil || ok {
			t.Fatalf("sealed=%v: snapshot kept a proof window: %+v, %v", sealed, p, err)
		}
		if rs, err := cp.RelayState(); err != nil || rs.Enrollment == nil || rs.Enrollment.AnalyzerID != "analyzer-a" {
			t.Fatalf("sealed=%v: snapshot relay state %+v, %v", sealed, rs, err)
		}
		cp.Close()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range append(stored, "cred-analyzer-a", "pending-cred") {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("sealed=%v: snapshot file still holds %q", sealed, secret)
			}
		}
		if got := relaySecretColumns(t, st.db); !reflect.DeepEqual(got, stored) {
			t.Fatalf("sealed=%v: live store changed %q to %q", sealed, stored, got)
		}
		if got, ok, err := st.RelayPendingFor(pending.RelayOrigin); err != nil || !ok || !reflect.DeepEqual(got, pending) {
			t.Fatalf("sealed=%v: live pending %+v, %v, %v", sealed, got, ok, err)
		}
	}
}
