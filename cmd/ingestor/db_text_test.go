package main

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/meshcore-analyzer/dbx"
)

// PostgreSQL refuses a text value that is not valid UTF-8 or holds a NUL
// (SQLSTATE 22021); SQLite stores the bytes. The ingestor must hand neither
// backend such a value, so that both store the same and neither loses the row.

// storable reports whether PostgreSQL accepts s in a text column.
func storable(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0
}

func TestDBText(t *testing.T) {
	for _, c := range []struct{ what, in, want string }{
		{"empty", "", ""},
		{"ASCII", "meshcore/SJC/obs1/packets", "meshcore/SJC/obs1/packets"},
		{"multi-byte", "Gent Zuid ✈ 🔥", "Gent Zuid ✈ 🔥"},
		{"a U+FFFD already there", "a\uFFFDb", "a\uFFFDb"},
		{"invalid byte", "a\xffb", "a\uFFFDb"},
		{"one U+FFFD for each invalid byte", "a\xf0\x9f\x94", "a\uFFFD\uFFFD\uFFFD"},
		{"NUL padding", "be-vli\x00\x00", "be-vli"},
		{"NUL inside", "r\x00x", "rx"},
		{"both", "\x00a\xff\x00", "a\uFFFD"},
		{"other control characters are text", "a\tb\nc\x01", "a\tb\nc\x01"},
	} {
		if got := dbText(c.in); got != c.want || !storable(got) {
			t.Errorf("%s: dbText(%q) = %q, want %q", c.what, c.in, got, c.want)
		}
	}
}

func TestWithoutNULEscapes(t *testing.T) {
	type doc struct {
		A string `json:"a"`
	}
	for _, c := range []struct{ what, in, want string }{
		{"none", `{"a":"be-vli"}`, `{"a":"be-vli"}`},
		{"padding", `{"a":"be-vli\u0000\u0000"}`, `{"a":"be-vli"}`},
		{"inside", `{"a":"r\u0000x"}`, `{"a":"rx"}`},
		{"other escapes stay", `{"a":"\u00e9\n\"\u0000\ud83d\udd25\/"}`, `{"a":"\u00e9\n\"\ud83d\udd25\/"}`},
		{"an escaped backslash, then the letters u0000", `{"a":"C:\\u0000"}`, `{"a":"C:\\u0000"}`},
		{"an escaped backslash, then a NUL", `{"a":"\\\u0000"}`, `{"a":"\\"}`},
		{"in a key and nested", `{"a":"","k\u0000":{"b":["x\u0000y"]}}`, `{"a":"","k":{"b":["xy"]}}`},
	} {
		in := []byte(c.in)
		got := withoutNULEscapes(in)
		if string(got) != c.want {
			t.Errorf("%s: withoutNULEscapes(%s) = %s, want %s", c.what, c.in, got, c.want)
		}
		if string(in) != c.in {
			t.Errorf("%s: the caller's document was changed to %s", c.what, in)
		}
		// Removing the escape is dropping the NUL from the decoded string.
		var before, after doc
		if err := json.Unmarshal(in, &before); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if err := json.Unmarshal(got, &after); err != nil {
			t.Fatalf("%s: cleaned document: %v", c.what, err)
		}
		if want := strings.ReplaceAll(before.A, "\x00", ""); after.A != want || !storable(after.A) {
			t.Errorf("%s: decodes to %q, want %q", c.what, after.A, want)
		}
	}
	// A document cut short ends in half an escape; it stays invalid JSON.
	if got := withoutNULEscapes([]byte(`{"a":"\u0000\`)); string(got) != `{"a":"\` {
		t.Errorf("cut document = %s", got)
	}
	// JSON has no other way to put a NUL in a string, and an invalid byte
	// decodes as U+FFFD: what handleMessage relies on.
	var d doc
	if err := json.Unmarshal([]byte("{\"a\":\"x\x00y\"}"), &d); err == nil {
		t.Errorf("a raw NUL in a JSON string decoded to %q", d.A)
	}
	if err := json.Unmarshal([]byte("{\"a\":\"Caf\xe9\"}"), &d); err != nil || d.A != "Caf\uFFFD" {
		t.Errorf("an invalid byte in a JSON string decoded to %q, %v", d.A, err)
	}
}

// The checks run for every MQTT message: they must not copy what is clean.
func TestStorableTextChecksDoNotAllocate(t *testing.T) {
	if raceEnabled {
		t.Skip("allocation counts are not stable under -race")
	}
	topic := "meshcore/SJC/" + strings.Repeat("ab", 32) + "/packets"
	payload := []byte(`{"raw":"` + strings.Repeat("0A", 120) + `","SNR":5.5,"RSSI":-101,"origin":"Gent Zuid ✈"}`)
	if n := testing.AllocsPerRun(100, func() {
		_ = dbText(topic)
		_ = withoutNULEscapes(payload)
	}); n != 0 {
		t.Errorf("%.0f allocations for a clean message, want 0", n)
	}
}

func BenchmarkStorableTextChecks(b *testing.B) {
	topic := "meshcore/SJC/" + strings.Repeat("ab", 32) + "/packets"
	payload := []byte(`{"raw":"` + strings.Repeat("0A", 120) + `","SNR":5.5,"RSSI":-101,"origin":"Gent Zuid ✈","timestamp":"2026-01-01T00:00:00Z"}`)
	b.Run("clean", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = dbText(topic)
			_ = withoutNULEscapes(payload)
		}
	})
	padded := []byte(`{"target":"` + strings.Repeat("ab", 32) + `","regions":["be","be-vli\u0000\u0000"]}`)
	b.Run("NUL escapes", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = dbText(topic)
			_ = withoutNULEscapes(padded)
		}
	})
}

