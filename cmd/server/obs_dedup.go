package main

// A named observer may both transmit and receive identical content on the
// same path. Missing directions retain their historic receive eligibility.
type obsDedupKey struct{ observerID, pathJSON string }

type observationIndex struct {
	received, transmitted map[obsDedupKey]*StoreObs
	observers             map[string]struct{}
}

// At promotion, reserve space only for the named reports actually present.
// Most indexed packets need one direction map. Anonymous IDs already have
// their own store-wide index.
func indexObservations(observations []*StoreObs, observerCount int) *observationIndex {
	idx := &observationIndex{observers: make(map[string]struct{}, observerCount)}
	if observerCount == 0 {
		return idx
	}
	var rx, tx int
	for _, obs := range observations {
		if obs.ObserverID == "" {
			continue
		}
		if obs.isOwnTransmission() {
			tx++
		} else {
			rx++
		}
	}
	if rx != 0 {
		idx.received = make(map[obsDedupKey]*StoreObs, 2*rx)
	}
	if tx != 0 {
		idx.transmitted = make(map[obsDedupKey]*StoreObs, 2*tx)
	}
	for _, obs := range observations {
		idx.add(obs)
	}
	return idx
}

func (idx *observationIndex) add(o *StoreObs) {
	if o.ObserverID == "" {
		return
	}
	reports := &idx.received
	if o.isOwnTransmission() {
		reports = &idx.transmitted
	}
	if *reports == nil {
		*reports = make(map[obsDedupKey]*StoreObs)
	}
	(*reports)[obsDedupKey{o.ObserverID, o.PathJSON}] = o
	idx.observers[o.ObserverID] = struct{}{}
}

// obsIndexThreshold is the observation count at which a transmission starts
// keeping maps for its duplicate and distinct-observer checks. Below it the
// checks scan tx.Observations, which compares string headers and costs
// nothing to keep; the maps cost a few hundred bytes per transmission, and
// most transmissions are heard a handful of times (a week of a busy regional
// network peaked at 40). A miss scans in about 150ns at 40 observations and
// 240ns at 63; past the threshold a map lookup is about 15ns. The maps' keys
// share the observations' strings, so building them allocates no key bytes.
const obsIndexThreshold = 64

func (tx *StoreTx) observation(observerID, pathJSON string, ownTransmission bool) *StoreObs {
	if idx := tx.obsIndex; idx != nil {
		reports := idx.received
		if ownTransmission {
			reports = idx.transmitted
		}
		return reports[obsDedupKey{observerID, pathJSON}]
	}
	for _, o := range tx.Observations {
		if o.ObserverID == observerID && o.PathJSON == pathJSON && o.isOwnTransmission() == ownTransmission {
			return o
		}
	}
	return nil
}

// mergeObservationEvidence preserves an eligible flood when observer/path
// dedup merges frames with different headers. The validated path fixes its
// width, so known evidence can only upgrade unknown/ineligible evidence.
// Caller owns tx privately during load or holds s.mu for writing.
func (tx *StoreTx) mergeObservationEvidence(byID map[int]*StoreObs, id int, observerID, pathJSON, direction string, n uint8) *StoreObs {
	var obs *StoreObs
	if observerID == "" {
		// Distinct anonymous rows can come from different observers, even
		// with the same path and direction. A poll retry has the same row ID.
		obs = byID[id]
	} else {
		obs = tx.observation(observerID, pathJSON, isObserverTX(direction))
	}
	if obs != nil && n != 0 {
		obs.relayHopHexLen = n
	}
	return obs
}

// hasObserver reports whether any observation on tx came from observerID.
func (tx *StoreTx) hasObserver(observerID string) bool {
	if tx.obsIndex != nil {
		_, ok := tx.obsIndex.observers[observerID]
		return ok
	}
	for _, o := range tx.Observations {
		if o.ObserverID == observerID {
			return true
		}
	}
	return false
}

// addObservation appends obs to tx and keeps UniqueObserverCount and
// ObservationCount in step. Callers check for duplicates first.
func (tx *StoreTx) addObservation(obs *StoreObs) {
	if obs.ObserverID != "" && !tx.hasObserver(obs.ObserverID) {
		tx.UniqueObserverCount++
	}
	tx.Observations = append(tx.Observations, obs)
	tx.ObservationCount++
	switch {
	case tx.obsIndex != nil:
		tx.obsIndex.add(obs)
	case len(tx.Observations) >= obsIndexThreshold:
		tx.obsIndex = indexObservations(tx.Observations, tx.UniqueObserverCount)
	}
}
