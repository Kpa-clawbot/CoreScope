package main

import (
	"fmt"
	"testing"
)

// Each transmission has two receptions. Half are GRP_TXT, 30% TXT_MSG,
// and the rest ADVERT or ANON_REQ. Use 2-byte paths with unique relays.
func neighborGraphBenchStore(warm bool) *PacketStore {
	const ts = "2026-01-01T12:00:00Z"
	nodes := make([]nodeInfo, 2048)
	for i := range nodes {
		nodes[i] = nodeInfo{Role: "repeater", PublicKey: fmt.Sprintf("%04x%060x", i, i)}
	}
	snr := -4.0
	txs := make([]*StoreTx, 30_000)
	for i := range txs {
		origin := nodes[i%len(nodes)].PublicKey
		first := nodes[(i+7)%len(nodes)].PublicKey[:4]
		last := nodes[(i+11)%len(nodes)].PublicKey[:4]
		path := fmt.Sprintf(`["%s","%s"]`, first, last)
		observations := []*StoreObs{
			ngMakeObs(nodes[i%32].PublicKey, path, ts, &snr),
			ngMakeObs(nodes[(i+1)%32].PublicKey, path, ts, &snr),
		}
		if i%13 == 0 {
			observations[0].PathJSON = `[]`
		}
		pt, decoded := PayloadGRP_TXT, `{"type":"CHAN","channel":"fixture","text":"synthetic message","timestamp":42}`
		switch i % 10 {
		case 0:
			pt, decoded = PayloadADVERT, `{"pubKey":"`+origin+`"}`
		case 1:
			pt, decoded = PayloadANON_REQ, ngEphemeralPubKeyJSON(origin)
		case 2, 3, 4:
			pt, decoded = PayloadTXT_MSG, `{"type":"TXT","srcHash":"ab","destHash":"cd","encryptedData":"aabb"}`
		}
		tx := ngMakeTx(i+1, pt, decoded, observations)
		if i%19 == 0 {
			tx.RouteType = ngIntPtr(RouteDirect)
		}
		// Ingest's pubkey index already parses adverts and anonymous requests.
		if warm || pt == PayloadADVERT || pt == PayloadANON_REQ {
			tx.ParsedDecoded()
		}
		txs[i] = tx
	}
	return ngTestStore(nodes, txs)
}

func BenchmarkBuildNeighborGraphMixed30K(b *testing.B) {
	for _, name := range []string{"cold", "warm"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				store := neighborGraphBenchStore(name == "warm")
				b.StartTimer()
				if len(BuildFromStore(store).edges) == 0 {
					b.Fatal("empty graph")
				}
			}
		})
	}
}
