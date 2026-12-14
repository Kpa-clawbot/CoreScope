package main

import (
	"fmt"
	"testing"

	"github.com/meshcore-analyzer/dbschema"
)

// BenchmarkDBGetChannels builds the channel list from SQLite (cache cleared
// every time): 100K transmissions, of which 30K GRP_TXT over 20 channels and
// 5K GRP_DATA, 50 of them pictures with a channel.
func BenchmarkDBGetChannels(b *testing.B) {
	db := setupTestDB(b)
	defer db.Close()
	if err := dbschema.Apply(db.conn, nil); err != nil {
		b.Fatalf("dbschema.Apply: %v", err)
	}
	if _, err := db.conn.Exec(`CREATE INDEX IF NOT EXISTS idx_tx_channel_hash ON transmissions(channel_hash) WHERE payload_type = 5`); err != nil {
		b.Fatal(err)
	}
	tx, err := db.conn.Begin()
	if err != nil {
		b.Fatal(err)
	}
	ins, err := tx.Prepare(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
		VALUES ('aa', ?, ?, 1, ?, ?, ?)`)
	if err != nil {
		b.Fatal(err)
	}
	texts, data := 0, 0
	for i := 0; i < 100000; i++ {
		payloadType, decoded, channel := 4, `{"type":"ADVERT"}`, interface{}(nil)
		switch {
		case i%10 < 3 && texts < benchChannelTexts:
			name := fmt.Sprintf("#ch%d", texts%benchChannels)
			payloadType, channel = 5, name
			decoded = fmt.Sprintf(`{"type":"CHAN","channel":%q,"text":"alice: message %d","sender":"alice"}`, name, i)
			texts++
		case i%20 == 3 && data < benchChannelData:
			payloadType, decoded = 6, `{"type":"GRP_DATA","decryptionStatus":"decrypted","dataType":4660}`
			if data < benchChannelPictures {
				name := fmt.Sprintf("#ch%d", data%benchChannels)
				channel = name
				decoded = fmt.Sprintf(`{"type":"GRP_DATA","channel":%q,"decryptionStatus":"decrypted","dataType":288,"text":"bob: im3:AAAA","sender":"bob"}`, name)
			}
			data++
		}
		if _, err := ins.Exec(fmt.Sprintf("h%06d", i), fmt.Sprintf("2026-01-01T%06d", i), payloadType, decoded, channel); err != nil {
			b.Fatal(err)
		}
	}
	ins.Close()
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if _, err := db.conn.Exec(`ANALYZE`); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		db.channelsCacheMu.Lock()
		clear(db.channelsCache)
		db.channelsCacheMu.Unlock()
		chans, err := db.GetChannels()
		if err != nil || len(chans) != benchChannels {
			b.Fatalf("%d channels, %v", len(chans), err)
		}
	}
}
