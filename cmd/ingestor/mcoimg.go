package main

// MCOimg chat images sent as channel data (GRP_DATA) instead of text.
//
// The conversion itself (envelope, subtype/revision, Base91) lives in
// internal/channel/mcoimg, shared with the server, which applies it to rows
// it loads before the backfill below has reached them. Converting here means
// a binary picture is stored with the same text/sender a chat image has, so
// the channel API, the live feed and the frontend renderer
// (public/mco-image.js) need no second code path.

import (
	"context"
	"database/sql"
	"log"

	"github.com/meshcore-analyzer/channel/mcoimg"
)

const (
	mcoImageAppDataType    = mcoimg.AppDataType    // MCO Advanced app data: MCOimg v3 (0x13), v4 (0x14)
	mcoImageLegacyDataType = mcoimg.LegacyDataType // MCOimg v1/v2 developer route
	mcoImageV3Subtype      = 0x13                  // subtype 0x1 (MCOimg) << 4 | version 3
	mcoImageV4Subtype      = 0x14                  // subtype 0x1 (MCOimg) << 4 | version 4
)

// mcoImageText converts a decrypted GRP_DATA blob into the sender name and
// the equivalent text message (mcoimg.Text).
func mcoImageText(dataType int, blob []byte) (sender, text string, ok bool) {
	return mcoimg.Text(dataType, blob)
}

// base91Encode is the MCOimg Base91 (mcoimg.Base91Encode).
func base91Encode(data []byte) string { return mcoimg.Base91Encode(data) }

// setMcoImageText gives a decrypted GRP_DATA picture the same text and
// sender fields a GRP_TXT channel message has ("Sender: im3:…"). Other
// GRP_DATA payloads are left untouched.
func setMcoImageText(p *Payload, blob []byte) {
	if p.DataType == nil {
		return
	}
	sender, text, ok := mcoimg.Text(*p.DataType, blob)
	if !ok {
		return
	}
	p.Sender = sender
	p.Text = mcoimg.MessageText(sender, text)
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
			if updated, channel, ok := mcoImageFromDecodedJSON(dj.String); ok {
				updates = append(updates, update{id, updated, channel})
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
// when it is a decrypted MCOimg picture still without its text, with the
// updated decoded_json (every other stored field kept) and its channel.
func mcoImageFromDecodedJSON(decodedJSON string) (updated, channel string, ok bool) {
	return mcoimg.FromDecodedJSON(decodedJSON, normalizeChannelName)
}
