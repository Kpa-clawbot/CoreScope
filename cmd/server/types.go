package main

// Types generated from proto/ definitions for compile-time type safety.
// Every API response is a typed struct — no map[string]interface{}.

// ─── Common ────────────────────────────────────────────────────────────────────

type PaginationInfo struct {
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type ErrorResp struct {
	Error string `json:"error"`
}

type OkResp struct {
	Ok bool `json:"ok"`
}

type RoleCounts struct {
	Repeaters  int `json:"repeaters"`
	Rooms      int `json:"rooms"`
	Companions int `json:"companions"`
	Sensors    int `json:"sensors"`
}

type HistogramBin struct {
	X     float64 `json:"x"`
	W     float64 `json:"w"`
	Count int     `json:"count"`
}

type Histogram struct {
	Bins []HistogramBin `json:"bins"`
	Min  float64        `json:"min"`
	Max  float64        `json:"max"`
}

type SignalStats struct {
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Avg    float64 `json:"avg"`
	Median float64 `json:"median"`
	Stddev float64 `json:"stddev"`
}

type TimeBucket struct {
	Label  *string `json:"label,omitempty"`
	Count  int     `json:"count"`
	Bucket *string `json:"bucket,omitempty"`
	// Certain is the part of Count that can only be the node (#2260), on
	// the node analytics timeline; absent elsewhere.
	Certain *int `json:"certain,omitempty"`
}

// ─── Stats ─────────────────────────────────────────────────────────────────────

type StatsResponse struct {
	TotalPackets          int        `json:"totalPackets"`
	TotalTransmissions    *int       `json:"totalTransmissions"`
	TotalObservations     int        `json:"totalObservations"`
	TotalNodes            int        `json:"totalNodes"`
	TotalNodesAllTime     int        `json:"totalNodesAllTime"`
	TotalObservers        int        `json:"totalObservers"`
	PacketsLastHour       int        `json:"packetsLastHour"`
	PacketsLast24h        int        `json:"packetsLast24h"`
	Engine                string     `json:"engine"`
	Version               string     `json:"version"`
	Commit                string     `json:"commit"`
	BuildTime             string     `json:"buildTime"`
	Counts                RoleCounts `json:"counts"`
	SignatureDrops        int64      `json:"signatureDrops,omitempty"`
	HashMigrationComplete bool       `json:"hashMigrationComplete"`

	// Memory accounting (issue #832). All values in MB.
	//
	// StoreDataMB ("trackedMB" historically) is the in-store packet byte
	// estimate — useful packet bytes only. Subset of HeapInuse. Used as
	// the eviction watermark input. NOT a proxy for RSS; ops dashboards
	// should prefer ProcessRSSMB for capacity decisions.
	//
	// Old field name TrackedMB is retained for backward compatibility
	// with pre-v3.6 consumers; it carries the same value as StoreDataMB
	// and is deprecated.
	TrackedMB     float64 `json:"trackedMB"`     // deprecated alias for storeDataMB
	StoreDataMB   float64 `json:"storeDataMB"`   // in-store packet bytes (subset of heap)
	ProcessRSSMB  float64 `json:"processRSSMB"`  // process RSS from /proc (Linux) or runtime.Sys fallback
	GoHeapInuseMB float64 `json:"goHeapInuseMB"` // runtime.MemStats.HeapInuse
	GoSysMB       float64 `json:"goSysMB"`       // runtime.MemStats.Sys (total Go-managed)

	// NeighborGraphCacheRebuildFailures counts panic/marshal failures in the
	// background neighbor-graph cache recomputer. Non-zero = stale snapshot
	// being served indefinitely. Surfaced for operator visibility. #1483 follow-up.
	NeighborGraphCacheRebuildFailures uint64 `json:"neighborGraphCacheRebuildFailures"`
}

// ─── Scope Stats ───────────────────────────────────────────────────────────────

// ScopeStatsSummary invariants (#2364):
//
//	transportTotal = scoped + unscopedTransport           (routes 0, 3)
//	unscoped       = unscopedTransport + unscopedFlood + unscopedDirect
//	total          = scoped + unscoped                    (routes 0-3)
//
// Unscoped has folded in the non-transport routes since #1838, so it is
// compared against Total, not TransportTotal. The three Unscoped* fields
// split it by route so a client can, for example, look at unscoped floods
// only (DIRECT traffic is not subject to flood-region filtering).
type ScopeStatsSummary struct {
	Total             int `json:"total"`
	TransportTotal    int `json:"transportTotal"`
	Scoped            int `json:"scoped"`
	Unscoped          int `json:"unscoped"`
	UnscopedTransport int `json:"unscopedTransport"`
	UnscopedFlood     int `json:"unscopedFlood"`
	UnscopedDirect    int `json:"unscopedDirect"`
	UnknownScope      int `json:"unknownScope"`
	// FloodTotal counts the flood routes (TRANSPORT_FLOOD 0, FLOOD 1), the
	// traffic flood-region filtering applies to; ScopedFlood is the part of
	// it with a scope. DIRECT (2) carries no transport code; TRANSPORT_DIRECT
	// (3) can be scoped but is not flooded, so it is in neither field.
	FloodTotal  int `json:"floodTotal"`
	ScopedFlood int `json:"scopedFlood"`
}

type ScopeRegionCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type ScopeTimePoint struct {
	T        string `json:"t"`
	Scoped   int    `json:"scoped"`
	Unscoped int    `json:"unscoped"`
}

// ScopeAdvertRoleCount is one row of the adverts-by-role breakdown (#1979):
// flood adverts sent by nodes of one role, split by the three scope_name
// states. Role is the sender's nodes.role, or "unknown" when the advert has
// no from_pubkey (legacy row not yet reached by the #1143 backfill), when the
// sender has no nodes row (also after MoveStaleNodes moved it to
// inactive_nodes, possible inside the 7d window only with
// retention.nodeDays < 7), or when its role is empty.
type ScopeAdvertRoleCount struct {
	Role         string `json:"role"`
	Unscoped     int    `json:"unscoped"`
	UnknownScope int    `json:"unknownScope"`
	Named        int    `json:"named"`
}

type ScopeStatsResponse struct {
	Window        string                 `json:"window"`
	Summary       ScopeStatsSummary      `json:"summary"`
	ByRegion      []ScopeRegionCount     `json:"byRegion"`
	TimeSeries    []ScopeTimePoint       `json:"timeSeries"`
	AdvertsByRole []ScopeAdvertRoleCount `json:"advertsByRole"`
}

// ─── Health ────────────────────────────────────────────────────────────────────

type MemoryStats struct {
	RSS       int `json:"rss"`
	HeapUsed  int `json:"heapUsed"`
	HeapTotal int `json:"heapTotal"`
	External  int `json:"external"`
}

type EventLoopStats struct {
	CurrentLagMs float64 `json:"currentLagMs"`
	MaxLagMs     float64 `json:"maxLagMs"`
	P50Ms        float64 `json:"p50Ms"`
	P95Ms        float64 `json:"p95Ms"`
	P99Ms        float64 `json:"p99Ms"`
}

type CacheStats struct {
	Entries    int     `json:"entries"`
	Hits       int64   `json:"hits"`
	Misses     int64   `json:"misses"`
	StaleHits  int     `json:"staleHits"`
	Recomputes int64   `json:"recomputes"`
	HitRate    float64 `json:"hitRate"`
}

// PerfCacheStats uses "size" key instead of "entries" (matching Node.js /api/perf shape).
type PerfCacheStats struct {
	Size       int     `json:"size"`
	Hits       int64   `json:"hits"`
	Misses     int64   `json:"misses"`
	StaleHits  int     `json:"staleHits"`
	Recomputes int64   `json:"recomputes"`
	HitRate    float64 `json:"hitRate"`
}

type WebSocketStatsResp struct {
	Clients int `json:"clients"`
	// #1794: upgrade rejections since boot, split by cause so an operator can
	// tell a deny-list hit from a client that is merely reconnecting too fast.
	// omitempty: an install with no limits configured sends none of these
	// rather than three permanent zeroes.
	RejectedDeny    int64 `json:"rejectedDeny,omitempty"`
	RejectedRate    int64 `json:"rejectedRate,omitempty"`
	RejectedConnCap int64 `json:"rejectedConnCap,omitempty"`
}

type HealthPacketStoreStats struct {
	Packets     int     `json:"packets"`
	EstimatedMB float64 `json:"estimatedMB"`
	TrackedMB   float64 `json:"trackedMB"`
}

type SlowQuery struct {
	Path   string  `json:"path"`
	Ms     float64 `json:"ms"`
	Time   string  `json:"time"`
	Status int     `json:"status"`
}

type HealthPerfStats struct {
	TotalRequests int         `json:"totalRequests"`
	AvgMs         float64     `json:"avgMs"`
	SlowQueries   int         `json:"slowQueries"`
	RecentSlow    []SlowQuery `json:"recentSlow"`
}

type HealthResponse struct {
	Status      string                 `json:"status"`
	Engine      string                 `json:"engine"`
	Version     string                 `json:"version"`
	Commit      string                 `json:"commit"`
	BuildTime   string                 `json:"buildTime"`
	Uptime      int                    `json:"uptime"`
	UptimeHuman string                 `json:"uptimeHuman"`
	Memory      MemoryStats            `json:"memory"`
	EventLoop   EventLoopStats         `json:"eventLoop"`
	Cache       CacheStats             `json:"cache"`
	WebSocket   WebSocketStatsResp     `json:"websocket"`
	PacketStore HealthPacketStoreStats `json:"packetStore"`
	Perf        HealthPerfStats        `json:"perf"`
}

// ─── Perf ──────────────────────────────────────────────────────────────────────

type EndpointStatsResp struct {
	Count int     `json:"count"`
	AvgMs float64 `json:"avgMs"`
	P50Ms float64 `json:"p50Ms"`
	P95Ms float64 `json:"p95Ms"`
	MaxMs float64 `json:"maxMs"`
}

type PacketStoreIndexes struct {
	ByHash           int `json:"byHash"`
	ByObserver       int `json:"byObserver"`
	ByNode           int `json:"byNode"`
	AdvertByObserver int `json:"advertByObserver"`
}

type PerfPacketStoreStats struct {
	TotalLoaded            int                `json:"totalLoaded"`
	TotalObservations      int                `json:"totalObservations"`
	Evicted                int                `json:"evicted"`
	Inserts                int64              `json:"inserts"`
	Queries                int64              `json:"queries"`
	InMemory               int                `json:"inMemory"`
	SqliteOnly             bool               `json:"sqliteOnly"`
	MaxPackets             int                `json:"maxPackets"`
	EstimatedMB            float64            `json:"estimatedMB"`
	TrackedMB              float64            `json:"trackedMB"`
	AvgBytesPerPacket      int64              `json:"avgBytesPerPacket"`
	MaxMB                  int                `json:"maxMB"`
	Indexes                PacketStoreIndexes `json:"indexes"`
	HotStartupHours        float64            `json:"hotStartupHours"`
	BackgroundLoadComplete bool               `json:"backgroundLoadComplete"`
	BackgroundLoadFailed   bool               `json:"backgroundLoadFailed"`
	BackgroundLoadProgress int64              `json:"backgroundLoadProgress"`
	BackgroundLoadError    string             `json:"backgroundLoadError,omitempty"`
	// #1690: surface retention + coverage so operators can see how much
	// of the on-disk DB the in-memory store currently reflects.
	RetentionHours    float64 `json:"retentionHours"`
	OldestLoaded      string  `json:"oldestLoaded"`
	LoadCoverageRatio float64 `json:"loadCoverageRatio"`
}

type SqliteRowCounts struct {
	Transmissions int `json:"transmissions"`
	Observations  int `json:"observations"`
	Nodes         int `json:"nodes"`
	Observers     int `json:"observers"`
}

// SqliteStats is the /api/perf database block. Engine names the backend
// ("sqlite" or "postgres"); on Postgres the SQLite-only WAL and freelist
// figures are zero and Rows are pg_stat_user_tables estimates.
type SqliteStats struct {
	Engine     string           `json:"engine"`
	DbSizeMB   float64          `json:"dbSizeMB"`
	WalSizeMB  float64          `json:"walSizeMB"`
	FreelistMB float64          `json:"freelistMB"`
	Rows       *SqliteRowCounts `json:"rows"`
	// Stale is set (Postgres only) when the figures are the last good ones
	// because a refresh is running or recently failed.
	Stale bool `json:"stale,omitempty"`
}

type PerfResponse struct {
	Uptime        int                           `json:"uptime"`
	TotalRequests int64                         `json:"totalRequests"`
	AvgMs         float64                       `json:"avgMs"`
	Endpoints     map[string]*EndpointStatsResp `json:"endpoints"`
	// SlowQueries is the newest 20 requests over 100ms; SlowQueriesTotal
	// counts all of them since the last reset.
	SlowQueries      []SlowQuery           `json:"slowQueries"`
	SlowQueriesTotal int64                 `json:"slowQueriesTotal"`
	Cache            PerfCacheStats        `json:"cache"`
	PacketStore      *PerfPacketStoreStats `json:"packetStore"`
	Sqlite           *SqliteStats          `json:"sqlite"`
	GoRuntime        *GoRuntimeStats       `json:"goRuntime,omitempty"`
	// MemoryBreakdown is populated only for /api/perf?mem=1 (an O(tx+obs)
	// walk, opt-in so the normal hot endpoint stays cheap). It sizes the
	// flood-forward multiplication (store memory diagnostics) and where the
	// store's string bytes go.
	MemoryBreakdown *StoreMemoryBreakdown `json:"memoryBreakdown,omitempty"`
	// MemoryBreakdownNote documents the accounting scope of MemoryBreakdown.
	// It lives here (one occurrence) rather than repeating in every breakdown.
	MemoryBreakdownNote string `json:"memoryBreakdownNote,omitempty"`
}

// StoreMemoryBreakdown is the opt-in /api/perf?mem=1 diagnostic: the
// flood-forward (route_type 0/1) share of stored transmissions and a
// per-component breakdown of the string bytes held in the packet store.
type StoreMemoryBreakdown struct {
	TotalTx            int     `json:"totalTx"`
	FloodTx            int     `json:"floodTx"`         // route_type 0 or 1
	FloodTxSharePct    float64 `json:"floodTxSharePct"` // flood share of stored tx
	Observations       int     `json:"observations"`
	ObsPerTx           float64 `json:"obsPerTx"`
	TxRawHexMB         float64 `json:"txRawHexMB"`
	TxDecodedJsonMB    float64 `json:"txDecodedJsonMB"`
	TxPathJsonMB       float64 `json:"txPathJsonMB"`
	ObsPathJsonMB      float64 `json:"obsPathJsonMB"`
	ObsStringsMB       float64 `json:"obsStringsMB"` // observerID/name/iata/direction/timestamp
	FloodTxEstimatedMB float64 `json:"floodTxEstimatedMB"`
	TotalTxEstimatedMB float64 `json:"totalTxEstimatedMB"`
}

// GoRuntimeStats holds Go runtime metrics for the perf endpoint.
type GoRuntimeStats struct {
	Goroutines   int     `json:"goroutines"`
	NumGC        uint32  `json:"numGC"`
	PauseTotalMs float64 `json:"pauseTotalMs"`
	LastPauseMs  float64 `json:"lastPauseMs"`
	HeapAllocMB  float64 `json:"heapAllocMB"`
	HeapSysMB    float64 `json:"heapSysMB"`
	HeapInuseMB  float64 `json:"heapInuseMB"`
	HeapIdleMB   float64 `json:"heapIdleMB"`
	NumCPU       int     `json:"numCPU"`
}

// ─── Packets ───────────────────────────────────────────────────────────────────

type TransmissionResp struct {
	ID               int               `json:"id"`
	RawHex           interface{}       `json:"raw_hex"`
	Hash             string            `json:"hash"`
	FirstSeen        string            `json:"first_seen"`
	Timestamp        string            `json:"timestamp"`
	RouteType        interface{}       `json:"route_type"`
	PayloadType      interface{}       `json:"payload_type"`
	PayloadVersion   interface{}       `json:"payload_version,omitempty"`
	DecodedJSON      interface{}       `json:"decoded_json"`
	ObservationCount int               `json:"observation_count"`
	ObserverID       interface{}       `json:"observer_id"`
	ObserverName     interface{}       `json:"observer_name"`
	ObserverIATA     interface{}       `json:"observer_iata"`
	SNR              interface{}       `json:"snr"`
	RSSI             interface{}       `json:"rssi"`
	PathJSON         interface{}       `json:"path_json"`
	Direction        interface{}       `json:"direction"`
	Score            interface{}       `json:"score,omitempty"`
	Observations     []ObservationResp `json:"observations,omitempty"`
	LocationHidden   bool              `json:"location_hidden,omitempty"` // located advert, served redacted
	FrameBytes       int               `json:"frame_bytes,omitempty"`     // hidden packet: frame length
	FrameHead        string            `json:"frame_head,omitempty"`      // hidden packet: header and path bytes, hex
}

type ObservationResp struct {
	ID             int         `json:"id"`
	TransmissionID interface{} `json:"transmission_id,omitempty"`
	Hash           interface{} `json:"hash,omitempty"`
	ObserverID     interface{} `json:"observer_id"`
	ObserverName   interface{} `json:"observer_name"`
	ObserverIATA   interface{} `json:"observer_iata"`
	Radio          *string     `json:"radio"`
	SNR            interface{} `json:"snr"`
	RSSI           interface{} `json:"rssi"`
	PathJSON       interface{} `json:"path_json"`
	ResolvedPath   interface{} `json:"resolved_path,omitempty"`
	Direction      interface{} `json:"direction,omitempty"`
	RawHex         interface{} `json:"raw_hex,omitempty"`
	Timestamp      interface{} `json:"timestamp"`
	LocationHidden bool        `json:"location_hidden,omitempty"` // located advert, served redacted
	FrameBytes     int         `json:"frame_bytes,omitempty"`     // hidden packet: frame length
	FrameHead      string      `json:"frame_head,omitempty"`      // hidden packet: header and path bytes, hex
}

type GroupedPacketResp struct {
	Hash             string      `json:"hash"`
	FirstSeen        string      `json:"first_seen"`
	Count            int         `json:"count"`
	ObserverCount    int         `json:"observer_count"`
	Latest           string      `json:"latest"`
	ObserverID       interface{} `json:"observer_id"`
	ObserverName     interface{} `json:"observer_name"`
	ObserverIATA     interface{} `json:"observer_iata"`
	PathJSON         interface{} `json:"path_json"`
	PayloadType      int         `json:"payload_type"`
	RouteType        int         `json:"route_type"`
	RawHex           string      `json:"raw_hex"`
	DecodedJSON      interface{} `json:"decoded_json"`
	ObservationCount int         `json:"observation_count"`
	SNR              interface{} `json:"snr"`
	RSSI             interface{} `json:"rssi"`
}

type PacketListResponse struct {
	Packets []TransmissionResp `json:"packets"`
	Total   int                `json:"total"`
	Limit   int                `json:"limit,omitempty"`
	Offset  int                `json:"offset,omitempty"`
}

type PacketTimestampsResponse struct {
	Timestamps []string `json:"timestamps"`
}

type PacketDetailResponse struct {
	Packet           interface{}       `json:"packet"`
	Path             []interface{}     `json:"path"`
	ObservationCount int               `json:"observation_count"`
	Observations     []ObservationResp `json:"observations,omitempty"`
}

type DecodeResponse struct {
	Decoded interface{} `json:"decoded"`
}

// ─── Nodes ─────────────────────────────────────────────────────────────────────

type NodeResp struct {
	PublicKey            string      `json:"public_key"`
	Name                 interface{} `json:"name"`
	Role                 interface{} `json:"role"`
	Lat                  interface{} `json:"lat"`
	Lon                  interface{} `json:"lon"`
	LastSeen             interface{} `json:"last_seen"`
	FirstSeen            interface{} `json:"first_seen"`
	AdvertCount          int         `json:"advert_count"`
	HashSize             interface{} `json:"hash_size,omitempty"`
	HashSizeInconsistent bool        `json:"hash_size_inconsistent,omitempty"`
	HashSizesSeen        []int       `json:"hash_sizes_seen,omitempty"`
	LastHeard            interface{} `json:"last_heard,omitempty"`
}

type NodeListResponse struct {
	Nodes  []map[string]interface{} `json:"nodes"`
	Total  int                      `json:"total"`
	Counts map[string]int           `json:"counts"`
	// HasMore reports whether rows exist past this page. Computed from the raw
	// SQL page before the post-LIMIT filters in handleNodes, which shorten the
	// page and rewrite Total — so it is the only field a paginating client can
	// trust to decide whether to ask for another page. Always emitted (no
	// omitempty): a client must be able to tell "false" from "old server".
	HasMore bool `json:"has_more"`
}

type NodeSearchResponse struct {
	Nodes []map[string]interface{} `json:"nodes"`
}

type NodeDetailResponse struct {
	Node          map[string]interface{}   `json:"node"`
	RecentAdverts []map[string]interface{} `json:"recentAdverts"`
}

type NodeStatsResp struct {
	TotalTransmissions int         `json:"totalTransmissions"`
	TotalObservations  int         `json:"totalObservations"`
	TotalPackets       int         `json:"totalPackets"`
	PacketsToday       int         `json:"packetsToday"`
	AvgSnr             interface{} `json:"avgSnr"`
	LastHeard          interface{} `json:"lastHeard"`
	AvgHops            interface{} `json:"avgHops,omitempty"`
}

type NodeObserverStatsResp struct {
	ObserverID   interface{} `json:"observer_id"`
	ObserverName interface{} `json:"observer_name"`
	PacketCount  int         `json:"packetCount"`
	AvgSnr       interface{} `json:"avgSnr"`
	AvgRssi      interface{} `json:"avgRssi"`
	IATA         interface{} `json:"iata,omitempty"`
	FirstSeen    interface{} `json:"firstSeen,omitempty"`
	LastSeen     interface{} `json:"lastSeen,omitempty"`
}

type BulkHealthEntry struct {
	PublicKey string                  `json:"public_key"`
	Name      interface{}             `json:"name"`
	Role      interface{}             `json:"role"`
	Lat       interface{}             `json:"lat"`
	Lon       interface{}             `json:"lon"`
	Stats     NodeStatsResp           `json:"stats"`
	Observers []NodeObserverStatsResp `json:"observers"`
}

type NetworkStatusResponse struct {
	Total      int            `json:"total"`
	Active     int            `json:"active"`
	Degraded   int            `json:"degraded"`
	Silent     int            `json:"silent"`
	RoleCounts map[string]int `json:"roleCounts"`
}

// ─── Paths ─────────────────────────────────────────────────────────────────────

type PathHopResp struct {
	Prefix string      `json:"prefix"`
	Name   string      `json:"name"`
	Pubkey interface{} `json:"pubkey"`
	Lat    interface{} `json:"lat"`
	Lon    interface{} `json:"lon"`
}

type PathEntryResp struct {
	Hops       []PathHopResp `json:"hops"`
	Count      int           `json:"count"`
	LastSeen   interface{}   `json:"lastSeen"`
	SampleHash string        `json:"sampleHash"`
}

type NodePathsResponse struct {
	Node               map[string]interface{} `json:"node"`
	Paths              []PathEntryResp        `json:"paths"`
	TotalPaths         int                    `json:"totalPaths"`
	TotalTransmissions int                    `json:"totalTransmissions"`
}

// ─── Node Analytics ────────────────────────────────────────────────────────────

type TimeRangeResp struct {
	From string `json:"from"`
	To   string `json:"to"`
	Days int    `json:"days"`
	// Partial is set when the in-memory store does not reach back to From
	// (#748): DataFrom is then where its complete data starts, and the
	// rates in the response cover DataFrom..To instead of the requested
	// range. DataFromReason says why: "database" (no older packets),
	// "loading" (background load not there yet) or "memory" (retention,
	// eviction or the memory cap).
	DataFrom       string `json:"dataFrom,omitempty"`
	DataFromReason string `json:"dataFromReason,omitempty"`
	Partial        bool   `json:"partial,omitempty"`
}

type SnrTrendEntry struct {
	Timestamp    string      `json:"timestamp"`
	SNR          interface{} `json:"snr"`
	RSSI         interface{} `json:"rssi"`
	ObserverID   interface{} `json:"observer_id"`
	ObserverName interface{} `json:"observer_name"`
}

// HeardByObserver is one fixed observer that heard the node directly in the
// analytics window. SNR fields are nil when no reception carried an SNR;
// the two change medians are nil unless the change column applies.
type HeardByObserver struct {
	ObserverID       string   `json:"observer_id"`
	ObserverName     string   `json:"observer_name"`
	Count            int      `json:"count"`
	MedianSNR        *float64 `json:"medianSnr"`
	P10SNR           *float64 `json:"p10Snr"`
	P90SNR           *float64 `json:"p90Snr"`
	RecentMedianSNR  *float64 `json:"recentMedianSnr"`
	EarlierMedianSNR *float64 `json:"earlierMedianSnr"`
}

type PayloadTypeCount struct {
	PayloadType int `json:"payload_type"`
	Count       int `json:"count"`
}

type HopDistEntry struct {
	Hops  string `json:"hops"`
	Count int    `json:"count"`
}

type PeerInteraction struct {
	PeerKey      string `json:"peer_key"`
	PeerName     string `json:"peer_name"`
	MessageCount int    `json:"messageCount"`
	LastContact  string `json:"lastContact"`
}

type HeatmapCell struct {
	DayOfWeek int `json:"dayOfWeek"`
	Hour      int `json:"hour"`
	Count     int `json:"count"`
}

type ComputedNodeStats struct {
	// AvailabilityPct and AvgPacketsPerDay are null when the covered
	// window is shorter than minCoveredHours (#748).
	AvailabilityPct     *float64    `json:"availabilityPct"`
	LongestSilenceMs    int         `json:"longestSilenceMs"`
	LongestSilenceStart interface{} `json:"longestSilenceStart"`
	SignalGrade         string      `json:"signalGrade"`
	SnrMean             float64     `json:"snrMean"`
	SnrStdDev           float64     `json:"snrStdDev"`
	RelayPct            float64     `json:"relayPct"`
	// ForwardedCertain counts the packets an observer saw this node relay
	// (its hop prefix in an observed path is unique, at the pathTrust size or
	// more), a lower bound; ForwardedPerDay is null under minCoveredHours.
	ForwardedCertain int      `json:"forwardedCertain"`
	ForwardedPerDay  *float64 `json:"forwardedPerDay"`
	TotalPackets     int      `json:"totalPackets"`
	UniqueObservers  int      `json:"uniqueObservers"`
	UniquePeers      int      `json:"uniquePeers"`
	AvgPacketsPerDay *float64 `json:"avgPacketsPerDay"`
}

type NodeAnalyticsResponse struct {
	Node                map[string]interface{}  `json:"node"`
	TimeRange           TimeRangeResp           `json:"timeRange"`
	ActivityTimeline    []TimeBucket            `json:"activityTimeline"`
	SnrTrend            []SnrTrendEntry         `json:"snrTrend"`
	HeardBy             []HeardByObserver       `json:"heardBy"`
	PacketTypeBreakdown []PayloadTypeCount      `json:"packetTypeBreakdown"`
	ObserverCoverage    []NodeObserverStatsResp `json:"observerCoverage"`
	HopDistribution     []HopDistEntry          `json:"hopDistribution"`
	PeerInteractions    []PeerInteraction       `json:"peerInteractions"`
	UptimeHeatmap       []HeatmapCell           `json:"uptimeHeatmap"`
	ComputedStats       ComputedNodeStats       `json:"computedStats"`
	ClockSkew           *NodeClockSkew          `json:"clockSkew,omitempty"`
	// MobileReceptions is set only when clientRxCoverage is enabled.
	MobileReceptions *MobileReceptionsSummary `json:"mobileReceptions,omitempty"`
}

// NodeHopPacket is one flood packet this node forwarded, with the hop count
// the node's flood.max check saw for it (issue #1812).
type NodeHopPacket struct {
	Hash      string   `json:"hash"`
	Timestamp string   `json:"timestamp"`
	Hops      int      `json:"hops"`
	Tags      []string `json:"tags"`
}

type NodeHopAnalyticsResponse struct {
	TimeRange TimeRangeResp   `json:"timeRange"`
	Packets   []NodeHopPacket `json:"packets"`
	Ambiguous int             `json:"ambiguous"`
}

// ─── Analytics — RF ────────────────────────────────────────────────────────────

type PayloadTypeSignal struct {
	Name  string  `json:"name"`
	Count int     `json:"count"`
	Avg   float64 `json:"avg"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
}

type SignalOverTimeEntry struct {
	Hour   string  `json:"hour"`
	Count  int     `json:"count"`
	AvgSnr float64 `json:"avgSnr"`
}

type ScatterPoint struct {
	SNR  float64 `json:"snr"`
	RSSI float64 `json:"rssi"`
}

type PayloadTypeEntry struct {
	Type  interface{} `json:"type"`
	Name  string      `json:"name"`
	Count int         `json:"count"`
}

type HourlyCount struct {
	Hour  string `json:"hour"`
	Count int    `json:"count"`
}

type RFAnalyticsResponse struct {
	TotalPackets       int                   `json:"totalPackets"`
	TotalAllPackets    int                   `json:"totalAllPackets"`
	TotalTransmissions int                   `json:"totalTransmissions"`
	SNR                SignalStats           `json:"snr"`
	RSSI               SignalStats           `json:"rssi"`
	SnrValues          Histogram             `json:"snrValues"`
	RssiValues         Histogram             `json:"rssiValues"`
	PacketSizes        Histogram             `json:"packetSizes"`
	MinPacketSize      int                   `json:"minPacketSize"`
	MaxPacketSize      int                   `json:"maxPacketSize"`
	AvgPacketSize      float64               `json:"avgPacketSize"`
	PacketsPerHour     []HourlyCount         `json:"packetsPerHour"`
	PayloadTypes       []PayloadTypeEntry    `json:"payloadTypes"`
	SnrByType          []PayloadTypeSignal   `json:"snrByType"`
	SignalOverTime     []SignalOverTimeEntry `json:"signalOverTime"`
	ScatterData        []ScatterPoint        `json:"scatterData"`
	TimeSpanHours      float64               `json:"timeSpanHours"`
}

// ─── Analytics — Topology ──────────────────────────────────────────────────────

type TopologyHopDist struct {
	Hops  int `json:"hops"`
	Count int `json:"count"`
}

type TopRepeater struct {
	Hop    string      `json:"hop"`
	Count  int         `json:"count"`
	Name   interface{} `json:"name"`
	Pubkey interface{} `json:"pubkey"`
}

type TopPair struct {
	HopA    string      `json:"hopA"`
	HopB    string      `json:"hopB"`
	Count   int         `json:"count"`
	NameA   interface{} `json:"nameA"`
	NameB   interface{} `json:"nameB"`
	PubkeyA interface{} `json:"pubkeyA"`
	PubkeyB interface{} `json:"pubkeyB"`
}

type ObserverRef struct {
	ID   string      `json:"id"`
	Name interface{} `json:"name"`
}

type ReachNode struct {
	Hop       string      `json:"hop"`
	Name      interface{} `json:"name"`
	Pubkey    interface{} `json:"pubkey"`
	Count     int         `json:"count"`
	DistRange interface{} `json:"distRange,omitempty"`
}

type ReachRing struct {
	Hops  int         `json:"hops"`
	Nodes []ReachNode `json:"nodes"`
}

type ObserverReach struct {
	ObserverName string      `json:"observer_name"`
	Rings        []ReachRing `json:"rings"`
}

type MultiObsObserver struct {
	ObserverID   string `json:"observer_id"`
	ObserverName string `json:"observer_name"`
	MinDist      int    `json:"minDist"`
	Count        int    `json:"count"`
}

type MultiObsNode struct {
	Hop       string             `json:"hop"`
	Name      interface{}        `json:"name"`
	Pubkey    interface{}        `json:"pubkey"`
	Observers []MultiObsObserver `json:"observers"`
}

type BestPathEntry struct {
	Hop          string      `json:"hop"`
	Name         interface{} `json:"name"`
	Pubkey       interface{} `json:"pubkey"`
	MinDist      int         `json:"minDist"`
	ObserverID   string      `json:"observer_id"`
	ObserverName string      `json:"observer_name"`
}

type TopologyResponse struct {
	UniqueNodes      int                       `json:"uniqueNodes"`
	AvgHops          float64                   `json:"avgHops"`
	MedianHops       float64                   `json:"medianHops"`
	MaxHops          int                       `json:"maxHops"`
	HopDistribution  []TopologyHopDist         `json:"hopDistribution"`
	TopRepeaters     []TopRepeater             `json:"topRepeaters"`
	TopPairs         []TopPair                 `json:"topPairs"`
	Observers        []ObserverRef             `json:"observers"`
	PerObserverReach map[string]*ObserverReach `json:"perObserverReach"`
	MultiObsNodes    []MultiObsNode            `json:"multiObsNodes"`
	BestPathList     []BestPathEntry           `json:"bestPathList"`
}

// ─── Analytics — Channels ──────────────────────────────────────────────────────

type ChannelAnalyticsSummary struct {
	Hash         int    `json:"hash"`
	Name         string `json:"name"`
	Messages     int    `json:"messages"`
	Senders      int    `json:"senders"`
	LastActivity string `json:"lastActivity"`
	Encrypted    bool   `json:"encrypted"`
}

type TopSender struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type ChannelTimelineEntry struct {
	Hour    string `json:"hour"`
	Channel string `json:"channel"`
	Count   int    `json:"count"`
}

type ChannelAnalyticsResponse struct {
	ActiveChannels  int                       `json:"activeChannels"`
	Decryptable     int                       `json:"decryptable"`
	Channels        []ChannelAnalyticsSummary `json:"channels"`
	TopSenders      []TopSender               `json:"topSenders"`
	ChannelTimeline []ChannelTimelineEntry    `json:"channelTimeline"`
	MsgLengths      []int                     `json:"msgLengths"`
}

// ─── Analytics — Distance ──────────────────────────────────────────────────────

type DistanceSummary struct {
	TotalHops      int     `json:"totalHops"`
	TotalPaths     int     `json:"totalPaths"`
	UncertainPaths int     `json:"uncertainPaths"`
	AvgDist        float64 `json:"avgDist"`
	MaxDist        float64 `json:"maxDist"`
}

type DistanceHop struct {
	FromName  string  `json:"fromName"`
	FromPk    string  `json:"fromPk"`
	ToName    string  `json:"toName"`
	ToPk      string  `json:"toPk"`
	Dist      float64 `json:"dist"`
	Type      string  `json:"type"`
	ObsCount  int     `json:"obsCount"`
	Hash      string  `json:"hash"`
	Timestamp string  `json:"timestamp"`
}

type DistancePathHop struct {
	FromName string  `json:"fromName"`
	FromPk   string  `json:"fromPk"`
	ToName   string  `json:"toName"`
	ToPk     string  `json:"toPk"`
	Dist     float64 `json:"dist"`
}

type DistancePath struct {
	Hash      string            `json:"hash"`
	TotalDist float64           `json:"totalDist"`
	HopCount  int               `json:"hopCount"`
	Timestamp string            `json:"timestamp"`
	Hops      []DistancePathHop `json:"hops"`
}

type CategoryDistStats struct {
	Count  int     `json:"count"`
	Avg    float64 `json:"avg"`
	Median float64 `json:"median"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
}

type DistOverTimeEntry struct {
	Hour  string  `json:"hour"`
	Avg   float64 `json:"avg"`
	Count int     `json:"count"`
}

type DistanceAnalyticsResponse struct {
	Summary       DistanceSummary               `json:"summary"`
	TopHops       []DistanceHop                 `json:"topHops"`
	TopPaths      []DistancePath                `json:"topPaths"`
	CatStats      map[string]*CategoryDistStats `json:"catStats"`
	DistHistogram *Histogram                    `json:"distHistogram"`
	DistOverTime  []DistOverTimeEntry           `json:"distOverTime"`
}

// ─── Analytics — Hash Sizes ────────────────────────────────────────────────────

type HashSizeHourly struct {
	Hour  string `json:"hour"`
	Size1 int    `json:"1"`
	Size2 int    `json:"2"`
	Size3 int    `json:"3"`
}

type HashSizeHop struct {
	Hex    string      `json:"hex"`
	Size   int         `json:"size"`
	Count  int         `json:"count"`
	Name   interface{} `json:"name"`
	Pubkey interface{} `json:"pubkey"`
}

type MultiByteNode struct {
	Name     string      `json:"name"`
	HashSize int         `json:"hashSize"`
	Packets  int         `json:"packets"`
	LastSeen string      `json:"lastSeen"`
	Pubkey   interface{} `json:"pubkey"`
}

type HashSizeAnalyticsResponse struct {
	Total          int              `json:"total"`
	Distribution   map[string]int   `json:"distribution"`
	Hourly         []HashSizeHourly `json:"hourly"`
	TopHops        []HashSizeHop    `json:"topHops"`
	MultiByteNodes []MultiByteNode  `json:"multiByteNodes"`
}

// ─── Analytics — Subpaths ──────────────────────────────────────────────────────

type SubpathResp struct {
	Path    string   `json:"path"`
	RawHops []string `json:"rawHops"`
	Count   int      `json:"count"`
	Hops    int      `json:"hops"`
	Pct     float64  `json:"pct"`
}

type SubpathsResponse struct {
	Subpaths       []SubpathResp `json:"subpaths"`
	TotalPaths     int           `json:"totalPaths"`
	UncertainPaths int           `json:"uncertainPaths"`
}

type SubpathNode struct {
	Hop    string      `json:"hop"`
	Name   string      `json:"name"`
	Lat    interface{} `json:"lat"`
	Lon    interface{} `json:"lon"`
	Pubkey interface{} `json:"pubkey"`
}

type SubpathSignal struct {
	AvgSnr  interface{} `json:"avgSnr"`
	AvgRssi interface{} `json:"avgRssi"`
	Samples int         `json:"samples"`
}

type ParentPath struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

type SubpathObserver struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type SubpathDetailResponse struct {
	Hops             []string          `json:"hops"`
	Nodes            []SubpathNode     `json:"nodes"`
	TotalMatches     int               `json:"totalMatches"`
	FirstSeen        interface{}       `json:"firstSeen"`
	LastSeen         interface{}       `json:"lastSeen"`
	Signal           SubpathSignal     `json:"signal"`
	HourDistribution []int             `json:"hourDistribution"`
	ParentPaths      []ParentPath      `json:"parentPaths"`
	Observers        []SubpathObserver `json:"observers"`
}

// ─── Channels ──────────────────────────────────────────────────────────────────

type ChannelResp struct {
	Hash         string      `json:"hash"`
	Name         string      `json:"name"`
	LastMessage  interface{} `json:"lastMessage"`
	LastSender   interface{} `json:"lastSender"`
	MessageCount int         `json:"messageCount"`
	LastActivity string      `json:"lastActivity"`
}

type ChannelListResponse struct {
	Channels []map[string]interface{} `json:"channels"`
	// ApprovedChannels is set only when channel proposals are on (then
	// always, [] included); nil keeps the response unchanged when off.
	ApprovedChannels *[]string `json:"approvedChannels,omitempty"`
}

type ChannelMessageResp struct {
	Sender          string      `json:"sender"`
	Text            string      `json:"text"`
	Timestamp       string      `json:"timestamp"`
	SenderTimestamp interface{} `json:"sender_timestamp"`
	PacketID        int64       `json:"packetId"`
	PacketHash      string      `json:"packetHash"`
	Repeats         int         `json:"repeats"`
	Observers       []string    `json:"observers"`
	Hops            int         `json:"hops"`
	SNR             interface{} `json:"snr"`
}

type ChannelMessagesResponse struct {
	Messages []map[string]interface{} `json:"messages"`
	Total    int                      `json:"total"`
}

// ─── Observers ─────────────────────────────────────────────────────────────────

type ObserverResp struct {
	ID              string      `json:"id"`
	Name            interface{} `json:"name"`
	IATA            interface{} `json:"iata"`
	LastSeen        interface{} `json:"last_seen"`
	FirstSeen       interface{} `json:"first_seen"`
	PacketCount     int         `json:"packet_count"`
	Model           interface{} `json:"model"`
	Firmware        interface{} `json:"firmware"`
	ClientVersion   interface{} `json:"client_version"`
	Radio           interface{} `json:"radio"`
	BatteryMv       interface{} `json:"battery_mv"`
	UptimeSecs      interface{} `json:"uptime_secs"`
	NoiseFloor      interface{} `json:"noise_floor"`
	LastPacketAt    interface{} `json:"last_packet_at"`
	PacketsLastHour int         `json:"packetsLastHour"`
	Lat             interface{} `json:"lat"`
	Lon             interface{} `json:"lon"`
	NodeRole        interface{} `json:"nodeRole"`
	// Issue #1478: surface naive-clock observers to the UI.
	// `clock_naive` is derived from clock_last_naive_at being within the
	// last 24h; once decayed, all three skew fields read as zero/null so the
	// chip and banner clear automatically.
	ClockNaive        bool        `json:"clock_naive"`
	ClockSkewSeconds  interface{} `json:"clock_skew_seconds"`
	ClockSkewCount24h int         `json:"clock_skew_count_24h"` // events on the UTC day of clock_last_naive_at
	ClockLastNaiveAt  interface{} `json:"clock_last_naive_at"`
	// Issue #1290: firmware 1.16 `repeat` flag — true=repeater,
	// false=listener-only, nil=unknown (legacy observer never sent the
	// field). UI tri-state badge renders nothing when nil so legacy
	// rows don't masquerade as confirmed repeaters (PR #1624 MAJOR-2).
	CanRelay *bool `json:"can_relay,omitempty"`
	// Role is the firmware role the observer reported in its /status, null
	// when it never did (#2733). NodeRole is the role of the node it matches.
	Role *string `json:"role"`
	// RadioHistory is every setting the observer reported, oldest first
	// (#1869). Only on GET /api/observers/{id}.
	RadioHistory []RadioStint `json:"radio_history,omitempty"`
	// Latest /neighbors report (#2270): when it arrived and how many
	// neighbors it named; absent when the observer never sent one.
	NeighborsReportAt *string `json:"neighbors_report_at,omitempty"`
	NeighborsCount    *int    `json:"neighbors_count,omitempty"`
	// The report itself, GET /api/observers/{id} only (#2271).
	NeighborReport *ObserverNeighborReport `json:"neighbor_report,omitempty"`
}

type ObserverListResponse struct {
	Observers  []ObserverResp `json:"observers"`
	ServerTime string         `json:"server_time"`
}

type SnrDistributionEntry struct {
	Range string `json:"range"`
	Count int    `json:"count"`
}

// ObserverDirectionCounts counts retained reports, including distinct paths
// for the same transmission. Missing and unrecognized directions stay unknown.
type ObserverDirectionCounts struct {
	RX      int `json:"rx"`
	TX      int `json:"tx"`
	Unknown int `json:"unknown"`
}

type ObserverAnalyticsResponse struct {
	Timeline        []TimeBucket             `json:"timeline"`
	PacketTypes     map[string]int           `json:"packetTypes"`
	NodesTimeline   []TimeBucket             `json:"nodesTimeline"`
	SnrDistribution []SnrDistributionEntry   `json:"snrDistribution"`
	RecentPackets   []map[string]interface{} `json:"recentPackets"`

	ReportsByDirection ObserverDirectionCounts `json:"reportsByDirection"`
}

// ─── Traces ────────────────────────────────────────────────────────────────────

type TraceEntry struct {
	Observer     interface{} `json:"observer"`
	ObserverName interface{} `json:"observer_name"`
	Time         string      `json:"time"`
	SNR          interface{} `json:"snr"`
	RSSI         interface{} `json:"rssi"`
	PathJSON     interface{} `json:"path_json"`
}

type TraceResponse struct {
	Traces []map[string]interface{} `json:"traces"`
}

// ─── Resolve Hops ──────────────────────────────────────────────────────────────

type HopCandidate struct {
	Name   string   `json:"name"`
	Pubkey string   `json:"pubkey"`
	Lat    *float64 `json:"lat"`
	Lon    *float64 `json:"lon"`
}

// HopResolution names the node of a hop when it is certain (Name and Pubkey
// set, Confidence unique_prefix) and lists the relays that share its prefix.
type HopResolution struct {
	Name       *string        `json:"name"`
	Pubkey     string         `json:"pubkey,omitempty"`
	Ambiguous  bool           `json:"ambiguous,omitempty"`
	Candidates []HopCandidate `json:"candidates"`
	Confidence string         `json:"confidence"` // unique_prefix, ambiguous or no_match
}

type ResolveHopsResponse struct {
	Resolved map[string]*HopResolution `json:"resolved"`
}

// ─── Config ────────────────────────────────────────────────────────────────────

type ThemeResponse struct {
	Branding   map[string]interface{} `json:"branding"`
	Theme      map[string]interface{} `json:"theme"`
	ThemeDark  map[string]interface{} `json:"themeDark"`
	NodeColors map[string]interface{} `json:"nodeColors"`
	TypeColors map[string]interface{} `json:"typeColors"`
	Home       interface{}            `json:"home"`
	// #1488 — marker stroke overlay so the frontend can apply server-side
	// defaults before the operator's localStorage override loads.
	MarkerStroke map[string]interface{} `json:"markerStroke,omitempty"`
}

type MapConfigResponse struct {
	Center []float64 `json:"center"`
	Zoom   int       `json:"zoom"`
}

type ClientConfigResponse struct {
	Roles               interface{}            `json:"roles"`
	HealthThresholds    interface{}            `json:"healthThresholds"`
	Map                 interface{}            `json:"map"`
	Tiles               interface{}            `json:"tiles,omitempty"` // deprecated
	SnrThresholds       interface{}            `json:"snrThresholds"`
	DistThresholds      interface{}            `json:"distThresholds"`
	MaxHopDist          interface{}            `json:"maxHopDist"`
	Limits              interface{}            `json:"limits"`
	PerfSlowMs          interface{}            `json:"perfSlowMs"`
	WsReconnectMs       interface{}            `json:"wsReconnectMs"`
	CacheInvalidateMs   interface{}            `json:"cacheInvalidateMs"`
	ExternalUrls        interface{}            `json:"externalUrls"`
	PropagationBufferMs float64                `json:"propagationBufferMs"`
	LiveMapMaxNodes     int                    `json:"liveMapMaxNodes"`
	Timestamps          TimestampConfig        `json:"timestamps"`
	DebugAffinity       bool                   `json:"debugAffinity,omitempty"`
	MapDarkTileProvider string                 `json:"mapDarkTileProvider,omitempty"` // deprecated. TODO: remove after v3.5.0
	Customizer          CustomizerClientConfig `json:"customizer"`
	ClientRxCoverage    bool                   `json:"clientRxCoverage"`
	ClientRfSamples     bool                   `json:"clientRfSamples"`
	// Present (true) only when clientRxCoverage.requireLinkedCompanion is set
	// and user management is on: CoreDrive RX then holds its queue until
	// its companion is linked.
	ClientRxRequireLinkedCompanion bool `json:"clientRxRequireLinkedCompanion,omitempty"`
	// Present only when clientRxCoverage is on and clientRxCoverage.appUrl
	// is a valid https URL: the coverage page shows it as a QR code.
	ClientRxAppURL string           `json:"clientRxAppUrl,omitempty"`
	PathTrust      *PathTrustConfig `json:"pathTrust,omitempty"`
	// packetStore.retentionHours: how far back any packet statistic can go.
	// Absent when the server keeps everything.
	PacketRetentionHours float64 `json:"packetRetentionHours,omitempty"`
	// Present only when user management is on, so the payload is unchanged
	// for every instance that leaves it off.
	UserManagement *ClientUserManagement `json:"userManagement,omitempty"`
	// Present only when los.enabled: the map route view's line-of-sight
	// defaults (los_config.go).
	LOS *LOSClientConfig `json:"los,omitempty"`
	// Present only when planner.enabled (planner_config.go).
	Planner *PlannerClientConfig `json:"planner,omitempty"`
	// Present only when locationPrivacy is on: served positions are
	// approximate, within radiusM (location_privacy.go).
	LocationPrivacy *ClientLocationPrivacy `json:"locationPrivacy,omitempty"`
	// Present only when ducting.enabled (ducting_config.go).
	Ducting *DuctingClientConfig `json:"ducting,omitempty"`
}

// ClientUserManagement tells the frontend that accounts exist, and whether
// channel proposals and node notifications are on. CompanionLinking says the
// device-token and companion routes exist: CoreDrive RX shows its login only
// then, because an older CoreScope answers those paths with the SPA page.
// RepeaterTokens says device tokens may ask for the repeater scopes and that
// repeater edits take a baseRevision; a client offers native claims and
// edits only then.
type ClientUserManagement struct {
	Enabled          bool `json:"enabled"`
	ChannelProposals bool `json:"channelProposals,omitempty"`
	Notifications    bool `json:"notifications,omitempty"`
	CompanionLinking bool `json:"companionLinking,omitempty"`
	ObserverLogins   bool `json:"observerLogins,omitempty"`
	RepeaterTokens   bool `json:"repeaterTokens,omitempty"`
}

// CustomizerClientConfig is the operator-side customizer-modal knobs that
// /api/config/client surfaces to the frontend. Issue #1508. The field is
// always present (DisabledTabs defaults to an empty slice) so the frontend
// can blindly call `.disabledTabs.includes(...)` without an undefined guard.
type CustomizerClientConfig struct {
	DisabledTabs []string `json:"disabledTabs"`
}

// ─── IATA Coords ───────────────────────────────────────────────────────────────

type IataCoord struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type IataCoordsResponse struct {
	Coords map[string]IataCoord `json:"coords"`
}

// ─── Audio Lab ─────────────────────────────────────────────────────────────────

type AudioLabPacket struct {
	Hash             interface{} `json:"hash"`
	RawHex           interface{} `json:"raw_hex"`
	DecodedJSON      interface{} `json:"decoded_json"`
	ObservationCount int         `json:"observation_count"`
	PayloadType      int         `json:"payload_type"`
	PathJSON         interface{} `json:"path_json"`
	ObserverID       interface{} `json:"observer_id"`
	Timestamp        interface{} `json:"timestamp"`
}

type AudioLabBucketsResponse struct {
	Buckets map[string][]AudioLabPacket `json:"buckets"`
}

// ─── WebSocket ─────────────────────────────────────────────────────────────────

type WSMessage struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}
