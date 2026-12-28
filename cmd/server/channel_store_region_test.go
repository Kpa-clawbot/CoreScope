package main

import (
	"maps"
	"testing"
)

func TestChannelStoreRegions(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	seedTestData(t, db)
	seedEncryptedChannelData(t, db)

	// Force both handlers to use the store, which still needs SQLite for observer lookups.
	srv := NewServer(nil, &Config{}, NewHub())
	srv.store = NewPacketStore(db, nil)
	if err := srv.store.Load(); err != nil {
		t.Fatal(err)
	}
	router := setupTestRouter(srv)
	check := func(region string, wantChannels, wantMessages int) {
		t.Helper()
		var list ChannelListResponse
		getJSON(t, router, "/api/channels?includeEncrypted=true&region="+region, &list)
		if list.Channels == nil || len(list.Channels) != wantChannels {
			t.Errorf("region %q: channels = %#v, want an array of length %d", region, list.Channels, wantChannels)
		} else if wantChannels == 2 && (list.Channels[0]["hash"] != "#test" || list.Channels[1]["encrypted"] != true) {
			t.Errorf("region %q: expected #test and an encrypted channel, got %v", region, list.Channels)
		}

		page := ChannelMessagesResponse{Total: -1}
		getJSON(t, router, "/api/channels/%23test/messages?region="+region, &page)
		if page.Messages == nil || len(page.Messages) != wantMessages || page.Total != wantMessages {
			t.Errorf("region %q: messages = %#v, total = %d, want an array of length and total %d", region, page.Messages, page.Total, wantMessages)
		}
	}

	check("", 2, 1)
	check("All", 2, 1)
	check("All,XXX,+sJc", 2, 1)
	check("All,XXX,sFo", 0, 0)
	check("XXX", 0, 0)

	// Move the only observer with channel traffic while each list is cached.
	check("SJC", 2, 1)
	mustExecDB(t, db, "UPDATE observers SET iata = 'NEW' WHERE iata = 'SJC'")
	srv.store.refreshRegionObs()
	check("SJC", 0, 0)
	check("NEW,SFO", 2, 1)
	mustExecDB(t, db, "UPDATE observers SET iata = 'SJC' WHERE iata = 'NEW'")
	srv.store.refreshRegionObs()
	check("NEW,SFO", 0, 0) // SFO still has an observer, but it heard neither channel.
	check("SJC", 2, 1)
}

func TestChannelStoreEncryptedAppendsAreRequestLocal(t *testing.T) {
	pkt := makeGrpTx(198, "general", "Join #mesh and #radio", "sender")
	store := newChannelTestStore([]*StoreTx{pkt})
	want := map[string]bool{"general": false, "#mesh": true, "#radio": true}

	// Mirror handleChannels appending an encrypted row to each response.
	response := func(region, hash string) channelRows {
		t.Helper()
		rows := store.GetChannels(region)
		discovered := make(map[string]bool)
		for _, row := range rows {
			if name, ok := row["name"].(string); ok {
				discovered[name] = row["discovered"] == true
			}
		}
		if len(rows) != len(want) || !maps.Equal(discovered, want) {
			t.Fatalf("region %q: expected general and two discovered channels, got %v", region, rows)
		}
		return append(rows, channelRows{{"hash": hash, "encrypted": true}}...)
	}

	first := response("", "first")
	second := response("All", "second")
	third := response("All", "third")
	if first[3]["hash"] != "first" || second[3]["hash"] != "second" || third[3]["hash"] != "third" {
		t.Fatalf("requests overwrote encrypted rows: %v, %v, %v", first[3], second[3], third[3])
	}
}

func TestChannelPreviewUsesOnlyLatestMessage(t *testing.T) {
	const older = `{"type":"CHAN","channel":"sample","text":"First: old","sender":"First"}`
	for _, tc := range []struct {
		name, latest    string
		message, sender any
	}{
		{"sender omitted", `{"type":"CHAN","channel":"sample","text":"new"}`, "new", nil},
		{"empty text", `{"type":"CHAN","channel":"sample","text":""}`, nil, nil},
		{"named sender", `{"type":"CHAN","channel":"sample","text":"Next: new","sender":"Next"}`, "new", "Next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := &StoreTx{FirstSeen: "2026-01-01T00:00:00Z", DecodedJSON: older}
			last := &StoreTx{FirstSeen: "2026-01-01T00:01:00Z", DecodedJSON: tc.latest}
			for _, rows := range [][]*StoreTx{{first, last}, {last, first}} {
				s := &PacketStore{byPayloadType: map[int][]*StoreTx{5: rows}}
				got := s.GetChannels("")
				if len(got) != 1 || got[0]["lastActivity"] != last.FirstSeen || got[0]["messageCount"] != 2 ||
					got[0]["lastMessage"] != tc.message || got[0]["lastSender"] != tc.sender {
					t.Errorf("preview must come from the latest message alone, got %v", got)
				}
			}
		})
	}
}
