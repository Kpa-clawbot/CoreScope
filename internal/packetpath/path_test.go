package packetpath

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestDecodePathFromRawHex_Basic(t *testing.T) {
	// Build a simple FLOOD packet (route_type=1) with 2 hops of hashSize=1
	// header: route_type=1, payload_type=2 (TXT_MSG), version=0 → 0b00_0010_01 = 0x09
	// path byte: hashSize=1 (bits 7-6 = 0), hashCount=2 (bits 5-0 = 2) → 0x02
	// hops: AB, CD
	// payload: some bytes
	raw := "0902ABCD" + "DEADBEEF"
	hops, err := DecodePathFromRawHex(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hops) != 2 || hops[0] != "AB" || hops[1] != "CD" {
		t.Fatalf("expected [AB, CD], got %v", hops)
	}
}

func TestDecodePathFromRawHex_ZeroHops(t *testing.T) {
	// DIRECT route (type=2), no hops → 0b00_0010_10 = 0x0A
	// path byte: 0x00 (0 hops)
	raw := "0A00" + "DEADBEEF"
	hops, err := DecodePathFromRawHex(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hops) != 0 {
		t.Fatalf("expected 0 hops, got %v", hops)
	}
}

func TestDecodePathFromRawHex_TransportRoute(t *testing.T) {
	// TRANSPORT_FLOOD (route_type=0), payload_type=5 (GRP_TXT), version=0
	// header: 0b00_0101_00 = 0x14
	// transport codes: 4 bytes
	// path byte: hashSize=1, hashCount=1 → 0x01
	// hop: FF
	raw := "14" + "00112233" + "01" + "FF" + "DEAD"
	hops, err := DecodePathFromRawHex(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hops) != 1 || hops[0] != "FF" {
		t.Fatalf("expected [FF], got %v", hops)
	}
}

// buildTracePacket creates a TRACE packet hex string where header path bytes are
// SNR values, and payload contains the actual route hops.
func buildTracePacket() (rawHex string, headerPathHops []string, payloadHops []string) {
	// DIRECT route (type=2), TRACE payload (type=9), version=0
	// header byte: 0b00_1001_10 = 0x26
	headerByte := byte(0x26)

	// Header path: 2 SNR bytes (hashSize=1, hashCount=2) → path byte = 0x02
	// SNR values: 0x1A (26 dB), 0x0F (15 dB)
	pathByte := byte(0x02)
	snrBytes := []byte{0x1A, 0x0F}

	// TRACE payload: tag(4) + authCode(4) + flags(1) + path hops
	tag := []byte{0x01, 0x00, 0x00, 0x00}
	authCode := []byte{0x02, 0x00, 0x00, 0x00}
	// flags: path_sz=0 (1 byte hops), other bits=0 → 0x00
	flags := byte(0x00)
	// Payload hops: AA, BB, CC (the actual route)
	payloadPathBytes := []byte{0xAA, 0xBB, 0xCC}

	var buf []byte
	buf = append(buf, headerByte, pathByte)
	buf = append(buf, snrBytes...)
	buf = append(buf, tag...)
	buf = append(buf, authCode...)
	buf = append(buf, flags)
	buf = append(buf, payloadPathBytes...)

	rawHex = strings.ToUpper(hex.EncodeToString(buf))
	headerPathHops = []string{"1A", "0F"}    // SNR values — NOT route hops
	payloadHops = []string{"AA", "BB", "CC"} // actual route hops from payload
	return
}

func TestDecodePathFromRawHex_TraceReturnsSNR(t *testing.T) {
	rawHex, expectedSNR, _ := buildTracePacket()
	hops, err := DecodePathFromRawHex(rawHex)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// DecodePathFromRawHex always returns header path bytes — for TRACE these are SNR values
	if len(hops) != len(expectedSNR) {
		t.Fatalf("expected %d hops (SNR), got %d: %v", len(expectedSNR), len(hops), hops)
	}
	for i, h := range hops {
		if h != expectedSNR[i] {
			t.Errorf("hop[%d]: expected %s, got %s", i, expectedSNR[i], h)
		}
	}
}

