package main

import (
	"testing"
	"time"
)

// MCOimg pictures sent as channel data are GRP_DATA (payload type 6) rows that
// the ingestor gives a channel_hash and a "Sender: im3:…" text (ingestor
// mcoimg.go). /api/channels/{hash}/messages must list them with the channel's
// text messages, from the DB query and from the in-memory store, and must not
// list GRP_DATA rows that are not pictures.

func seedChannelMcoImages(t *testing.T, db *DB) *DB {
	t.Helper()
	if _, err := db.conn.Exec(`INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Observer One', 'BRU')`); err != nil {
		t.Fatalf("insert observer: %v", err)
	}
	now := time.Now().UTC()
	rows := []struct {
		hash, rawHex, decoded string
		payloadType           int
		channelHash           interface{}
	}{
		{"eeeeeeeeeeeeee01", "1500AA01", `{"type":"CHAN","channel":"#pics","decryptionStatus":"decrypted","text":"Dave: hello","sender":"Dave"}`, 5, "#pics"},
		{"eeeeeeeeeeeeee02", "1900AA02", `{"type":"GRP_DATA","channel":"#pics","decryptionStatus":"decrypted","dataType":288,"dataLen":12,"decryptedBlob":"05416c696365130102","text":"Alice: im3:g/5WjAL` + "`" + `NA","sender":"Alice"}`, 6, "#pics"},
		// Other channel data: no text and no channel_hash (ingestor leaves it NULL).
		{"eeeeeeeeeeeeee03", "1900AA03", `{"type":"GRP_DATA","channel":"#pics","decryptionStatus":"decrypted","dataType":4660,"dataLen":2,"decryptedBlob":"0102"}`, 6, nil},
	}
	for i, r := range rows {
		ts := now.Add(time.Duration(i-len(rows)) * time.Minute)
		res, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
			VALUES (?, ?, ?, 1, ?, ?, ?)`,
			r.rawHex, r.hash, ts.Format(time.RFC3339), r.payloadType, r.decoded, r.channelHash)
		if err != nil {
			t.Fatalf("insert tx %s: %v", r.hash, err)
		}
		txID, _ := res.LastInsertId()
		obsSQL := `INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
			VALUES (?, 1, 9.5, -90, '[]', ?)`
		if !db.isV3 {
			obsSQL = `INSERT INTO observations (transmission_id, observer_id, observer_name, snr, rssi, path_json, timestamp)
			VALUES (?, 'obs1', 'Observer One', 9.5, -90, '[]', ?)`
		}
		if _, err := db.conn.Exec(obsSQL, txID, ts.Unix()); err != nil {
			t.Fatalf("insert obs %s: %v", r.hash, err)
		}
	}
	return db
}

func assertChannelMcoImages(t *testing.T, messages []map[string]interface{}, total int) {
	t.Helper()
	if len(messages) != 2 || total != 2 {
		t.Fatalf("got %d messages (total %d), want the text message and the picture: %v", len(messages), total, messages)
	}
	got := map[string]map[string]interface{}{}
	for _, m := range messages {
		h, _ := m["packetHash"].(string)
		got[h] = m
	}
	pic := got["eeeeeeeeeeeeee02"]
	if pic == nil {
		t.Fatalf("picture missing: %v", messages)
	}
	if pic["sender"] != "Alice" || pic["text"] != "im3:g/5WjAL`NA" {
		t.Errorf("picture sender=%v text=%v", pic["sender"], pic["text"])
	}
	if got["eeeeeeeeeeeeee01"] == nil {
		t.Errorf("text message missing: %v", messages)
	}
}

func TestDBGetChannelMessagesIncludesMcoImages(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDB(t))
	defer db.Close()
	messages, total, err := db.GetChannelMessages("#pics", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	assertChannelMcoImages(t, messages, total)

	region, regionTotal, err := db.GetChannelMessages("#pics", 100, 0, "BRU")
	if err != nil {
		t.Fatal(err)
	}
	assertChannelMcoImages(t, region, regionTotal)
}

func TestDBGetChannelMessagesIncludesMcoImagesV2Schema(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDBv2(t))
	defer db.Close()
	messages, total, err := db.GetChannelMessages("#pics", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	assertChannelMcoImages(t, messages, total)
}

func TestStoreGetChannelMessagesIncludesMcoImages(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDB(t))
	defer db.Close()
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	messages, total := store.GetChannelMessages("#pics", 100, 0)
	assertChannelMcoImages(t, messages, total)
}
