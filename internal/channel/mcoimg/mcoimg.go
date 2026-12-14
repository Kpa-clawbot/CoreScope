// Package mcoimg turns MCOimg chat images sent as channel data (GRP_DATA)
// into the text form a GRP_TXT chat image has, so that the ingestor (at
// decode and in its backfill) and the server (for rows it loads before that
// backfill reached them) store and show them the same way.
//
// An app such as MeshCore One's Pixel Paint or MCO Advanced sends a channel
// picture as a GRP_DATA datagram. Its decrypted application_data is the MCO
// channel envelope (HDDen/meshcore-open docs/CHANNEL_APP_DATA.md):
//
//	senderNameLength (varuint) | senderName (UTF-8) | payload
//
// and the payload is byte-for-byte the Base91-decoded form of a text image:
//
//	data_type 0x0120, payload 0x14|body  ->  "im4:" + Base91(body)
//	data_type 0x0120, payload 0x1N|body  ->  "imN:" + Base91(payload), N != 4
//	data_type 0xFFF0, legacy v0..v2      ->  "im:"  + Base91(payload)
//
// Every MCOimg revision N under 0x0120 maps to text, as MeshCore One's
// MCOImageCodec.text(fromAppPayload:) does: v3 ("im3:") is drawn, and a
// revision the viewer does not know keeps its payload as "imN:" text, which
// the frontend shows as an unsupported-image placeholder instead of dropping
// the message ("Rules for another implementation" in the same document).
package mcoimg

import (
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// AppDataType is MCO Advanced's namespace: the envelope with a
	// subtype/revision byte. MCOimg is subtype 0x1.
	AppDataType = 0x0120
	// LegacyDataType is the MCOimg v1/v2 developer route ("im:" bytes).
	LegacyDataType = 0xFFF0

	subtypeShift      = 4
	subtypeMCOimg     = 0x1
	revisionMask      = 0x0f
	revisionV4        = 4
	legacyMaxVersion  = 2 // im: header carries the version in its top two bits
	maxVaruintBytes   = 5 // the reference decoders accept at most five bytes
	varuintValueBits  = 7
	varuintMoreFlag   = 0x80
	varuintValueMask  = 0x7f
	maxSenderNameSize = 255 // application_data is at most 165 bytes
)

// Text converts a decrypted GRP_DATA application_data blob into the sender
// name and the equivalent text message ("im3:…", "im4:…", "im:…" or, for a
// revision without a viewer, "imN:…"). ok is false for any other data type,
// another MCO Advanced subtype (MCMP, MCOtxt, …), or a malformed envelope.
func Text(dataType int, blob []byte) (sender, text string, ok bool) {
	if dataType != AppDataType && dataType != LegacyDataType {
		return "", "", false
	}
	nameLen, n, ok := ReadVaruint(blob, maxVaruintBytes)
	if !ok || nameLen > maxSenderNameSize || nameLen > uint64(len(blob)-n) {
		return "", "", false
	}
	nameEnd := n + int(nameLen)
	name := blob[n:nameEnd]
	payload := blob[nameEnd:]
	if !utf8.Valid(name) || len(payload) == 0 {
		return "", "", false
	}
	if dataType == LegacyDataType {
		if int(payload[0]>>6) > legacyMaxVersion {
			return "", "", false
		}
		return string(name), "im:" + Base91Encode(payload), true
	}
	if payload[0]>>subtypeShift != subtypeMCOimg {
		return "", "", false // another MCO Advanced subtype
	}
	revision := int(payload[0] & revisionMask)
	if revision == revisionV4 {
		if len(payload) < 2 {
			return "", "", false
		}
		return string(name), "im4:" + Base91Encode(payload[1:]), true
	}
	return string(name), "im" + strconv.Itoa(revision) + ":" + Base91Encode(payload), true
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
// returns it with the number of bytes consumed. A truncated value, one
// longer than maxBytes, or a non-minimal one (a final group of zero after the
// first byte, which MeshCore One rejects too) is not ok.
func ReadVaruint(b []byte, maxBytes int) (value uint64, n int, ok bool) {
	for i := 0; i < len(b) && i < maxBytes; i++ {
		group := b[i] & varuintValueMask
		value |= uint64(group) << (varuintValueBits * uint(i))
		if b[i]&varuintMoreFlag == 0 {
			if i > 0 && group == 0 {
				return 0, 0, false
			}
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

// MayNeedText is a cheap pre-check for FromDecodedJSON: false means the
// decoded JSON (as encoding/json writes it) cannot be a GRP_DATA picture
// still waiting for its text, so a caller loading many rows can skip the
// JSON parse. Only a decrypted blob of an MCOimg data type passes.
func MayNeedText(decodedJSON string) bool {
	return strings.Contains(decodedJSON, `"decryptedBlob"`) && !strings.Contains(decodedJSON, `"text":`) &&
		(hasDataType(decodedJSON, appDataTypeJSON) || hasDataType(decodedJSON, legacyDataTypeJSON))
}

// The dataType members MayNeedText looks for, as encoding/json writes them.
var (
	appDataTypeJSON    = `"dataType":` + strconv.Itoa(AppDataType)
	legacyDataTypeJSON = `"dataType":` + strconv.Itoa(LegacyDataType)
)

// hasDataType reports whether member ("dataType":288) occurs in decodedJSON
// as a whole value, not as the prefix of a longer number.
func hasDataType(decodedJSON, member string) bool {
	return strings.Contains(decodedJSON, member+",") || strings.Contains(decodedJSON, member+"}")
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
