package main

import "testing"

// A panic inside a request-scoped region that read-locks PacketStore.mu must
// still release the lock. net/http recovers a handler panic, so a lock held at
// that point stays held: the next ingest Lock() waits on it and every later
// RLock queues behind that writer. The nil observation stands in for any bug
// that panics while the lock is held.
func TestStoreLookupsReleaseLockOnPanic(t *testing.T) {
	s := newTestStore(t)
	s.byTxID = map[int]*StoreTx{1: {ID: 1, Hash: "abcd", Observations: []*StoreObs{nil}}}
	s.byHash = map[string]*StoreTx{"abcd": s.byTxID[1]}

	for name, call := range map[string]func(){
		"GetTransmissionByID":    func() { s.GetTransmissionByID(1) },
		"GetPacketByHash":        func() { s.GetPacketByHash("abcd") },
		"GetObservationsForHash": func() { s.GetObservationsForHash("abcd") },
	} {
		t.Run(name, func(t *testing.T) {
			panicked := func() (p bool) {
				defer func() { p = recover() != nil }()
				call()
				return false
			}()
			if !panicked {
				t.Fatal("expected the poisoned lookup to panic")
			}
			if !s.mu.TryLock() {
				t.Fatal("PacketStore.mu still held after the panic")
			}
			s.mu.Unlock()
		})
	}
}