// namedAdvertPayload is advertPayload with the name flag set (0x81: chat,
// has name), so the bytes after the flags decode as the node's name.
func namedAdvertPayload(pubkey byte, name string) []byte {
	p := advertPayload(pubkey, "")
	p[len(p)-1] = 0x81
	return append(p, name...)
}

// cutAdvertName is a name as firmware before 79dc1de6 (2026-07-20) puts it on
// air: copied byte by byte until the 32-byte advert data is full, here 31
// bytes ending in the first 3 of an emoji's 4. Decoded, each stray byte is a
// 3-byte U+FFFD: 37 bytes, of which 31 fit in the decoder's 32.
var (
	cutAdvertName     = strings.Repeat("🔥", 8)[:31]
	cutAdvertNameWant = strings.Repeat("🔥", 7) + "\uFFFD"
)

// The decoder caps a name at 32 bytes after replacing stray bytes with
// U+FFFD. The cap must not split a character.
func TestAdvertNameCutOnRuneBoundary(t *testing.T) {
	for _, c := range []struct{ what, onAir, want string }{
		{"31 bytes ending in 3 of an emoji's 4", cutAdvertName, cutAdvertNameWant},
		{"30 ASCII and a lead byte", strings.Repeat("a", 30) + "\xf0", strings.Repeat("a", 30)},
		{"29 ASCII and 2 of 4 bytes", strings.Repeat("a", 29) + "\xf0\x9f", strings.Repeat("a", 29) + "\uFFFD"},
		{"bytes of a corrupted frame", strings.Repeat("\xff", 20), strings.Repeat("\uFFFD", 10)},
		{"too long, 2-byte characters", strings.Repeat("é", 17), strings.Repeat("é", 16)},
		{"too long, 3-byte characters", strings.Repeat("€", 11), strings.Repeat("€", 10)},
		{"too long, ASCII", strings.Repeat("x", 40), strings.Repeat("x", 32)},
		{"fits", "Gent Zuid ✈", "Gent Zuid ✈"},
		{"cut on air, fits", "Node \xf0\x9f\x94", "Node \uFFFD\uFFFD\uFFFD"},
	} {
		got := decodeAdvert(namedAdvertPayload(0x11, c.onAir), false).Name
		if got != c.want || !storable(got) || len(got) > 32 {
			t.Errorf("%s: name = %q (%d bytes, valid UTF-8 %v), want %q", c.what, got, len(got), utf8.ValidString(got), c.want)
		}
	}
}

