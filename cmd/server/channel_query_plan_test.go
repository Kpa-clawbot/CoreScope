package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/meshcore-analyzer/dbschema"
)

// GetChannels and GetChannelMessages read GRP_TXT and GRP_DATA rows
// (payload_type IN (5, 6)) since MCOimg pictures sent as channel data are
// listed with a channel's messages. The partial idx_tx_channel_hash
// (WHERE payload_type = 5) cannot serve that filter; these statements must
// stay on idx_transmissions_channel_hash_payload, which dbschema.Apply
// creates on every database, and never scan the transmissions table.
func TestChannelQueriesUseChannelIndex(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	if err := dbschema.Apply(db.conn, nil); err != nil {
		t.Fatalf("dbschema.Apply: %v", err)
	}
	// The ingestor's channel_hash_v1 index, as production has it.
	if _, err := db.conn.Exec(`CREATE INDEX IF NOT EXISTS idx_tx_channel_hash ON transmissions(channel_hash) WHERE payload_type = 5`); err != nil {
		t.Fatal(err)
	}
	// Mostly non-channel traffic, so a table scan is never the cheap plan
	// the planner might pick on an empty table.
	for i := 0; i < 2000; i++ {
		payloadType, channel := 4, interface{}(nil)
		switch {
		case i%5 == 0:
			payloadType, channel = 5, fmt.Sprintf("#c%d", i%7)
		case i%40 == 1:
			payloadType, channel = 6, fmt.Sprintf("#c%d", i%7)
		case i%10 == 2:
			payloadType = 6
		}
		if _, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
			VALUES ('aa', ?, ?, 1, ?, '{}', ?)`, fmt.Sprintf("h%05d", i), fmt.Sprintf("2026-01-01T00:%05d", i), payloadType, channel); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.conn.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}

	countSQL, pageSQL := channelMessagesSQL("")
	statements := map[string]struct {
		sql  string
		args []interface{}
	}{
		"channel messages count": {countSQL, []interface{}{"#c1"}},
		"channel messages page":  {pageSQL, []interface{}{"#c1", 50, 0}},
		"channel list":           {channelListSQL(true, 0), nil},
		"channel list, region":   {channelListSQL(true, 1), []interface{}{"BRU", "BRU", "BRU"}},
	}
	for name, st := range statements {
		rows, err := db.conn.Query("EXPLAIN QUERY PLAN "+st.sql, st.args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		text := strings.Join(plan, "\n")
		for _, line := range plan {
			// "SCAN t" / "SCAN t2": a full read of transmissions.
			if strings.HasPrefix(line, "SCAN t ") || line == "SCAN t" || strings.HasPrefix(line, "SCAN t2") || strings.HasPrefix(line, "SCAN t3") {
				t.Errorf("%s scans transmissions:\n%s", name, text)
			}
		}
		if name != "channel list, region" && !strings.Contains(text, "idx_transmissions_channel_hash_payload") {
			t.Errorf("%s does not use idx_transmissions_channel_hash_payload:\n%s", name, text)
		}
	}
}
