package lora

// The SNR and RSSI an observer reported, read as what was measured.
//
// Companion radios send RSSI as a signed byte (firmware
// examples/companion_radio/MyMesh.cpp, logRxRaw: (int8_t)(rssi)), so a
// reception below -128 dBm arrives as 1..127: -137 dBm becomes 119. A LoRa
// reception is never above 0 dBm, so a positive value is that byte, and
// subtracting 256 gives the dBm back.
//
// RSSI 0 is no reading (the observer sent none; firmware radios without an
// RSSI return 0 from getLastRSSI). An SNR of 0 next to it is the same empty
// pair, not a measured 0 dB.

// MeasuredRSSI returns the dBm a reported RSSI stands for; ok is false when
// it is no reading.
func MeasuredRSSI(v float64) (dbm float64, ok bool) {
	switch {
	case v == 0:
		return 0, false
	case v > 0 && v <= 127:
		return v - 256, true
	}
	return v, true
}

// SNRMeasured reports whether a reported SNR is a measurement, given the RSSI
// reported with it (rssiPresent false when there was none).
func SNRMeasured(snr, rssi float64, rssiPresent bool) bool {
	return !(snr == 0 && rssiPresent && rssi == 0)
}

// NormalizeSignal applies both to a pair of optional values.
func NormalizeSignal(snr, rssi *float64) (*float64, *float64) {
	if rssi == nil {
		return snr, nil
	}
	if snr != nil && !SNRMeasured(*snr, *rssi, true) {
		snr = nil
	}
	v, ok := MeasuredRSSI(*rssi)
	if !ok {
		return snr, nil
	}
	return snr, &v
}