// Whatever arrives on air, no string the decoder returns is one PostgreSQL
// refuses: Payload.Name is stored as it is (nodes, dropped_packets).
func TestDecodedTextIsStorable(t *testing.T) {
	check := func(raw string, keys map[string]string) {
		t.Helper()
		decoded, err := DecodePacket(raw, keys, false)
		if err != nil {
			t.Fatalf("frame %s: %v", raw, err)
		}
		p := reflect.ValueOf(decoded.Payload)
		for f := 0; f < p.NumField(); f++ {
			if v := p.Field(f); v.Kind() == reflect.String && !storable(v.String()) {
				t.Fatalf("frame %s: Payload.%s = %q", raw, p.Type().Field(f).Name, v.String())
			}
		}
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 5000; i++ {
		payloadType := PayloadADVERT
		if i%2 == 1 {
			payloadType = rng.Intn(16)
		}
		frame := []byte{byte(payloadType<<2) | RouteFlood, 0} // no hops
		body := make([]byte, rng.Intn(maxPacketPayload+1))
		rng.Read(body)
		check(hex.EncodeToString(append(frame, body...)), nil)
	}
	// Decrypted group text: taken as text only when valid UTF-8, up to its
	// first NUL.
	key := deriveHashtagChannelKey("#storable")
	for _, text := range []string{"alice: caf\xe9", "bob: hi\x00there", "\xff\xfe\xfd", "🔥: ok"} {
		check(grpTxtFrame(t, key, text), map[string]string{"#storable": key})
	}
}

// The key catalogue is the other JSON document from outside. The name of a
// channel with its own secret is stored as given: catalog_keys.name, then
// transmissions.channel_hash for every message the key decrypts.
func TestCatalogNamesAreStorable(t *testing.T) {
	cat, err := parseKeyCatalog([]byte(`{"channels":[{"n":"Priv\u0000ate\u0000","s":"00112233445566778899aabbccddeeff"},` +
		"{\"n\":\"Caf\xe9\",\"s\":\"ffeeddccbbaa99887766554433221100\"}]}"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cat.Channels {
		names = append(names, c.Name)
	}
	if want := []string{"Private", "Caf\uFFFD"}; !reflect.DeepEqual(names, want) {
		t.Errorf("channel names = %q, want %q", names, want)
	}
}

// textColumn returns the one text value q selects, "" for NULL or no row.
func textColumn(t *testing.T, db *sql.DB, q string) string {
	t.Helper()
	var v sql.NullString
	if err := db.QueryRow(q).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

// requireStorableText fails for every text value in tables that PostgreSQL
// refuses.
func requireStorableText(t *testing.T, db *sql.DB, tables ...string) {
	t.Helper()
	for _, table := range tables {
		rows, err := db.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		cols, _ := rows.Columns()
		rows.Close()
		for _, row := range dumpRows(t, db, "SELECT * FROM "+table, len(cols)) {
			for i, v := range row {
				if s, ok := v.(string); ok && !storable(s) {
					t.Errorf("%s.%s holds %q", table, cols[i], s)
				}
			}
		}
	}
}

// Every way a message can carry text PostgreSQL refuses: a name cut inside a
// character (signed, so it reaches nodes; forged, so it reaches
// dropped_packets), the bytes of a corrupted frame, a NUL in a JSON string (a
// \u0000 escape: C-string padding, seen from real clients), an invalid byte
// in a JSON string and in the topic. Each is stored, repaired, on both
// backends.
func TestUnstorableTextIngest(t *testing.T) {
	onBothStores(t, func(t *testing.T, s *Store) {
		var logged bytes.Buffer
		orig := log.Writer()
		log.SetOutput(&logged)
		defer log.SetOutput(orig)

		validate := true
		cfg := &Config{
			ValidateSignatures: &validate,
			ClientRxCoverage:   &ClientRxCoverageConfig{Enabled: true},
			ClientRegions:      &ClientRegionsConfig{Enabled: true},
		}
		send := func(topic, payload string) {
			t.Helper()
			handleMessage(s, "test", MQTTSource{Name: "test"}, &mockMessage{topic: topic, payload: []byte(payload)}, nil, nil, cfg)
		}

		pub, priv, _ := ed25519.GenerateKey(nil)
		node := hex.EncodeToString(pub)
		signed := buildAdvertHex(pub, priv, 1700000000, append([]byte{0x81}, cutAdvertName...))
		forged := "1100" + hex.EncodeToString(namedAdvertPayload(0x66, cutAdvertName))
		corrupted := "1100" + hex.EncodeToString(namedAdvertPayload(0x67, strings.Repeat("\xff", 20)))

		send("meshcore/SJC/obs1/packets", `{"raw":"`+signed+`","origin":"Obs One","direction":"rx\u0000","region":"SJ\u0000C","rx_radio_id":"r\u00001"}`)
		send("meshcore/SJC/obs1/packets", `{"raw":"`+forged+`","origin":"Obs\u0000 One"}`)
		send("meshcore/SJC/obs1/packets", `{"raw":"`+corrupted+`","origin":"Obs One"}`)
		send("meshcore/SJC/obs2/packets", "{\"raw\":\""+signed+"\",\"origin\":\"Caf\xe9\",\"direction\":\"r\xffx\"}")
		send("meshcore/message/channel/1", `{"text":"bob: hi\u0000there","channel_idx":"7\u0000"}`)
		send("meshcore/message/channel/\xff9", `{"text":"eve: yo"}`)
		send("meshcore/message/direct/1", `{"text":"bob: psst","direction":"tx\u0000"}`)
		send("meshcore/client/"+testCompanionPK+"/packets", `{"raw":"`+signed+`","direction":"rx","origin":"My\u0000Mob","gps":{"lat":51.05,"lon":3.72}}`)
		send("meshcore/client/"+testCompanionPK+"/regions", `{"target":"`+testTargetPK+`","regions":["be","be\u0000vli","nl\u0000\u0000"]}`)
		send("meshcore/SJC/obs1/neighbors", `{"timestamp":"`+time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)+
			`","origin_id":"`+node+`","self":{"scopes":"be\u0000\u0000,eu"}}`)

		if n := s.Stats.WriteErrors.Load(); n != 0 {
			t.Errorf("%d write errors", n)
		}
		if out := logged.String(); strings.Contains(out, "error") || strings.Contains(out, "ERROR") {
			t.Errorf("errors logged:\n%s", out)
		}
		const obsDirection = `SELECT o.direction FROM observations o JOIN observers b ON b.idx = o.observer_idx WHERE b.id = `
		for _, c := range []struct{ what, want, query string }{
			{"nodes.name", cutAdvertNameWant, `SELECT name FROM nodes WHERE public_key = '` + node + `'`},
			{"dropped_packets.node_name, forged", cutAdvertNameWant, `SELECT node_name FROM dropped_packets WHERE node_pubkey LIKE '66%'`},
			{"dropped_packets.observer_name", "Obs One", `SELECT observer_name FROM dropped_packets WHERE node_pubkey LIKE '66%'`},
			{"dropped_packets.node_name, corrupted", strings.Repeat("\uFFFD", 10), `SELECT node_name FROM dropped_packets WHERE node_pubkey LIKE '67%'`},
			{"observers.iata", "SJC", `SELECT iata FROM observers WHERE id = 'obs1'`},
			{"observers.name, invalid byte", "Caf\uFFFD", `SELECT name FROM observers WHERE id = 'obs2'`},
			{"observations.direction", "rx", obsDirection + `'obs1'`},
			{"observations.direction, invalid byte", "r\uFFFDx", obsDirection + `'obs2'`},
			{"observation_radios.radio_id", "r1", `SELECT radio_id FROM observation_radios`},
			{"transmissions.channel_hash", "ch7", `SELECT channel_hash FROM transmissions WHERE decoded_json LIKE '%hithere%'`},
			{"transmissions.channel_hash, from the topic", "ch\uFFFD9", `SELECT channel_hash FROM transmissions WHERE decoded_json LIKE '%eve: yo%'`},
			{"observations.direction, direct message", "tx", `SELECT o.direction FROM observations o JOIN transmissions t ON t.id = o.transmission_id WHERE t.payload_type = 2`},
			{"client_observers.name", "MyMob", `SELECT name FROM client_observers`},
			{"node_declared_regions.regions_csv", "be,bevli,nl", `SELECT regions_csv FROM node_declared_regions`},
			{"nodes.configured_scope", "#be,#eu", `SELECT configured_scope FROM nodes WHERE public_key = '` + node + `'`},
		} {
			if got := textColumn(t, s.db, c.query); got != c.want {
				t.Errorf("%s = %q, want %q", c.what, got, c.want)
			}
		}
		// json.Marshal has always written U+FFFD for a stray byte, so the
		// column and decoded_json now agree. A NUL kept as an escape would
		// fail the first cast of decoded_json to jsonb.
		advert := textColumn(t, s.db, `SELECT decoded_json FROM transmissions WHERE payload_type = 4`)
		if !strings.Contains(advert, `"name":"`+cutAdvertNameWant+`"`) {
			t.Errorf("advert decoded_json = %s, want name %q", advert, cutAdvertNameWant)
		}
		if got := textColumn(t, s.db, `SELECT decoded_json FROM transmissions WHERE decoded_json LIKE '%there%'`); !strings.Contains(got, `"bob: hithere"`) {
			t.Errorf("channel decoded_json = %s, want the text without its NUL", got)
		}
		requireStorableText(t, s.db, "transmissions", "observations", "observation_radios", "observers", "nodes",
			"dropped_packets", "client_observers", "client_receptions", "node_declared_regions", "observer_neighbor_reports")
	})
}

// What PostgreSQL refuses is a refusal, not an outage: the insert is not held
// and retried (insert_retry.go). A value that got past handleMessage would
// cost one error and its row, never a stall.
func TestRefusedTextIsNotHeld(t *testing.T) {
	s := openPostgresTestStore(t, filepath.Join(t.TempDir(), "meshcore.db"))
	r := insertRetrier{now: time.Now, sleep: func(time.Duration) { t.Fatal("a refused insert was held") }}
	for i, channel := range []string{"ch\xff", "ch\x00"} {
		_, err := r.insertTransmissionHolding(s, "test", &PacketData{
			Hash: "refused" + string(rune('0'+i)), RawHex: "0A00", Timestamp: time.Now().UTC().Format(time.RFC3339),
			PayloadType: 5, PathJSON: "[]", DecodedJSON: "{}", ChannelHash: channel,
		}, nil)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "22021" {
			t.Fatalf("channel_hash %q: err = %v, want SQLSTATE 22021", channel, err)
		}
		if dbx.IsTransientConnError(err) {
			t.Errorf("channel_hash %q: %v counts as a transient connection error", channel, err)
		}
	}
	var stored int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("%d transmissions stored (%v), want 0", stored, err)
	}
}
