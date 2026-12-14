// Package mcoimg turns MCOimg chat images sent as channel data (GRP_DATA)
// into the text form a GRP_TXT chat image has, so that every reader of a
// stored picture converts it the same way.
//
// An app such as MeshCore One's Pixel Paint or MCO Advanced sends a channel
// picture as a GRP_DATA datagram. Its decrypted application_data is the MCO
// channel envelope (HDDen/meshcore-open docs/CHANNEL_APP_DATA.md):
//
//	senderNameLength (varuint) | senderName (UTF-8) | payload
//
// and the payload is byte-for-byte the Base91-decoded form of a text image:
//
//	data_type 0x0120, payload 0x13|body  ->  "im3:" + Base91(payload)
//	data_type 0x0120, payload 0x14|body  ->  "im4:" + Base91(body)
//	data_type 0xFFF0, legacy v0..v2      ->  "im:"  + Base91(payload)
package mcoimg

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const (
	// AppDataType is MCO Advanced's namespace: the envelope with a
	// subtype/revision byte. MCOimg is subtype 0x1.
	AppDataType = 0x0120
	// LegacyDataType is the MCOimg v1/v2 developer route ("im:" bytes).
	LegacyDataType = 0xFFF0

	v3Subtype        = 0x13 // subtype 0x1 (MCOimg) << 4 | version 3
	v4Subtype        = 0x14 // subtype 0x1 (MCOimg) << 4 | version 4
	legacyMaxVersion = 2    // im: header carries the version in its top two bits
	maxVaruintBytes  = 4    // LEB128 bytes; upstream rejects shift > 28
)

// Text converts a decrypted GRP_DATA application_data blob into the sender
// name and the equivalent text message ("im3:…", "im4:…" or "im:…"). ok is
// false for any other data type, an unknown MCO subtype, or a malformed
// envelope.
func Text(dataType int, blob []byte) (sender, text string, ok bool) {
	if dataType != AppDataType && dataType != LegacyDataType {
		return "", "", false
	}
	nameLen, n, ok := ReadVaruint(blob, maxVaruintBytes)
	if !ok || nameLen > uint64(len(blob)-n) {
		return "", "", false
	}
	nameEnd := n + int(nameLen)
	name := blob[n:nameEnd]
	payload := blob[nameEnd:]
	if !utf8.Valid(name) || len(payload) == 0 {
		return "", "", false
	}
	switch {
	case dataType == LegacyDataType:
		if int(payload[0]>>6) > legacyMaxVersion {
			return "", "", false
		}
		text = "im:" + Base91Encode(payload)
	case payload[0] == v3Subtype:
		text = "im3:" + Base91Encode(payload)
	case payload[0] == v4Subtype && len(payload) > 1:
		text = "im4:" + Base91Encode(payload[1:])
	default:
		return "", "", false // another MCO Advanced app subtype
	}
	return string(name), text, true
}

// MessageText is the stored text of a converted picture: "Sender: im3:…",
// or the bare image text when the envelope names no sender, as GRP_TXT.
func MessageText(sender, imageText string) string {
	if sender == "" {
		return imageText
	}
	return sender + ": " + imageText
}

// ReadVaruint reads an unsigned LEB128 value of at most maxBytes bytes and
// returns it with the number of bytes consumed.
func ReadVaruint(b []byte, maxBytes int) (value uint64, n int, ok bool) {
	for i := 0; i < len(b) && i < maxBytes; i++ {
		value |= uint64(b[i]&0x7f) << (7 * uint(i))
		if b[i]&0x80 == 0 {
			return value, i + 1, true
		}
	}
	return 0, 0, false
}

// FromDecodedJSON converts a stored GRP_DATA decoded_json written before the
// picture was given its text (by an ingestor that predates this package, or
// a row its backfill has not reached yet). It returns the updated JSON and
// the picture's channel; ok is false when the row is not a decrypted MCOimg
// picture or already has its text. Every other field is kept as stored;
// normalize, if not nil, fixes the channel name's casing as the decoder does.
func FromDecodedJSON(decodedJSON string, normalize func(string) string) (updated, channel string, ok bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(decodedJSON), &fields) != nil {
		return "", "", false
	}
	var p struct {
		Type             string `json:"type"`
		Channel          string `json:"channel"`
		DecryptionStatus string `json:"decryptionStatus"`
		DataType         *int   `json:"dataType"`
		DecryptedBlob    string `json:"decryptedBlob"`
		Text             string `json:"text"`
	}
	if json.Unmarshal([]byte(decodedJSON), &p) != nil {
		return "", "", false
	}
	if p.Type != "GRP_DATA" || p.DecryptionStatus != "decrypted" || p.DataType == nil ||
		p.Channel == "" || p.Text != "" {
		return "", "", false
	}
	blob, err := hex.DecodeString(p.DecryptedBlob)
	if err != nil {
		return "", "", false
	}
	sender, imageText, ok := Text(*p.DataType, blob)
	if !ok {
		return "", "", false
	}
	channel = p.Channel
	if normalize != nil {
		channel = normalize(channel)
	}
	set := func(key, value string) {
		raw, _ := json.Marshal(value)
		fields[key] = raw
	}
	set("channel", channel)
	set("text", MessageText(sender, imageText))
	if sender != "" {
		set("sender", sender)
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return "", "", false
	}
	return string(out), channel, true
}

const base91Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789" +
	"!#$%&()*+,./:;<=>?@[]^_`{|}~\""

// Base91Encode is basE91 with the MCOimg alphabet (as in every reference
// codec): 13 bits per pair when the low 13 bits are > 88, else 14.
func Base91Encode(data []byte) string {
	var sb strings.Builder
	sb.Grow(len(data)*123/100 + 2)
	var queue uint32
	var bits uint
	for _, c := range data {
		queue |= uint32(c) << bits
		bits += 8
		if bits > 13 {
			v := queue & 8191
			if v > 88 {
				queue >>= 13
				bits -= 13
			} else {
				v = queue & 16383
				queue >>= 14
				bits -= 14
			}
			sb.WriteByte(base91Alphabet[v%91])
			sb.WriteByte(base91Alphabet[v/91])
		}
	}
	if bits > 0 {
		sb.WriteByte(base91Alphabet[queue%91])
		if bits > 7 || queue > 90 {
			sb.WriteByte(base91Alphabet[queue/91])
		}
	}
	return sb.String()
}
