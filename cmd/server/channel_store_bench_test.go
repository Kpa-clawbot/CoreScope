package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// Store sizes for the channel benchmarks: the 30K-packet scale AGENTS.md
// names, plus channel data (GRP_DATA) of which only a few rows are pictures.
const (
	benchChannelTexts    = 30000
	benchChannelData     = 5000
	benchChannelPictures = 50
	benchChannels        = 20
)

// newChannelBenchStore holds benchChannelTexts GRP_TXT messages over
// benchChannels channels and benchChannelData GRP_DATA rows, the first
// benchChannelPictures of which are converted MCOimg pictures.
func newChannelBenchStore(tb testing.TB) *PacketStore {
	tb.Helper()
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	texts := make([]*StoreTx, 0, benchChannelTexts)
	for i := 0; i < benchChannelTexts; i++ {
		tx := makeGrpTx(i%benchChannels, fmt.Sprintf("#ch%d", i%benchChannels), fmt.Sprintf("message %d", i), "alice")
		tx.ID = i + 1
		tx.Hash = fmt.Sprintf("t%d", i)
		tx.FirstSeen = start.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		texts = append(texts, tx)
	}
	ps := newChannelTestStore(texts)
	pt := 6
	data := make([]*StoreTx, 0, benchChannelData)
	for i := 0; i < benchChannelData; i++ {
		decoded := map[string]interface{}{
			"type": "GRP_DATA", "channelHash": float64(i % benchChannels), "decryptionStatus": "decrypted",
			"dataType": float64(0x1234), "decryptedBlob": "00112233",
		}
		if i < benchChannelPictures {
			decoded["channel"] = fmt.Sprintf("#ch%d", i%benchChannels)
			decoded["dataType"] = float64(0x0120)
			decoded["text"] = "bob: im3:AAAA"
			decoded["sender"] = "bob"
		}
		b, err := json.Marshal(decoded)
		if err != nil {
			tb.Fatal(err)
		}
		data = append(data, &StoreTx{
			ID:          benchChannelTexts + i + 1,
			Hash:        fmt.Sprintf("d%d", i),
			DecodedJSON: string(b),
			FirstSeen:   start.Add(time.Duration(benchChannelTexts+i) * time.Second).Format(time.RFC3339),
			PayloadType: &pt,
		})
	}
	ps.byPayloadType[6] = data
	return ps
}

// BenchmarkGetChannelMessages reads one channel's latest page from a store of
// 30K GRP_TXT and 5K GRP_DATA transmissions.
func BenchmarkGetChannelMessages(b *testing.B) {
	ps := newChannelBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if msgs, _ := ps.GetChannelMessages("#ch3", 50, 0); len(msgs) == 0 {
			b.Fatal("no messages")
		}
	}
}

// BenchmarkGetChannels builds the channel list (cache cleared every time)
// from a store of 30K GRP_TXT and 5K GRP_DATA transmissions.
func BenchmarkGetChannels(b *testing.B) {
	ps := newChannelBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ps.channelsCacheMu.Lock()
		ps.channelsCacheRes = nil
		ps.channelsCacheMu.Unlock()
		if chans := ps.GetChannels(""); len(chans) != benchChannels {
			b.Fatalf("%d channels", len(chans))
		}
	}
}
