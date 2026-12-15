package main

import (
	"crypto/ed25519"
	"testing"
)

func TestRawPacketRegistersFirstObserverBeforeObservation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, packet := range []struct{ name, raw string }{
		{"ordinary", "0d00a1b2c3d4"},
		{"advert", buildAdvertHex(pub, priv, 1700000000, makeAppdata("Fixture"))},
	} {
		t.Run(packet.name, func(t *testing.T) {
			store, source := newTestContext(t)
			msg := newMockMsg("meshcore/TOPIC/receiver-a/packets", `{"raw":"`+packet.raw+`","origin":"Fixture receiver","region":"payload","direction":"rx","SNR":-7,"rx_radio_id":"secondary"}`)
			handleMessage(store, "test", source, msg, nil, nil, &Config{})
			var firstID int64
			if err := store.db.QueryRow("SELECT id FROM observations").Scan(&firstID); err != nil {
				t.Fatal(err)
			}
			// Redelivery must conflict with the first row, including its radio tag.
			handleMessage(store, "test", source, msg, nil, nil, &Config{})
			var count, attributed int
			if err := store.db.QueryRow(`
				SELECT COUNT(*), COUNT(CASE WHEN o.id = ? AND obs.id = 'receiver-a'
				    AND obs.name = 'Fixture receiver' AND obs.iata = 'PAYLOAD' AND obs.packet_count = 2
				    AND obs.last_packet_at IS NOT NULL AND o.snr = -7 AND r.radio_id = 'secondary' THEN 1 END)
				FROM observations o LEFT JOIN observers obs ON obs.idx = o.observer_idx
				LEFT JOIN observation_radios r ON r.observation_id = o.id`, firstID).Scan(&count, &attributed); err != nil {
				t.Fatal(err)
			}
			if count != 1 || attributed != 1 {
				t.Errorf("got %d observation rows and %d attributed originals after replay, want 1 and 1", count, attributed)
			}
		})
	}
}

func TestRawPacketObserverRegistrationBoundaries(t *testing.T) {
	store, source := newTestContext(t)
	const raw = "0d00a1b2c3d4"
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Changing signed app data leaves a well-formed ADVERT with an invalid signature.
	advert := buildAdvertHex(pub, priv, 1700000000, makeAppdata("Fixture"))
	rejected := newMockMsg("meshcore/REG/rejected/packets", `{"raw":"`+advert[:len(advert)-4]+`6100"}`)
	handleMessage(store, "test", source, rejected, nil, nil, &Config{})
	for range 2 {
		handleMessage(store, "test", source, newMockMsg("meshcore/REG//packets", `{"raw":"`+raw+`"}`), nil, nil, &Config{})
	}
	var observers, anonymous int
	if err := store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM observers),
		(SELECT COUNT(*) FROM observations WHERE observer_idx IS NULL)`).Scan(&observers, &anonymous); err != nil {
		t.Fatal(err)
	}
	if observers != 0 || anonymous != 2 {
		t.Errorf("got %d observers and %d anonymous reports, want 0 and 2", observers, anonymous)
	}
}

// A live status message updates the observer but is not a packet: after two
// status messages and one packet, Total Packets (packet_count) is 1.
func TestStatusMessageIsNotCountedAsPacket(t *testing.T) {
	store, source := newTestContext(t)
	status := newMockMsg("meshcore/TOPIC/receiver-s/status", `{"status":"online","origin":"Status receiver"}`)
	handleMessage(store, "test", source, status, nil, nil, &Config{})
	handleMessage(store, "test", source, status, nil, nil, &Config{})
	var count int
	if err := store.db.QueryRow(`SELECT packet_count FROM observers WHERE id = 'receiver-s'`).Scan(&count); err != nil {
		t.Fatalf("status did not create the observer: %v", err)
	}
	if count != 0 {
		t.Fatalf("after two status messages: packet_count %d, want 0", count)
	}
	packet := newMockMsg("meshcore/TOPIC/receiver-s/packets", `{"raw":"0d00a1b2c3d4","origin":"Status receiver","direction":"rx"}`)
	handleMessage(store, "test", source, packet, nil, nil, &Config{})
	if err := store.db.QueryRow(`SELECT packet_count FROM observers WHERE id = 'receiver-s'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("after one packet: packet_count %d (%v), want 1", count, err)
	}
}
