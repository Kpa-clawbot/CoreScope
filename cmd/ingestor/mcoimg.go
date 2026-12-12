package main

// MCOimg chat images sent as channel data (GRP_DATA) instead of text.
//
// Apps such as MeshCore One's Pixel Paint and MCO Advanced send a channel
// picture as a GRP_DATA datagram. Its decrypted blob (decoder.go, after
// data_type + data_len) is the MCO channel envelope:
//
//	senderNameLength (unsigned LEB128) | senderName (UTF-8) | payload
//
// and the payload is byte-for-byte the Base91-decoded form of a text image:
//
//	data_type 0x0120, payload 0x13|body  ->  "im3:" + Base91(payload)
//	data_type 0x0120, payload 0x14|body  ->  "im4:" + Base91(body)
//	data_type 0xFFF0, legacy v0..v2      ->  "im:"  + Base91(payload)
//
// Source: HDDen/meshcore-open docs/mcoimg-js (MIGRATION_V3.md,
// parseMcoImageEnvelope in mcoimg-browser.global.js) and
// docs/mcoimg_v4_reference.md. Converting here means a binary picture is
// stored with the same text/sender a chat image has, so the channel API,
// the live feed and the frontend renderer (public/mco-image.js) need no
// second code path.

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"strings"
	"unicode/utf8"
)

const (
	mcoImageAppDataType    = 0x0120 // MCO Advanced app data: MCOimg v3 (0x13), v4 (0x14)
	mcoImageLegacyDataType = 0xFFF0 // MCOimg v1/v2 developer route
	mcoImageV3Subtype      = 0x13   // subtype 0x1 (MCOimg) << 4 | version 3
	mcoImageV4Subtype      = 0x14   // subtype 0x1 (MCOimg) << 4 | version 4
	mcoLegacyMaxVersion    = 2      // im: header carries the version in its top two bits
	mcoSenderLenMaxBytes   = 4      // LEB128 bytes; upstream rejects shift > 28
)

// mcoImageText converts a decrypted GRP_DATA blob into the sender name and
// the equivalent text message ("im3:…", "im4:…" or "im:…"). ok is false for
// any other data type, an unknown MCO subtype, or a malformed envelope.
func mcoImageText(dataType int, blob []byte) (sender, text string, ok bool) {
	if dataType != mcoImageAppDataType && dataType != mcoImageLegacyDataType {
		return "", "", false
	}
	nameLen, n, ok := readLEB128(blob, mcoSenderLenMaxBytes)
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
	case dataType == mcoImageLegacyDataType:
		if int(payload[0]>>6) > mcoLegacyMaxVersion {
			return "", "", false
		}
		text = "im:" + base91Encode(payload)
	case payload[0] == mcoImageV3Subtype:
		text = "im3:" + base91Encode(payload)
	case payload[0] == mcoImageV4Subtype && len(payload) > 1:
		text = "im4:" + base91Encode(payload[1:])
	default:
		return "", "", false // another MCO Advanced app subtype
	}
	return string(name), text, true
}

// setMcoImageText gives a decrypted GRP_DATA picture the same text and
// sender fields a GRP_TXT channel message has ("Sender: im3:…"). Other
// GRP_DATA payloads are left untouched.
func setMcoImageText(p *Payload, blob []byte) {
	if p.DataType == nil {
		return
	}
	sender, text, ok := mcoImageText(*p.DataType, blob)
	if !ok {
		return
	}
	p.Sender = sender
	if sender != "" {
		text = sender + ": " + text
	}
	p.Text = text
}

// isMcoImageData reports whether a decoded GRP_DATA payload carries a
// picture converted by setMcoImageText (and so belongs in its channel).
func isMcoImageData(p *Payload) bool {
	return p.Type == "GRP_DATA" && p.DecryptionStatus == "decrypted" && p.Channel != "" && p.Text != ""
}

const (
	mcoImageBackfillName  = "grp_data_mcoimg_text_v1"
	mcoImageBackfillBatch = 500
)

// backfillMcoImageText converts GRP_DATA pictures stored before mcoimg.go
// existed: same text/sender and channel_hash as a newly ingested one. Only
// decrypted GRP_DATA rows of the two MCOimg data types are read, in id-cursor
// batches; each batch's updates are one transaction under writerMu, as the
// content-hash migration does. Rows that are not pictures are left as they are.
func (s *Store) backfillMcoImageText(ctx context.Context) error {
	type update struct {
		id      int64
		decoded string
		channel string
	}
	var lastID int64
	converted := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, decoded_json FROM transmissions
			WHERE payload_type = ? AND channel_hash IS NULL AND id > ?
			  AND json_extract(decoded_json, '$.dataType') IN (?, ?)
			ORDER BY id LIMIT ?`,
			PayloadGRP_DATA, lastID, mcoImageAppDataType, mcoImageLegacyDataType, mcoImageBackfillBatch)
		if err != nil {
			return err
		}
		read := 0
		var updates []update
		for rows.Next() {
			var id int64
			var dj sql.NullString
			if err := rows.Scan(&id, &dj); err != nil {
				rows.Close()
				return err
			}
			read++
			lastID = id
			if p, ok := mcoImageFromDecodedJSON(dj.String); ok {
				updates = append(updates, update{id, PayloadJSON(&p), p.Channel})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(updates) > 0 {
			err := s.WriterTx("mcoimg_backfill", func(tx *sql.Tx) error {
				for _, u := range updates {
					if _, err := tx.Exec(
						`UPDATE transmissions SET decoded_json = ?, channel_hash = ? WHERE id = ? AND channel_hash IS NULL`,
						u.decoded, u.channel, u.id); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			converted += len(updates)
		}
		if read < mcoImageBackfillBatch {
			break
		}
	}
	log.Printf("[migration/async] %s: %d GRP_DATA pictures given channel text", mcoImageBackfillName, converted)
	return nil
}

// mcoImageFromDecodedJSON re-decodes a stored GRP_DATA payload: ok is true
// when it is a decrypted MCOimg picture, with p carrying its new text.
func mcoImageFromDecodedJSON(decodedJSON string) (p Payload, ok bool) {
	if json.Unmarshal([]byte(decodedJSON), &p) != nil {
		return p, false
	}
	blob, err := hex.DecodeString(p.DecryptedBlob)
	if err != nil {
		return p, false
	}
	p.Channel = normalizeChannelName(p.Channel)
	p.Text, p.Sender = "", ""
	setMcoImageText(&p, blob)
	return p, isMcoImageData(&p)
}

// readLEB128 reads an unsigned LEB128 value of at most maxBytes bytes and
// returns it with the number of bytes consumed.
func readLEB128(b []byte, maxBytes int) (value uint64, n int, ok bool) {
	for i := 0; i < len(b) && i < maxBytes; i++ {
		value |= uint64(b[i]&0x7f) << (7 * uint(i))
		if b[i]&0x80 == 0 {
			return value, i + 1, true
		}
	}
	return 0, 0, false
}

const base91Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789" +
	"!#$%&()*+,./:;<=>?@[]^_`{|}~\""

// base91Encode is basE91 with the MCOimg alphabet (same as both reference
// codecs): 13 bits per pair when the low 13 bits are > 88, else 14.
func base91Encode(data []byte) string {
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
