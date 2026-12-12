package main

import (
	"database/sql"
	"strconv"
	"testing"
)

// A companion's wrapped RSSI byte (119 for -137 dBm) is stored as dBm, and a
// 0/0 pair as no reading (lora.NormalizeSignal).
func TestInsertObservationStoresMeasuredSignal(t *testing.T) {
	s := newTestStore(t)
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		hash      string
		snr, rssi *float64
		want      string
	}{
		{"sig-wrapped", f(-14), f(119), "-14/-137"},
		{"sig-empty", f(0), f(0), "nil/nil"},
		{"sig-rssi-missing", f(6.25), f(0), "6.25/nil"},
		{"sig-plain", f(-4.5), f(-112), "-4.5/-112"},
	}
	for _, c := range cases {
		if _, err := s.InsertTransmission(&PacketData{Hash: c.hash, ObserverID: "sig-observer", PayloadType: 4, RouteType: 1,
			RawHex: "1100aa", PathJSON: "[]", SNR: c.snr, RSSI: c.rssi}); err != nil {
			t.Fatal(err)
		}
		var snr, rssi sql.NullFloat64
		if err := s.db.QueryRow(`SELECT o.snr, o.rssi FROM observations o JOIN transmissions t ON t.id = o.transmission_id WHERE t.hash = ?`, c.hash).Scan(&snr, &rssi); err != nil {
			t.Fatal(err)
		}
		str := func(v sql.NullFloat64) string {
			if !v.Valid {
				return "nil"
			}
			return formatSignal(v.Float64)
		}
		if got := str(snr) + "/" + str(rssi); got != c.want {
			t.Errorf("%s: stored %s, want %s", c.hash, got, c.want)
		}
	}
}

func formatSignal(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
