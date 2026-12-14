package main

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/meshcore-analyzer/channel/mcoimg"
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

// /api/channels counts a channel's pictures as messages, and a picture that
// is the newest row becomes the channel's last message. The GRP_DATA row
// that is not a picture (channel_hash NULL) is not counted.
func assertChannelListMcoImages(t *testing.T, channels []map[string]interface{}) {
	t.Helper()
	var pics map[string]interface{}
	for _, ch := range channels {
		if ch["hash"] == "#pics" {
			pics = ch
		}
	}
	if pics == nil {
		t.Fatalf("#pics missing from %v", channels)
	}
	if pics["messageCount"] != 2 {
		t.Errorf("messageCount = %v, want 2 (text message and picture)", pics["messageCount"])
	}
	if pics["lastMessage"] != "im3:g/5WjAL`NA" || pics["lastSender"] != "Alice" {
		t.Errorf("lastMessage = %v, lastSender = %v, want the picture from Alice", pics["lastMessage"], pics["lastSender"])
	}
}

func TestDBGetChannelsIncludesMcoImages(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDB(t))
	defer db.Close()
	channels, err := db.GetChannels()
	if err != nil {
		t.Fatal(err)
	}
	assertChannelListMcoImages(t, channels)

	region, err := db.GetChannels("BRU")
	if err != nil {
		t.Fatal(err)
	}
	assertChannelListMcoImages(t, region)

	other, err := db.GetChannels("SJC")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Errorf("region SJC: got %v, want no channels", other)
	}
}

func TestDBGetChannelsIncludesMcoImagesV2Schema(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDBv2(t))
	defer db.Close()
	channels, err := db.GetChannels()
	if err != nil {
		t.Fatal(err)
	}
	assertChannelListMcoImages(t, channels)

	region, err := db.GetChannels("BRU")
	if err != nil {
		t.Fatal(err)
	}
	assertChannelListMcoImages(t, region)
}

func TestStoreGetChannelsIncludesMcoImages(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDB(t))
	defer db.Close()
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	assertChannelListMcoImages(t, store.GetChannels(""))
}

// A text message newer than the picture stays the last message.
func TestDBGetChannelsNewerTextStaysLastMessage(t *testing.T) {
	db := seedChannelMcoImages(t, setupTestDB(t))
	defer db.Close()
	if _, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
		VALUES ('1500AA04', 'eeeeeeeeeeeeee04', ?, 1, 5, '{"type":"CHAN","channel":"#pics","decryptionStatus":"decrypted","text":"Dave: nice","sender":"Dave"}', '#pics')`,
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	channels, err := db.GetChannels()
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 1 || channels[0]["messageCount"] != 3 || channels[0]["lastMessage"] != "nice" || channels[0]["lastSender"] != "Dave" {
		t.Errorf("got %v, want 3 messages with Dave's text last", channels)
	}
}

// A GRP_DATA picture the ingestor stored before it converted pictures (its
// grp_data_mcoimg_text_v1 backfill not yet run): decoded_json without text,
// lower-case channel, channel_hash NULL. The store gives it its text as it
// loads it, so the running server does not wait for a restart once the
// backfill rewrites the row.
func TestStoreLoadConvertsPictureWithoutText(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	payload := []byte{0x13, 0x01, 0x02, 0x03, 0x04}
	blob := append(append([]byte{0x05}, "Alice"...), payload...)
	decoded := fmt.Sprintf(`{"type":"GRP_DATA","channel":"public","decryptionStatus":"decrypted","dataType":288,"dataLen":%d,"decryptedBlob":"%s"}`,
		len(blob), hex.EncodeToString(blob))
	other := `{"type":"GRP_DATA","channel":"public","decryptionStatus":"decrypted","dataType":4660,"dataLen":2,"decryptedBlob":"0102"}`
	ts := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	for i, d := range []string{decoded, other} {
		if _, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
			VALUES ('19', ?, ?, 1, 6, ?)`, fmt.Sprintf("ffffffffffffff0%d", i), ts, d); err != nil {
			t.Fatal(err)
		}
	}
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	wantText := "im3:" + mcoimg.Base91Encode(payload)
	messages, total := store.GetChannelMessages("Public", 100, 0)
	if total != 1 || len(messages) != 1 || messages[0]["sender"] != "Alice" || messages[0]["text"] != wantText {
		t.Fatalf("got %v (total %d), want Alice's picture %q", messages, total, wantText)
	}
	channels := store.GetChannels("")
	if len(channels) != 1 || channels[0]["hash"] != "Public" || channels[0]["messageCount"] != 1 {
		t.Errorf("channels = %v, want Public with the picture", channels)
	}
	if got := store.byHash["ffffffffffffff01"].DecodedJSON; got != other {
		t.Errorf("other channel data changed: %s", got)
	}
}
