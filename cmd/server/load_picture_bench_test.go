package main

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"testing"
)

// BenchmarkLoadedDecodedJSON measures the picture conversion the store applies
// to every row it loads, over 100K rows: 30% GRP_TXT, 5% GRP_DATA (half
// decrypted data of another type, half without a key) and the rest adverts.
// "plain" is the load before the conversion (nullStrVal alone); "no stale
// pictures" is the usual case once the ingestor's backfill has run; "50
// stale pictures" also converts 50 GRP_DATA pictures still without text.
func BenchmarkLoadedDecodedJSON(b *testing.B) {
	plain, _ := loadBenchRows(0)
	stale, _ := loadBenchRows(50)
	var sink int
	b.Run("plain", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			for _, r := range plain {
				sink += len(nullStrVal(r.decodedJSON))
			}
		}
	})
	for name, rows := range map[string][]loadBenchRow{"no stale pictures": plain, "50 stale pictures": stale} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				for _, r := range rows {
					sink += len(loadedDecodedJSON(r.payloadType, r.decodedJSON))
				}
			}
		})
	}
	if sink == 0 {
		b.Fatal("nothing loaded")
	}
}

type loadBenchRow struct {
	payloadType sql.NullInt64
	decodedJSON sql.NullString
}

// loadBenchRows builds the benchmark's 100K rows with up to maxPictures
// GRP_DATA pictures still without their text.
func loadBenchRows(maxPictures int) ([]loadBenchRow, int) {
	type row = loadBenchRow
	blob := append([]byte{5}, "Alice"...)
	blob = append(blob, 0x13, 0x01, 0x02, 0x03, 0x04)
	picture := `{"type":"GRP_DATA","channel":"public","channelHash":17,"decryptionStatus":"decrypted","dataType":288,"dataLen":10,"decryptedBlob":"` +
		hex.EncodeToString(blob) + `","mac":"abcd"}`
	rows := make([]row, 0, 100000)
	pictures := 0
	for i := 0; i < cap(rows); i++ {
		pt, dj := 4, `{"type":"ADVERT","pubKey":"aabbccdd","name":"node","lat":51.5,"lon":4.4,"flags":{"repeater":true}}`
		switch {
		case i%10 < 3:
			pt, dj = 5, fmt.Sprintf(`{"type":"CHAN","channel":"#ch%d","channelHash":17,"text":"alice: message %d","sender":"alice"}`, i%20, i)
		case i%20 == 3:
			pt = 6
			switch {
			case pictures < maxPictures:
				dj = picture
				pictures++
			case i%40 == 3:
				dj = `{"type":"GRP_DATA","channel":"public","channelHash":17,"decryptionStatus":"decrypted","dataType":4660,"dataLen":4,"decryptedBlob":"00112233","mac":"abcd"}`
			default:
				dj = `{"type":"GRP_DATA","channelHash":17,"decryptionStatus":"no_key","mac":"abcd","encryptedData":"00112233"}`
			}
		}
		rows = append(rows, row{sql.NullInt64{Int64: int64(pt), Valid: true}, sql.NullString{String: dj, Valid: true}})
	}
	return rows, pictures
}
