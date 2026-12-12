package lora

import (
	"strconv"
	"testing"
)

func TestNormalizeSignal(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	str := func(p *float64) string {
		if p == nil {
			return "nil"
		}
		return formatFloat(*p)
	}
	cases := []struct {
		name              string
		snr, rssi         *float64
		wantSNR, wantRSSI string
	}{
		{"plain reading", f(-4.5), f(-112), "-4.5", "-112"},
		{"wrapped -137 dBm arrives as 119", f(-14), f(119), "-14", "-137"},
		{"wrapped -129 dBm arrives as 127", f(-12), f(127), "-12", "-129"},
		{"-128 dBm fits the byte", f(-11), f(-128), "-11", "-128"},
		{"0/0 is no reading", f(0), f(0), "nil", "nil"},
		{"RSSI 0 with a measured SNR keeps the SNR", f(6.25), f(0), "6.25", "nil"},
		{"SNR 0 with a real RSSI is a measured 0 dB", f(0), f(-95), "0", "-95"},
		{"no RSSI", f(3), nil, "3", "nil"},
		{"nothing", nil, nil, "nil", "nil"},
		{"above the byte range is left as reported", f(-3), f(200), "-3", "200"},
		{"SNR 0 with no RSSI at all is kept", f(0), nil, "0", "nil"},
	}
	for _, c := range cases {
		snr, rssi := NormalizeSignal(c.snr, c.rssi)
		if str(snr) != c.wantSNR || str(rssi) != c.wantRSSI {
			t.Errorf("%s: got snr %s rssi %s, want %s %s", c.name, str(snr), str(rssi), c.wantSNR, c.wantRSSI)
		}
	}
}

func TestNormalizeSignalDoesNotWriteThroughItsArguments(t *testing.T) {
	r := 119.0
	_, got := NormalizeSignal(nil, &r)
	if r != 119 || got == &r {
		t.Errorf("input changed to %v or aliased", r)
	}
}

func formatFloat(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

func TestSNRMeasuredNeedsBothZeros(t *testing.T) {
	if !SNRMeasured(0, 0, false) {
		t.Error("SNR 0 with no RSSI reported is a measurement")
	}
	if SNRMeasured(0, 0, true) {
		t.Error("SNR 0 with RSSI 0 is the empty pair")
	}
	if !SNRMeasured(0, -90, true) {
		t.Error("SNR 0 with a real RSSI is a measurement")
	}
}
