package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
)

// The UI hides time windows longer than the packets the server keeps, so it
// has to know how long that is. 0 (keep everything) is left out.
func TestClientConfigPacketRetention(t *testing.T) {
	for _, tc := range []struct {
		store *PacketStoreConfig
		want  any
	}{
		{nil, nil},
		{&PacketStoreConfig{}, nil},
		{&PacketStoreConfig{RetentionHours: 336}, 336.0},
	} {
		db := setupTestDB(t)
		srv := NewServer(db, &Config{PacketStore: tc.store}, NewHub())
		router := mux.NewRouter()
		srv.RegisterRoutes(router)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, httptest.NewRequest("GET", "/api/config/client", nil))
		var got map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["packetRetentionHours"] != tc.want {
			t.Errorf("store %+v: packetRetentionHours = %v, want %v", tc.store, got["packetRetentionHours"], tc.want)
		}
	}
}
