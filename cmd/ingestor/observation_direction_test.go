package main

import (
	"database/sql"
	"testing"
)

// SQLite only, like the content-hash migration it tests: Postgres databases
// start with content_hash_payload_bits_v1 recorded as done.
func TestContentHashMergeKeepsOppositeDirection(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertObserver("receiver", "", "", nil); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, dir := range []string{"tx", "rx"} {
		d := PacketData{Hash: dir, RawHex: "0d00aa", ObserverID: "receiver", Direction: &dir, PathJSON: "[]"}
		if _, err := s.InsertTransmission(&d); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := s.db.QueryRow("SELECT id FROM transmissions WHERE hash=?", dir).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, merged, err := rehashTransmission(tx, staleContentHash{id: ids[1], newHash: "tx"}); err != nil || !merged {
		t.Fatalf("rehash merged=%v: %v", merged, err)
	}
	var n int
	if err := tx.QueryRow("SELECT COUNT(DISTINCT direction) FROM observations WHERE transmission_id=?", ids[0]).Scan(&n); err != nil || n != 2 {
		t.Fatalf("hash reconciliation kept %d directions, want both: %v", n, err)
	}
}

func TestAdvertBackfillPreservesTheOverwrittenDirection(t *testing.T) {
	onBothStores(t, testAdvertBackfillPreservesTheOverwrittenDirection)
}

func testAdvertBackfillPreservesTheOverwrittenDirection(t *testing.T, s *Store) {
	if err := s.UpsertObserver("receiver", "", "", nil); err != nil {
		t.Fatal(err)
	}
	insert := func(dir, raw string) {
		t.Helper()
		d := PacketData{Hash: "advert", RawHex: raw, ObserverID: "receiver", Direction: &dir, PathJSON: "[]", PayloadType: 4}
		if _, err := s.InsertTransmission(&d); err != nil {
			t.Fatal(err)
		}
	}
	insert("rx", "1100aa")
	insert("tx", "1200aa")
	// Represent an old database whose evidence backfill has not scanned either row.
	if _, err := s.db.Exec("DELETE FROM advert_route_evidence; UPDATE advert_evidence_backfill SET obs_cursor=0"); err != nil {
		t.Fatal(err)
	}
	s.advertEvidenceComplete.Store(false)
	insert("tx", "1100aa")
	var bits int
	if err := s.db.QueryRow("SELECT SUM(bit) FROM advert_route_evidence").Scan(&bits); err != nil || bits != 3 {
		t.Errorf("replacing the TX frame lost its old route evidence: mask=%d, error=%v", bits, err)
	}
}

func TestKnownObserverDirectionsKeepTheirOwnEvidence(t *testing.T) {
	onBothStores(t, testKnownObserverDirectionsKeepTheirOwnEvidence)
}

func testKnownObserverDirectionsKeepTheirOwnEvidence(t *testing.T, s *Store) {
	if err := s.UpsertObserver("receiver", "Receiver", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, first := range []string{"tx", "rx"} {
		t.Run(first+"-first", func(t *testing.T) {
			other := "rx"
			if first == "rx" {
				other = "tx"
			}
			var firstID int64
			for i, dir := range []string{first, other, other, first} {
				d := PacketData{Hash: first, RawHex: "0e01aa01020304", ObserverID: "receiver",
					Direction: &dir, PathJSON: `["aa"]`, Timestamp: "2026-01-01T00:00:00Z"}
				if dir == "rx" {
					snr := -9.0
					d.RawHex, d.SNR, d.RxRadioID = "0d01aa01020304", &snr, "secondary"
				}
				if _, err := s.InsertTransmission(&d); err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					if err := s.db.QueryRow(`SELECT o.id FROM observations o JOIN transmissions t ON t.id=o.transmission_id WHERE t.hash=?`, first).Scan(&firstID); err != nil {
						t.Fatal(err)
					}
				}
			}
			rows, err := s.db.Query(`SELECT o.id,o.direction,o.raw_hex,o.snr,r.radio_id FROM observations o
				JOIN transmissions t ON t.id=o.transmission_id LEFT JOIN observation_radios r ON r.observation_id=o.id
				WHERE t.hash=? ORDER BY o.id`, first)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var n int
			for rows.Next() {
				var id int64
				var dir, raw string
				var snr sql.NullFloat64
				var radio sql.NullString
				if err := rows.Scan(&id, &dir, &raw, &snr, &radio); err != nil {
					t.Fatal(err)
				}
				if n == 0 && (id != firstID || dir != first) {
					t.Errorf("first report changed: id=%d direction=%q", id, dir)
				}
				if n == 1 && (id == firstID || dir != other) {
					t.Errorf("second report did not keep its own ID and direction: id=%d direction=%q", id, dir)
				}
				switch dir {
				case "tx":
					if raw != "0e01aa01020304" || snr.Valid || radio.Valid {
						t.Errorf("TX acquired RX evidence: raw=%q SNR=%v radio=%v", raw, snr, radio)
					}
				case "rx":
					if raw != "0d01aa01020304" || !snr.Valid || snr.Float64 != -9 || radio.String != "secondary" {
						t.Errorf("wrong RX evidence: raw=%q SNR=%v radio=%v", raw, snr, radio)
					}
				default:
					t.Errorf("unknown direction %q", dir)
				}
				n++
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if n != 2 {
				t.Errorf("got %d observations after replay, want one TX and one RX", n)
			}
		})
	}
}
