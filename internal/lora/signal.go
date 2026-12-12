package lora

// NormalizeSignal turns the SNR and RSSI an observer reported into what was
// measured, nil where nothing was.
//
// Companion radios send RSSI as a signed byte (firmware
// examples/companion_radio/MyMesh.cpp, logRxRaw: (int8_t)(rssi)), so a
// reception below -128 dBm arrives as 1..127: -137 dBm becomes 119. A LoRa
// reception is never above 0 dBm, so a positive value is that byte, and
// subtracting 256 gives the dBm back.
//
// RSSI 0 is no reading (the observer sent none); an SNR of 0 next to it is
// the same empty pair, not a measured 0 dB.
func NormalizeSignal(snr, rssi *float64) (*float64, *float64) {
	if rssi == nil {
		return snr, nil
	}
	v := *rssi
	switch {
	case v == 0:
		if snr != nil && *snr == 0 {
			snr = nil
		}
		return snr, nil
	case v > 0 && v <= 127:
		v -= 256
		return snr, &v
	}
	return snr, rssi
}