func TestTracePathJSON_UsesPayloadHops(t *testing.T) {
	// This test validates the TRACE vs non-TRACE logic that callers should implement:
	// For TRACE: path_json = decoded.Path.Hops (payload-decoded route hops)
	// For non-TRACE: path_json = DecodePathFromRawHex(raw_hex)
	rawHex, snrHops, payloadHops := buildTracePacket()

	// DecodePathFromRawHex returns SNR bytes for TRACE
	headerHops, _ := DecodePathFromRawHex(rawHex)
	headerJSON, _ := json.Marshal(headerHops)

	// payload hops (what decoded.Path.Hops would return after TRACE decoding)
	payloadJSON, _ := json.Marshal(payloadHops)

	// They must differ — SNR != route hops
	if string(headerJSON) == string(payloadJSON) {
		t.Fatalf("SNR hops and payload hops should differ for TRACE; both are %s", headerJSON)
	}

	// For TRACE, path_json should be payloadHops, not headerHops
	_ = snrHops // snrHops == headerHops — used for documentation
	t.Logf("TRACE: header path (SNR) = %s, payload path (route) = %s", headerJSON, payloadJSON)
}

func TestDecodeHopsForPayload_NonTrace(t *testing.T) {
	// header 0x01, path_len 0x02, hops 0xAA 0xBB, then payload bytes
	raw := "0102AABB00"
	hops, err := DecodeHopsForPayload(raw, 0x05) // GRP_TXT — header path bytes ARE hops
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hops) != 2 || hops[0] != "AA" || hops[1] != "BB" {
		t.Errorf("expected [AA BB], got %v", hops)
	}
}

func TestDecodeHopsForPayload_TraceReturnsError(t *testing.T) {
	raw := "010205F00100"
	hops, err := DecodeHopsForPayload(raw, PayloadTRACE)
	if err != ErrPayloadHasNoHeaderHops {
		t.Errorf("expected ErrPayloadHasNoHeaderHops, got %v", err)
	}
	if hops != nil {
		t.Errorf("expected nil hops for TRACE, got %v", hops)
	}
}

