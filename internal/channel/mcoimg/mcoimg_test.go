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
		{"five bytes", []byte{0x81, 0x80, 0x80, 0x80, 0x01}, 1 | 1<<28, 5, true},
		{"six bytes", []byte{0x81, 0x80, 0x80, 0x80, 0x80, 0x01}, 0, 0, false},
		{"non-minimal zero", []byte{0x80, 0x00}, 0, 0, false},
		{"non-minimal five", []byte{0x85, 0x80, 0x80, 0x80, 0x00}, 0, 0, false},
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

// Every MCOimg revision under 0x0120 becomes text, as MeshCore One maps it;
// only v4 drops its subtype byte.
func TestTextRevisions(t *testing.T) {
	body := []byte{0x01, 0x02, 0x03, 0x04, 0x05}
	for rev := 0; rev <= 15; rev++ {
		payload := append([]byte{byte(0x10 | rev)}, body...)
		sender, text, ok := Text(AppDataType, envelope("Ann", payload))
		want := "im" + strconv.Itoa(rev) + ":" + Base91Encode(payload)
		if rev == 4 {
			want = "im4:" + Base91Encode(body)
		}
		if !ok || sender != "Ann" || text != want {
			t.Errorf("revision %d: (%q, %q, %v), want %q", rev, sender, text, ok, want)
		}
	}
	// A header byte alone is still a (damaged) picture of that revision.
	if _, text, ok := Text(AppDataType, envelope("Ann", []byte{0x17})); !ok || text != "im7:"+Base91Encode([]byte{0x17}) {
		t.Errorf("header only: %q %v", text, ok)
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
		{"non-minimal name length", AppDataType, append([]byte{0x80, 0x00}, 0x13, 0x01)},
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
	if !MayNeedText(stored) {
		t.Fatal("MayNeedText = false for a picture without text")
	}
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
	if MayNeedText(updated) {
		t.Error("MayNeedText = true once the text is set")
	}
	for name, in := range map[string]string{
		"other data type":   strings.Replace(stored, `"dataType":288`, `"dataType":4660`, 1),
		"longer number":     strings.Replace(stored, `"dataType":288`, `"dataType":2880`, 1),
		"no decrypted blob": `{"type":"GRP_DATA","decryptionStatus":"no_key","dataType":288}`,
	} {
		if MayNeedText(in) {
			t.Errorf("MayNeedText(%s) = true", name)
		}
	}
	if legacy := strings.Replace(stored, `"dataType":288`, `"dataType":65520`, 1); !MayNeedText(legacy) {
		t.Error("MayNeedText = false for a legacy picture")
	}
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
