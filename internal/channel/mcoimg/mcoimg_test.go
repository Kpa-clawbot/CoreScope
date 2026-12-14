package mcoimg

import (
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func envelope(sender string, payload []byte) []byte {
	out := []byte{byte(len(sender))} // test names are < 128 bytes
	out = append(out, sender...)
	return append(out, payload...)
}

func TestReadVaruint(t *testing.T) {
	cases := []struct {
		name  string
		in    []byte
		value uint64
		n     int
		ok    bool
	}{
		{"zero", []byte{0x00}, 0, 1, true},
		{"one byte", []byte{0x05, 0xff}, 5, 1, true},
		{"two bytes", []byte{0xc8, 0x01}, 200, 2, true},
		{"truncated", []byte{0x80, 0x80}, 0, 0, false},
		{"empty", nil, 0, 0, false},
	}
	for _, c := range cases {
		v, n, ok := ReadVaruint(c.in, maxVaruintBytes)
		if v != c.value || n != c.n || ok != c.ok {
			t.Errorf("%s: (%d, %d, %v), want (%d, %d, %v)", c.name, v, n, ok, c.value, c.n, c.ok)
		}
	}
}

func TestText(t *testing.T) {
	body := []byte{0x01, 0x02, 0x03, 0x04, 0x05}
	v3 := append([]byte{v3Subtype}, body...)
	if s, text, ok := Text(AppDataType, envelope("Ann", v3)); !ok || s != "Ann" || text != "im3:"+Base91Encode(v3) {
		t.Errorf("v3: (%q, %q, %v)", s, text, ok)
	}
	if s, text, ok := Text(AppDataType, envelope("Ann", append([]byte{v4Subtype}, body...))); !ok || s != "Ann" || text != "im4:"+Base91Encode(body) {
		t.Errorf("v4: (%q, %q, %v)", s, text, ok)
	}
	legacy := []byte{0x40, 0x01, 0x02}
	if s, text, ok := Text(LegacyDataType, envelope("Ann", legacy)); !ok || s != "Ann" || text != "im:"+Base91Encode(legacy) {
		t.Errorf("legacy: (%q, %q, %v)", s, text, ok)
	}
	for _, c := range []struct {
		name     string
		dataType int
		blob     []byte
	}{
		{"MCMP", AppDataType, envelope("Ann", []byte{0x20, 0x01})},
		{"MCOtxt", AppDataType, envelope("Ann", []byte{0x31, 0x01})},
		{"v4 without body", AppDataType, envelope("Ann", []byte{0x14})},
		{"MeshCore Open namespace", 0x0100, envelope("Ann", []byte{0x13, 0x01})},
		{"legacy MCMP v2", 0xFFF1, envelope("Ann", []byte{0x13, 0x01})},
		{"legacy header version 3", LegacyDataType, envelope("Ann", []byte{0xc0, 0x01})},
		{"no payload", AppDataType, envelope("Ann", nil)},
	} {
		if s, text, ok := Text(c.dataType, c.blob); ok {
			t.Errorf("%s: converted to (%q, %q)", c.name, s, text)
		}
	}
}

func TestFromDecodedJSON(t *testing.T) {
	payload := []byte{0x13, 0x01, 0x02, 0x03, 0x04}
	blob := envelope("Alice", payload)
	stored := `{"type":"GRP_DATA","channel":"public","channelHash":17,"decryptionStatus":"decrypted","dataType":288,"dataLen":` +
		strconv.Itoa(len(blob)) + `,"decryptedBlob":"` + hex.EncodeToString(blob) + `","mac":"abcd"}`
	updated, channel, ok := FromDecodedJSON(stored, func(string) string { return "Public" })
	if !ok || channel != "Public" {
		t.Fatalf("(%q, %v)", channel, ok)
	}
	var got map[string]interface{}
	if err := json.Unmarshal([]byte(updated), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{
		"type": "GRP_DATA", "channel": "Public", "channelHash": 17.0, "decryptionStatus": "decrypted",
		"dataType": 288.0, "dataLen": float64(len(blob)), "decryptedBlob": hex.EncodeToString(blob), "mac": "abcd",
		"sender": "Alice", "text": "Alice: im3:" + Base91Encode(payload),
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("fields %v, want %v", got, want)
	}

	// Already converted, not a picture, not decrypted, or not JSON: unchanged.
	for name, in := range map[string]string{
		"converted":  updated,
		"other data": strings.Replace(stored, `"dataType":288`, `"dataType":4660`, 1),
		"no key":     strings.Replace(stored, `"decrypted"`, `"no_key"`, 1),
		"GRP_TXT":    strings.Replace(stored, `"GRP_DATA"`, `"GRP_TXT"`, 1),
		"bad hex":    strings.Replace(stored, hex.EncodeToString(blob), "zz", 1),
		"not JSON":   "{",
		"no channel": strings.Replace(stored, `"channel":"public"`, `"channel":""`, 1),
	} {
		if _, _, ok := FromDecodedJSON(in, nil); ok {
			t.Errorf("%s: converted", name)
		}
	}
}
