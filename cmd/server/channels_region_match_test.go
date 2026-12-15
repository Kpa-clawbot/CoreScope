package main

import (
	"testing"

	"github.com/mattn/go-sqlite3"
)

// Count observer checks in the real queries, keeping the transmission indexes
// on the underlying reports. One matching reception establishes membership.
func TestRegionalChannelListsStopAfterMatch(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	var checks int
	c, err := db.conn.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = c.Raw(func(driver any) error {
		return driver.(*sqlite3.SQLiteConn).RegisterFunc("match_probe", func(idx int) int {
			checks++
			return idx
		}, false)
	})
	c.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Each channel has two old regional messages and a newer foreign-only
	// message. The second message was also heard outside the region first.
	mustExec(t, db, `ALTER TABLE observations RENAME TO reports;
		CREATE VIEW observations AS
			SELECT transmission_id, match_probe(observer_idx) AS observer_idx, timestamp FROM reports;
		INSERT INTO observers(idx,id,iata) VALUES (1,'a',' aaa '),(2,'b','BBB'),(3,'c','CCC');
		INSERT INTO transmissions(id,raw_hex,hash,first_seen,payload_type,channel_hash,decoded_json) VALUES
			(1,'AA','h1','2020-01-01T00:00:00Z',5,'#test','{"text":"first"}'),
			(2,'BB','h2','2020-01-02T00:00:00Z',5,'#test','{"text":"B: local","sender":"B"}'),
			(3,'CC','h3','2020-01-03T00:00:00Z',5,'#test','{"text":"foreign"}'),
			(4,'DD','h4','2020-01-01T00:00:00Z',5,'enc_A1',NULL),
			(5,'EE','h5','2020-01-02T00:00:00Z',5,'enc_A1',NULL),
			(6,'FF','h6','2020-01-03T00:00:00Z',5,'enc_A1',NULL);
		INSERT INTO reports(transmission_id,observer_idx,timestamp) VALUES
			(2,3,unixepoch('2020-01-02')),(3,3,unixepoch('2020-01-03')),
			(5,3,unixepoch('2020-01-02')),(6,3,unixepoch('2020-01-03'));
		WITH RECURSIVE copies(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM copies WHERE n<64),
			regional(tx,obs) AS (VALUES(1,1),(2,2),(4,1),(5,2))
		INSERT INTO reports(transmission_id,observer_idx,timestamp,path_json)
			SELECT tx,obs,unixepoch(first_seen)+n,json_array(printf('%02X',n))
			FROM regional JOIN transmissions ON id=tx CROSS JOIN copies`)

	const region = "AAA, bbb"
	const latest = "2020-01-02T00:00:00Z"
	// Allow four checks per pass plus slack. Ordinary channels also need
	// a pass for the latest sample. Neither query needs all 64 copies.
	assertBounded := func(list string) {
		t.Helper()
		t.Logf("%s observer checks = %d", list, checks)
		if checks == 0 || checks > 16 {
			t.Errorf("%s checked %d receptions, want 1 to 16", list, checks)
		}
		checks = 0
	}
	channels, err := db.GetChannels(region)
	if err != nil || len(channels) != 1 || channels[0]["hash"] != "#test" ||
		channels[0]["messageCount"] != 2 || channels[0]["lastActivity"] != latest ||
		channels[0]["lastMessage"] != "local" || channels[0]["lastSender"] != "B" {
		t.Errorf("regional channels = %v, err = %v", channels, err)
	}
	assertBounded("GetChannels")

	encrypted, err := db.GetEncryptedChannels(region)
	if err != nil || len(encrypted) != 1 || encrypted[0]["hash"] != "enc_A1" ||
		encrypted[0]["messageCount"] != 2 || encrypted[0]["lastActivity"] != latest {
		t.Errorf("regional encrypted channels = %v, err = %v", encrypted, err)
	}
	assertBounded("GetEncryptedChannels")
}
