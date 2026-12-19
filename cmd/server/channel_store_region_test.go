package main

import "testing"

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