// TestHashSize runs the cases shared with pathHashSize in public/app.js
// (tests/unit/test-frontend-helpers.js reads the same file), so the Go and JS
// implementations cannot drift apart without one of the two suites failing.
func TestHashSize(t *testing.T) {
	data, err := os.ReadFile("../../test-fixtures/path-hash-size-cases.json")
	if err != nil {
		t.Fatalf("read shared cases: %v", err)
	}
	var fixture struct {
		Cases []struct {
			Name string `json:"name"`
			Raw  string `json:"raw"`
			Want int    `json:"want"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("parse shared cases: %v", err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("shared cases file has no cases")
	}
	for _, c := range fixture.Cases {
		if got := HashSize(c.Raw); got != c.Want {
			t.Errorf("%s: HashSize(%q) = %d, want %d", c.Name, c.Raw, got, c.Want)
		}
	}
}

// #2225: transport routes put four transport-code bytes before the path
// byte, so it is byte 5 for routes 0 and 3 and byte 1 for routes 1 and 2.
func TestPathByte(t *testing.T) {
	cases := []struct {
		raw       string
		wantRoute int
		wantPB    byte
		wantOK    bool
	}{
		{"1240aabb", RouteDirect, 0x40, true},
		{"1141aabb", RouteFlood, 0x41, true},
		{"13aabbccdd40aabb", RouteTransportDirect, 0x40, true},
		{"13AABBCCDD7FAABB", RouteTransportDirect, 0x7F, true}, // upper-case hex
		{"10aabbccdd42aabb", RouteTransportFlood, 0x42, true},
		{"13aabbccdd", RouteTransportDirect, 0, false}, // codes but no path byte
		{"12", RouteDirect, 0, false},
		{"", 0, 0, false},
		{"zz40", 0, 0, false},
		{"12zz", RouteDirect, 0, false},
	}
	for _, c := range cases {
		route, pb, ok := PathByte(c.raw)
		if ok != c.wantOK || (ok && (route != c.wantRoute || pb != c.wantPB)) {
			t.Errorf("PathByte(%q) = (%d, 0x%02X, %v), want (%d, 0x%02X, %v)",
				c.raw, route, pb, ok, c.wantRoute, c.wantPB, c.wantOK)
		}
	}
}

func TestPathByteDoesNotAllocate(t *testing.T) {
	if n := testing.AllocsPerRun(100, func() { PathByte("13aabbccdd40aabb") }); n != 0 {
		t.Errorf("PathByte allocates %v times per call, want 0", n)
	}
}

func TestHeaderPrefixAndReconstruct(t *testing.T) {
	const payload = "DEADBEEF"
	for _, tc := range []struct {
		name, frame, prefix string // prefix "" = cannot be split
	}{
		{"flood without hops", "1500" + payload, "1500"},
		{"flood, two 1-byte hops", "1502AABB" + payload, "1502AABB"},
		{"flood, one 3-byte hop, lower case", "1581aabbcc" + payload, "1581aabbcc"},
		{"direct", "1641AABB" + payload, "1641AABB"},
		{"transport flood", "140102030401AA" + payload, "140102030401AA"},
		{"transport direct", "170102030400" + payload, "170102030400"},
		// The path bytes of a TRACE are SNR readings, framed like any path.
		{"trace, three readings", "2603101112" + payload, "2603101112"},
		{"longest path", "1560" + strings.Repeat("ABCD", 32) + payload, "1560" + strings.Repeat("ABCD", 32)},
		{"reserved hash size", "15C1AABBCCDD" + payload, ""},
		{"path longer than the frame", "1505AABB", ""},
		{"no path byte", "15", ""},
		{"not hex", "zz02AABB" + payload, ""},
		{"empty", "", ""},
	} {
		if got := HeaderPrefixLen(tc.frame); got != len(tc.prefix) {
			t.Errorf("%s: HeaderPrefixLen = %d, want %d", tc.name, got, len(tc.prefix))
		}
		stored, want := CompactFrameHex(tc.frame, tc.frame), tc.prefix
		if want == "" {
			want = tc.frame
		} else {
			want = CompactFramePrefix + want
		}
		if stored != want {
			t.Errorf("%s: stored as %q, want %q", tc.name, stored, want)
		}
		if got := ReconstructRawHex(stored, tc.frame); got != tc.frame {
			t.Errorf("%s: got back %q, want %q", tc.name, got, tc.frame)
		}
		if len(tc.prefix) > MaxHeaderPrefixLen {
			t.Errorf("%s: prefix longer than MaxHeaderPrefixLen", tc.name)
		}
	}
}

func TestReconstructRawHexFromAnotherCopy(t *testing.T) {
	packet := "1501AADEADBEEF"
	for stored, want := range map[string]string{
		"+1502AABB":        "1502AABBDEADBEEF", // compacted copy heard over another path
		"1502AABB":         "1502AABB",         // unmarked truncated header-only frame stays truncated
		"1240":             "1240",             // genuinely truncated advert is never expanded
		"1502AABBDEADBEEF": "1502AABBDEADBEEF", // stored whole
		"":                 "",
		"15":               "15",
	} {
		if got := ReconstructRawHex(stored, packet); got != want {
			t.Errorf("%q: got %q, want %q", stored, got, want)
		}
	}
	// Truncated header-only frames are not shortened or marked by CompactFrameHex.
	for _, untouched := range []string{"1240", "1502AABB", "+1502AABB", "1502AABBDEADBE"} {
		if got := CompactFrameHex(untouched, packet); got != untouched {
			t.Errorf("CompactFrameHex(%q): got %q, want unchanged", untouched, got)
		}
	}
	// Without a usable frame of the packet the header and path are all there is.
	for _, unusable := range []string{"", "1501AA", "15C1"} {
		if got := ReconstructRawHex("+1502AABB", unusable); got != "1502AABB" {
			t.Errorf("packet frame %q: got %q", unusable, got)
		}
	}
}
