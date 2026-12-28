package main

import (
	"strings"
	"testing"
)

func TestHandleMessageObserverBlacklistStoredID(t *testing.T) {
	prefix := strings.Repeat("a", maxObserverIDLen)
	cfg := &Config{ObserverBlacklist: []string{"BLOCKED", prefix, "exact\x01"}}
	payload := []byte(`{"raw":"0500` + strings.Repeat("11", 20) + `"}`)
	for _, tc := range []struct {
		name, topicID, wantID string
	}{
		{"control byte", "blo\x01cked", ""},
		{"delete byte", "blocked\x7f", ""},
		{"overlong", prefix + "extra", ""},
		{"exact raw match", "exact\x01", ""},
		{"allowed", "allow\x01ed", "allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			msg := &mockMessage{topic: "meshcore/TST/" + tc.topicID + "/packets", payload: payload}
			handleMessage(store, "test", MQTTSource{}, msg, nil, nil, cfg)

			var observers, observations int
			var id string
			err := store.db.QueryRow(`
				SELECT COUNT(*), COALESCE(MIN(id), ''), (SELECT COUNT(*) FROM observations)
				FROM observers`).Scan(&observers, &id, &observations)
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if tc.wantID != "" {
				want = 1
			}
			if observers != want || observations != want || id != tc.wantID {
				t.Errorf("got %d observers, %d observations, id %q; want %d each, id %q",
					observers, observations, id, want, tc.wantID)
			}
		})
	}
}

func TestHandleMessageClientBlacklistBeforeLinkedFilter(t *testing.T) {
	store := linkedFilterStore(t, testCompanionPK)
	cfg := &Config{ObserverBlacklist: []string{testUnlinkedPK}}
	send := func(id string) {
		handleMessage(store, "test", MQTTSource{}, clientTopicMsg(id, "packets", "{}"), nil, nil, cfg)
	}

	send(testUnlinkedPK + "\x01")
	if got := store.Stats.ClientUnlinkedDropped.Load(); got != 0 {
		t.Fatalf("blacklisted topic reached the linked filter: %d drops", got)
	}

	// Cleaning for the blacklist must never grant a linked identity.
	send(testCompanionPK + "\x01")
	if got := store.Stats.ClientUnlinkedDropped.Load(); got != 1 {
		t.Fatalf("linked filter should reject the original topic key: %d drops", got)
	}
}
