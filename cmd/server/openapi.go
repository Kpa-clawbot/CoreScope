package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/gorilla/mux"
)

// routeMeta holds metadata for a single API route.
type routeMeta struct {
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	Tag         string `json:"tag"`
	Auth        bool   `json:"auth,omitempty"`
	// Session marks routes that also accept the user-management session
	// cookie (optional feature). With Auth too, either credential works.
	// Set both flags for requireAdmin routes.
	Session     bool        `json:"session,omitempty"`
	QueryParams []paramMeta `json:"queryParams,omitempty"`
	// Response, when non-nil, is the OpenAPI schema object for the 200
	// application/json response body. Routes without it fall back to the
	// generic {"type":"object"} placeholder. Use schemaRef(...) to point
	// at a named entry in components/schemas (see componentSchemas).
	Response map[string]interface{} `json:"-"`
	// JSONErrors maps status codes to the fixed messages sent by writeError.
	JSONErrors map[string]string `json:"-"`
}

type paramMeta struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Required        bool     `json:"required,omitempty"`
	AllowEmptyValue bool     `json:"allowEmptyValue,omitempty"`
	Type            string   `json:"type"` // "string", "integer", "boolean"
	Enum            []string `json:"enum,omitempty"`
	Default         string   `json:"default,omitempty"`
}

// routeDescriptions returns metadata for all known API routes.
// Key format: "METHOD /path/pattern"
func routeDescriptions() map[string]routeMeta {
	return map[string]routeMeta{
		// Config
		"GET /api/config/cache":              {Summary: "Get cache configuration", Tag: "config"},
		"GET /api/config/client":             {Summary: "Get client configuration", Description: "Frontend configuration. `clientRxAppUrl` is present only when clientRxCoverage is enabled and clientRxCoverage.appUrl is an absolute https URL; the coverage page shows it as a QR code. `locationPrivacy` ({enabled, radiusM}) is present only when location privacy is on: served node positions are then approximate, within radiusM metres.", Tag: "config"},
		"GET /api/config/regions":            {Summary: "Get configured regions", Tag: "config"},
		"GET /api/config/region-quick-picks": {Summary: "Get region quick picks", Description: "Named groups of region (IATA) codes from config regionQuickPicks, offered as one-tap choices by the region filter. Always a list; empty when none are configured.", Tag: "config"},
		"GET /api/config/theme":              {Summary: "Get theme configuration", Description: "Returns color maps, CSS variables, and theme defaults.", Tag: "config"},
		"GET /api/config/map":                {Summary: "Get map configuration", Tag: "config"},
		"GET /api/config/geo-filter":         {Summary: "Get geo-filter configuration", Tag: "config"},
		"GET /api/config/areas":              {Summary: "List configured areas", Description: "Returns an array of configured area keys and labels with a non-empty label. Labels are not trimmed and keys are not filtered by prefix. Returns an empty array when no entries qualify. Result order is unspecified. Public endpoint with no query parameters.", Tag: "config", Response: schemaRef("ConfigAreasResponse")},
		"GET /api/config/areas/polygons":     {Summary: "Get configured area geometry", Description: "Returns polygon coordinates and bounds for all configured areas, including unlabeled entries. Empty polygons and unset bounds are omitted. Each bound is independently optional and can appear alongside a polygon, even when set to zero. Returns an empty array when no areas are configured. Result order is unspecified. Public endpoint with no query parameters.", Tag: "config", Response: schemaRef("ConfigAreaPolygonsResponse")},

		// Admin / system
		"GET /api/health":      {Summary: "Health check", Description: "Returns server health, uptime, and memory stats.", Tag: "admin"},
		"GET /api/healthz":     {Summary: "Query readiness", Description: "Public readiness probe with no parameters. Returns 503 application/json with {ready:false,reason:\"loading\"} while initializing. Returns 200 with ready:true, loadedTx and loadedObs counts for the current in-memory store (not database totals), and the fixed from_pubkey_backfill compatibility values {total:0,processed:0,done:true}; these do not report actual ingestor migration progress. db is the state of the database (SQLite or PostgreSQL) as found by a probe the server runs every 5 seconds, never by the request: ok, busy (every pooled connection stayed in use for the 2-second probe, so the database was not asked: it is slow, or it has stopped answering the queries that hold the connections) or unreachable (the probe failed or got no answer within 2 seconds; this stays until the database answers a probe). dbLastOkUnix is when the database last answered. The status stays 200 when db is busy or unreachable, because the server still answers from memory: monitor db, not the status code, and alert on any value but ok. Neither field is sent in the 503 response. ingest_liveness is an optional map from source names to reported receipt and handler-entry timestamps from the ingestor stats file; it is omitted when that data is unavailable or empty, and on PostgreSQL, where it is a row of the database, while db is not ok. The handler-entry clock resets to 0 on MQTT connection/reconnection, while the receipt clock is retained for the current source state. ready:true does not establish MQTT freshness or successful database writes.", Tag: "admin", Response: schemaRef("ReadinessResponse")},
		"GET /api/stats":       {Summary: "Network statistics", Description: "Returns aggregate stats (node counts, packet counts, observer counts). Cached for 10s.", Tag: "admin"},
		"GET /api/perf":        {Summary: "Performance statistics", Description: "Returns per-endpoint request timing and slow query log. The sqlite block describes the analyzer database whichever backend it is: its engine field is \"sqlite\" or \"postgres\". On PostgreSQL dbSizeMB is the database size, rows are planner estimates, and walSizeMB and freelistMB are zero.", Tag: "admin"},
		"GET /api/mqtt/status": {Summary: "MQTT source status", Description: "Returns per-MQTT-source connection state and counters (lastConnectUnix, lastPacketUnix, packetsTotal, etc.). Broker URL passwords are masked. Sourced from the ingestor stats file; empty list when unavailable. (#1043)", Tag: "admin"},
		"POST /api/perf/reset": {Summary: "Reset performance stats", Tag: "admin", Auth: true, Session: true},

		"GET /api/perf/io":            {Summary: "Process disk I/O rates", Description: "Per-second server disk I/O rates from /proc/self/io (Linux): read/write/cancelled-write bytes and read/write syscall rates. The first server sample has zero rates. Includes an ingestor object when a usable, recent ingestor I/O sample is available; omits it when unavailable.", Tag: "admin"},
		"GET /api/perf/sqlite":        {Summary: "SQLite diagnostic metrics", Description: "Returns SQLite WAL sizes (walSize in bytes; walSizeMB in MiB), pageCount, pageSize and cacheSize. cacheHitRate is the PacketStore row-cache hit ratio, not a SQLite cache counter. Unavailable database/WAL measurements remain zero; failures reading these diagnostics do not change the 200 status. On a PostgreSQL database this endpoint answers 404 {\"error\":\"not available: the database is PostgreSQL\"}.", Tag: "admin"},
		"GET /api/perf/write-sources": {Summary: "Ingestor write counters", Description: "Returns ingestor write counters under sources and the published timestamp as sampleAt. Backfill counters use backfill_ prefixes. Successfully decoded stats also include writer_perf (empty when no writer metrics were published). An unreadable or malformed stats file returns 200 with empty sources, an empty sampleAt and no writer_perf. No freshness check is applied to the published timestamp.", Tag: "admin"},
		// "POST /api/admin/prune" removed in #1283 (ingestor owns prune).
		"GET /api/debug/affinity": {Summary: "Debug neighbor affinity scores", Tag: "admin", Auth: true, Session: true},
		"GET /api/backup":         {Summary: "Download SQLite backup", Description: "Streams a consistent SQLite snapshot of the analyzer DB (VACUUM INTO). Response is application/octet-stream with attachment filename corescope-backup-<unix>.db. On a PostgreSQL database it answers 501 with a JSON error: back up with pg_dump instead (see docs/postgresql.md).", Tag: "admin", Auth: true, Session: true},

		"GET /api/dropped-packets": {
			Summary: "List recently dropped packets", Tag: "admin", Auth: true, Session: true,
			Description: "Returns matching packets newest first, or an empty array if none match. Both filters apply when supplied. " +
				"Requires a strong API key. With user management enabled, an admin session also works if the key header is absent or empty. " +
				"Access failures return 401 or 403. A database query failure returns 500.",
			QueryParams: []paramMeta{
				{Name: "limit", Type: "integer", Description: "Missing, invalid or non-positive values use 100. Positive values are capped at listLimits.packetsMax (default 10000). If the result exceeds 500, the limit resets to 100."},
				{Name: "observer", Type: "string", Description: "Exact observer_id to match. Empty values are ignored."},
				{Name: "pubkey", Type: "string", Description: "Exact node_pubkey to match. Empty values are ignored."},
			},
			Response: schemaRef("DroppedPacketsResponse"),
		},

		// User management (optional; routes exist only when userManagement.enabled)
		"POST /api/auth/register":                              {Summary: "Register an account", Description: "Creates a pending account and mails an activation link. The response is identical whether or not the address is already registered.", Tag: "users"},
		"POST /api/auth/activate":                              {Summary: "Activate an account", Description: "Request body {token, password}: the mailed activation token and the account password chosen at (the newest) registration. A wrong password answers 401 and leaves the token usable; attempts are rate-limited per account. On success consumes the token, activates the account and starts a session.", Tag: "users"},
		"POST /api/auth/login":                                 {Summary: "Log in", Description: "Email + password. Sets the cs_session cookie. Rate-limited per IP and per address.", Tag: "users"},
		"POST /api/auth/device-token":                          {Summary: "Issue a device token (CoreDrive RX, mobile clients)", Description: "Body {email, password, deviceName, scopes}. scopes is optional: omitted (or null) means [\"rx\"], what CoreDrive RX gets; otherwise a non-empty list of rx, repeater:claim and repeater:edit (400 for an empty list or any other value, checked before the password). 200 {token, expiresAt, user: {id, displayName}, scopes} with the granted scopes, repeats removed, in that order. The token is a bearer credential (Authorization: Bearer <token>), valid 90 days and extended on use. Every device token may use /api/auth/me and /api/auth/logout; rx adds /api/account/settings and /api/account/companions*; repeater:claim adds POST and DELETE /api/repeaters/{pubkey}/claim and POST /api/repeaters/{pubkey}/claim-requests/{userId}/approve and /decline; repeater:edit adds PUT /api/repeaters/{pubkey}/info; either repeater scope adds the caller fields on GET /api/repeaters/{pubkey}/info and opens GET /api/account/repeaters. Other routes answer 403 to it. deviceName is cleaned (control characters removed, trimmed, at most 64 characters) and shown under Devices. Same 401 answer, rate limits (shared with /api/auth/login) and user.login audit row (detail via=device, plus the scopes) as /api/auth/login. No Origin check: nothing is stored in the browser.", Tag: "users"},
		"POST /api/auth/logout":                                {Summary: "Log out", Description: "With the cs_session cookie (Origin must be publicBaseUrl): ends that browser session and clears the cookie. With Authorization: Bearer <device token>: revokes that device token.", Tag: "users"},
		"GET /api/auth/me":                                     {Summary: "Current user", Description: "Returns the logged-in user and the CSRF token, or 401. Also accepts a device token (Authorization: Bearer); csrfToken is then empty and scopes lists the token's granted scopes (absent for a browser session).", Tag: "users", Session: true},
		"POST /api/auth/forgot":                                {Summary: "Request a password reset", Tag: "users"},
		"POST /api/auth/reset":                                 {Summary: "Reset the password", Description: "Consumes the mailed reset token and ends all sessions of the user.", Tag: "users"},
		"PATCH /api/account":                                   {Summary: "Update profile", Tag: "users", Session: true},
		"DELETE /api/account":                                  {Summary: "Delete own account", Tag: "users", Session: true},
		"POST /api/account/password":                           {Summary: "Change password", Tag: "users", Session: true},
		"POST /api/account/email":                              {Summary: "Request an address change", Tag: "users", Session: true},
		"POST /api/account/confirm-email":                      {Summary: "Confirm an address change", Tag: "users"},
		"GET /api/account/sessions":                            {Summary: "List own sessions", Description: "[{id, kind, label, createdAt, lastSeenAt, expiresAt, userAgent, current, scopes}]. kind is web (a browser) or device (a device token: CoreDrive RX or another app); label is the device name, empty for web sessions; scopes lists a device token's scopes (absent for web sessions). DELETE /api/account/sessions/{id} revokes either kind.", Tag: "users", Session: true},
		"DELETE /api/account/sessions/{id}":                    {Summary: "Revoke one own session", Tag: "users", Session: true},
		"GET /api/account/settings":                            {Summary: "Get own synced settings", Description: "Returns {revision, generation, doc, allowlist}. doc is {v: 1, keys: {<localStorage key>: <raw string>}} or null at revision 0. generation is a random id of the stored document (empty at revision 0); revisions restart at 1 after a DELETE, the generation does not repeat. allowlist lists the keys the server accepts: {key, kind: set|scalar, id?}, where id names the field that identifies an item of a set (absent: the item itself).", Tag: "users", Session: true},
		"PUT /api/account/settings":                            {Summary: "Replace own synced settings", Description: "Body {baseRevision, baseGeneration, doc}. 200 {revision, generation}. 409 {revision, generation, doc} when baseRevision is not the stored revision or, with a stored document, baseGeneration is not its generation. baseRevision 0 without a stored document starts a new generation. 400 when doc is not {v: 1, keys} or holds a key that is never synced or not allowlisted. 413 above 256 KiB. 429 above 60 PUT requests per hour per user.", Tag: "users", Session: true},
		"DELETE /api/account/settings":                         {Summary: "Delete own synced settings", Description: "Removes the stored document; the next PUT (baseRevision 0) starts a new one in a new generation.", Tag: "users", Session: true},
		"POST /api/account/companions/challenge":               {Summary: "Start linking a companion", Description: "Body {pubkey} (64 hex). 200 {challenge, expiresAt, host}: host is what to sign (the host of userManagement.publicBaseUrl); challenge is 32 random bytes as hex, single use, valid 5 minutes, bound to the caller and the pubkey. 400 malformed pubkey; 429 above 60 challenge + link requests per hour per user and per IP. Accepts a device token (Authorization: Bearer).", Tag: "users", Session: true},
		"POST /api/account/companions":                         {Summary: "Link a companion", Description: "Body {pubkey, challenge, signature, name}. signature is the companion's Ed25519 signature (64 bytes, hex) over the UTF-8 string \"corescope-link:\" + host of userManagement.publicBaseUrl + \":\" + challenge. The challenge is consumed in every case. 200 {pubkey, name, linkedAt}. The synced settings (meshcore-my-nodes) are not touched: a companion is not a node to monitor. A companion linked to another account moves to the caller (the newest proof wins); both get a companion.transfer audit row and the previous owner a mail (a security notice, sent whatever the node notification settings are). 400 malformed pubkey or signature, or a signature that does not verify; 410 challenge missing, expired, used, or bound to another user or pubkey; 429 rate limited. Accepts a device token.", Tag: "users", Session: true},
		"GET /api/account/repeaters":                           {Summary: "List own claimed repeaters", Description: "{repeaters: [{pubkey, name, known, inactive, role, claimedAt, lastHeard, status, comaintainers, claimRequests}], requested: [{pubkey, name, requestedAt}]} for My account, My repeaters: named repeaters first by name, then the unnamed by pubkey. inactive is true when retention moved the node to inactive_nodes (silent longer than retention.nodeDays); its name, role and last advert are read from there. known is false only when the node is in neither nodes nor inactive_nodes (the claim stays). lastHeard is the newer of the last advert and the last transmission certainly from the node, or null. status is the saved repeater status or null. comaintainers are the other active claimers' display names. claimRequests [{userId, displayName, requestedAt}] are the pending requests to join that repeater's claimers, present when there are some and the caller may review them. requested lists the caller's own pending requests, newest first. A browser session or a device token with repeater:claim or repeater:edit; an rx-only token answers 403.", Tag: "users", Session: true},
		"GET /api/account/companions":                          {Summary: "List own linked companions", Description: "[{pubkey, name, linkedAt, lastSeenAt}], newest link first. lastSeenAt is the newest client reception of that companion (rx_at as stored) or null. Accepts a device token.", Tag: "users", Session: true},
		"DELETE /api/account/companions/{pubkey}":              {Summary: "Unlink an own companion", Description: "204. Stored coverage stays. 400 malformed pubkey, 404 not linked to the caller. Accepts a device token.", Tag: "users", Session: true},
		"GET /api/account/observer-login":                      {Summary: "Own observer MQTT login", Description: "{login: null} or {login: {username, createdAt, revoked}, observers: [{pubkey, name, lastSeenAt}]}. observers are the pubkeys bound to the caller (the first time an observer publishes with the login); name and lastSeenAt come from the analyzer observers (empty name and null lastSeenAt when unknown). Never contains the password, its hash or its ciphertext. Routes exist only when userManagement.observerLogins is enabled. Not available to device tokens.", Tag: "users", Session: true},
		"POST /api/account/observer-login":                     {Summary: "Request an observer MQTT login", Description: "Generates a username and password, stores the password hashed and sealed, and mails the credentials to the account address in five formats (meshcoretomqtt, Gessaman or Dutch-MeshCore observer firmware, Home Assistant meshcore-ha, OpenHop, plain). 201 {sent: true}: the response never carries the credentials. 409 when the caller already has a login, 403 when it was revoked, 503 when the mail could not be sent (the login exists; use resend) or the feature failed to load.", Tag: "users", Session: true},
		"POST /api/account/observer-login/resend":              {Summary: "Mail the observer MQTT credentials again", Description: "Mails the same credentials again. 200 {sent: true}. 404 without a login, 403 when revoked, 429 after 3 credential mails in 24 hours (the first mail counts; Retry-After in seconds), 503 when the mail fails.", Tag: "users", Session: true},
		"PUT /api/repeaters/{pubkey}/info":                     {Summary: "Edit a repeater's community details", Description: "A browser session (with the CSRF header) or a device token with repeater:edit. Body is a full replace, omitted fields are cleared, and an unchanged body is a no-op: {heightM (null = unknown, 0 to 300), gainDbi (omitted = 0, -10 to 30), status (active|maintenance|decommissioned|empty), power (mains|battery|solar|empty), notes (at most 500 characters), baseRevision (optional)}. With baseRevision the save is conditional: it must be the stored revision (0 when no details are saved yet), checked in the same statement as the write; otherwise 409 with the stored repeater info (canEdit and claimedByMe included) and nothing is written, also for a body that would change nothing. Merge and retry from the 409's revision. Without baseRevision the save is unconditional. 200 the repeater info with canEdit and claimedByMe. Allowed for an admin, for any active user when the repeater has no active claimer, otherwise only for its claimers. Writes a repeater.edit audit row with the changed fields (none when nothing changed), with via=device when sent with a device token. 400 malformed pubkey, invalid value, negative baseRevision, or a node that is not a repeater; 401 not logged in or the token is gone; 403 not a maintainer, CSRF failure or a token without repeater:edit; 404 unknown node; 429 above 120 repeater requests per hour per user and per IP.", Tag: "users", Session: true},
		"POST /api/repeaters/{pubkey}/claim":                   {Summary: "Claim a repeater", Description: "A browser session (with the CSRF header) or a device token with repeater:claim. No body. 200 the repeater info with canEdit and claimedByMe. A repeater may have several claimers. Idempotent: a repeat answers 200 and writes no second repeater.claim audit row (via=device when sent with a device token). With userManagement.repeaterClaimApproval claimers or admin, a claim on a repeater that already has active claimers is saved as a pending request instead: 202 the repeater info with claimedByMe false and claimPending true, and a repeater.claim.request audit row; a repeat while pending answers 202 again. The first claim of a repeater without active claimers is always immediate, decided atomically, so of two simultaneous first claims one lands and the other becomes a request. A pending request gives no edit rights and does not count as a claim. 400 malformed pubkey or not a repeater; 401 not logged in or the token is gone; 403 CSRF failure or a token without repeater:claim; 404 unknown node; 409 {error, retryAt} when a request of the caller for this repeater was declined less than 7 days ago: retryAt (RFC 3339) is when they may ask again, and no Retry-After is sent, so clients do not read it as a rate limit; 429 rate limited.", Tag: "users", Session: true},
		"DELETE /api/repeaters/{pubkey}/claim":                 {Summary: "Remove own claim on a repeater", Description: "A browser session (with the CSRF header) or a device token with repeater:claim. Removes only the caller's claim; other claimers keep theirs. Without a claim it withdraws the caller's pending request (a declined one stays until its cooldown ends). 200 the repeater info with canEdit and claimedByMe. Writes a repeater.unclaim audit row, or repeater.claim.withdraw for a request (via=device when sent with a device token). 400 malformed pubkey; 401 not logged in or the token is gone; 403 CSRF failure or a token without repeater:claim; 404 the caller has neither a claim nor a pending request on it; 429 rate limited.", Tag: "users", Session: true},
		"GET /api/repeaters/info":                              {Summary: "Community details of all repeaters with details or claimers", Description: "{repeaters: [...]} ordered by pubkey; each entry has the shape of GET /api/repeaters/{pubkey}/info without canEdit and claimedByMe. Contains every pubkey with a saved info row or at least one active claimer. Only display names are public, never email. 404 when user management is off.", Tag: "users", Session: false},
		"GET /api/repeaters/{pubkey}/info":                     {Summary: "Community details of one repeater", Description: "{pubkey, revision, heightM, gainDbi, status, power, notes, claimers: [{displayName, claimedAt}], updatedAt, updatedBy}. revision counts saves of the details from 1 (claims do not change it); send it as baseRevision with PUT. A repeater without a saved row answers 200 with defaults: revision 0, heightM null, gainDbi 0, status null, power null, notes \"\", claimers [], updatedAt null, updatedBy null. heightM 0 is a real value, null is unknown. canEdit, claimedByMe, claimPending (the caller's request to join the claimers is pending) and claimNeedsApproval (a claim by the caller now would be a request) appear with a browser session, or with a device token holding repeater:claim or repeater:edit; a device token without either scope, or a bearer that is no live device token (unknown, expired, or an auth proxy's own Authorization header), reads the public view. claimRequests [{userId, displayName, requestedAt}], the pending requests oldest first, appears only for a caller who may approve or decline them (an admin, or an active claimer unless repeaterClaimApproval is admin). The pubkey is case-insensitive; 400 when it is not 64 hex characters. No analyzer lookup: any well-formed pubkey answers. 404 when user management is off.", Tag: "users", Session: false},
		"GET /api/account/export":                              {Summary: "Download own account data", Description: "One JSON file (Content-Disposition attachment corescope-account-<YYYY-MM-DD>.json): {formatVersion: 1, exportedAt, instance, profile, sessions (with kind web|device and the device label), companions (linked companions: pubkey, name, linkedAt), settings, proposals, notifications: {prefs, watches, pushDevices: [{analyzerId, installationId, expiresAt}]}, audit, mail, observerLogin: {username, createdAt, revoked} or null, observerBindings: [{pubkey, boundAt, boundBy}], repeaterClaims: [{pubkey, claimedAt}], newest first, all own claims, repeaterClaimRequests: [{pubkey, requestedAt, declinedAt}], newest first, every own request to join a repeater's claimers (declinedAt null while pending)}. Every row, no caps. Leaves out the password hash, every session, link and unsubscribe token, and companion link challenges. Audit rows name other accounts by id only. Includes activatedAt, activatedBy (id) and each mail row's to-address. Records a user.export audit row after the file is built.", Tag: "users", Session: true},
		"GET /api/admin/users":                                 {Summary: "List users (admin)", Tag: "users", Session: true, QueryParams: []paramMeta{{Name: "status", Description: "pending | active | disabled", Type: "string"}, {Name: "role", Description: "user | admin", Type: "string"}, {Name: "q", Description: "Substring of email or display name", Type: "string"}, {Name: "bouncing", Description: "1 = only addresses whose mail bounces", Type: "string"}}},
		"DELETE /api/admin/repeaters/{pubkey}/claims/{userId}": {Summary: "Remove a user's claim on a repeater (admin)", Description: "Browser session only; device tokens answer 403. 204. Writes a repeater.unclaim audit row with actor = the admin, target = the user and detail {pubkey, by: admin}. 400 malformed pubkey or user id; 401 not logged in; 403 not an admin or CSRF failure; 404 no such claim.", Tag: "users", Session: true},
		"GET /api/admin/users/{id}":                            {Summary: "User detail with sessions, companions, repeater claims, mail log and audit (admin)", Description: "{user, sessions, companions, repeaterClaims, repeaterClaimRequests, mail, audit}. companions is [{pubkey, name, linkedAt, lastSeenAt}] like GET /api/account/companions. repeaterClaims is [{pubkey, claimedAt}], newest first, every claim of the user whatever the user's status. repeaterClaimRequests is [{pubkey, requestedAt, declinedAt}], newest first, every request of the user to join a repeater's claimers, pending (declinedAt null) and declined. mailDeliveryStatus is false when the provider (smtp) cannot report delivery events: mail shows as sent and there is nothing to refresh.", Tag: "users", Session: true},
		"DELETE /api/admin/users/{id}":                         {Summary: "Delete a user (admin)", Tag: "users", Session: true},
		"POST /api/admin/users/{id}/disable":                   {Summary: "Disable a user (admin)", Tag: "users", Session: true},
		"POST /api/admin/users/{id}/enable":                    {Summary: "Enable a user (admin)", Tag: "users", Session: true},
		"POST /api/admin/users/{id}/role":                      {Summary: "Change a user's role (admin)", Tag: "users", Session: true},
		"POST /api/admin/users/{id}/resend-activation":         {Summary: "Resend the activation mail (admin)", Tag: "users", Session: true},
		"POST /api/admin/users/{id}/activate":                  {Summary: "Activate a pending user manually (admin)", Description: "For when mail keeps failing. The address stays unverified; recorded as activatedBy + audit row.", Tag: "users", Session: true},
		"POST /api/admin/users/{id}/mail/{mailId}/refresh":     {Summary: "Pull delivery events for one mail from the provider (admin)", Tag: "users", Session: true},
		"GET /api/admin/audit":                                 {Summary: "Global audit log (admin)", Description: "Newest first, keyset-paginated: {entries, next}. Pass next as before for the following page; next is null on the last page. Entry: {id, at, action, actor, target, detail}; actor and target are {id, displayName, email}, {id, deleted: true} for a removed account, or null for the system. Login rows (user.login, user.login.failed) are kept 90 days. 400 on an invalid parameter.", Tag: "users", Session: true, QueryParams: []paramMeta{{Name: "action", Description: "One action, or a group ending in .* (user.login.* matches user.login and user.login.failed)", Type: "string"}, {Name: "user", Description: "User id, as actor or target", Type: "integer"}, {Name: "from", Description: "RFC 3339 time, inclusive", Type: "string"}, {Name: "to", Description: "RFC 3339 time, inclusive", Type: "string"}, {Name: "before", Description: "Only entries with a smaller id (next of the previous page)", Type: "integer"}, {Name: "limit", Description: "Page size, default 100, capped at 500", Type: "integer"}}},
		"GET /api/admin/notifications/push-relay":              {Summary: "Push relay enrollment status (admin)", Description: "Returns {state, publicOrigin, relayOrigin?, relayName?, originLocked?, presets?, analyzerId?, paused?, disconnectPending?, usage?}. presets lists the relays an admin can pick by name while state is available. usage, while connected, counts active users with a live device link (users), those links (devices), links ending within 7 days (expiringSoon), deliveries waiting (queued), deliveries the relay took and deliveries dropped after errors in the last 30 days (sent30d, failed30d); a delivery is one alert to one device, so an alert to a user with two devices counts twice, and the newest delivery the relay took in those 30 days (lastSentAt, omitted without one). It never returns device, subscription or user identifiers.", Tag: "users", Session: true},
		"POST /api/admin/notifications/push-relay":             {Summary: "Enroll the analyzer with a push relay (admin)", Description: "Body {relayOrigin}: a preset's origin or any HTTPS relay origin. When the server configuration locks the origin, relayOrigin may be omitted and otherwise must match it. 400 without a relay or for a non-HTTPS origin. Proves control of the configured public HTTPS origin. Requires the admin session and CSRF token.", Tag: "users", Session: true},
		"PUT /api/admin/notifications/push-relay":              {Summary: "Pause or resume push delivery (admin)", Description: "Set paused to true or false. Keeps the relay enrollment and device links. Requires the admin session and CSRF token.", Tag: "users", Session: true},
		"DELETE /api/admin/notifications/push-relay":           {Summary: "Disconnect the push relay (admin)", Description: "For self-service enrollments, revokes the analyzer at the relay and removes its local push state. Requires the admin session and CSRF token.", Tag: "users", Session: true},
		"GET /api/admin/notifications/pushover":                {Summary: "Pushover status (admin)", Description: "Read-only. Returns {state, connect?, users, queued, sent30d, maxPerMonth?, lastSentAt?}. state is configured, not_configured (no userManagement.notifications.pushover) or notifications_disabled. users counts active users with Pushover on, queued the unexpired messages waiting, sent30d the messages sent in the last 30 days against maxPerMonth. lastSentAt is the newest send in the kept log (about 32 days), omitted without one. connect is true when a subscription code offers Connect Pushover. Never returns the token or user keys.", Tag: "users", Session: true},
		"GET /api/push-relay/enrollment-proof":                 {Summary: "Verify public analyzer control during push relay enrollment", Description: "During an active enrollment only, returns a signature binding the requesting relay's origin to its unpadded base64url-encoded 32-byte challenge (see docs/specs/2026-11-22-push-relay-contract.md).", Tag: "users", QueryParams: []paramMeta{{Name: "challenge", Type: "string"}}},
		"GET /api/admin/stats":                                 {Summary: "User figures for the admin overview (admin)", Description: "Accounts by status, active admins, pending accounts older than 24 hours (stuckPending), bouncing addresses, registrations in 7 and 30 days and per UTC day for 30 days (newPerDay, oldest first), users active in 7 and 30 days, logins and failed logins in 24 hours, mail sent in 7 days by latest delivery status (mail7d), accounts with 5 or more failed logins in 24 hours (guessing: [{userId, displayName, failed}]), and mailDeliveryStatus: false when the provider (smtp) cannot report delivery events, so mail counts only as sent.", Tag: "users", Session: true},
		"POST /api/admin/mail/test":                            {Summary: "Send a test mail to your own address (admin)", Description: "Sends a fixed test mail to the calling admin's own address through the configured provider; the address is never a parameter and any body is ignored. 200 {ok: true, provider, messageId}; 502 {ok: false, provider, error} with the provider's error text, addresses redacted. Recorded in the mail log with purpose test and as a mail.test audit row with detail {provider, result: ok|failed}. 401 not logged in, 403 not an admin or CSRF failure, 429 above 3 test mails per admin and per IP address per 10 minutes (Retry-After in seconds).", Tag: "users", Session: true},
		"GET /api/admin/observer-logins":                       {Summary: "List observer MQTT logins and bindings (admin)", Description: "{logins: [{userId, email, displayName, username, createdAt, revoked, lastAuthAt, observers: [pubkey]}], bindings: [{pubkey, userId|null, boundAt, boundBy, confirmedAt|null}]}. confirmedAt is when the owner's own login first published under the pubkey. Never contains passwords, hashes or ciphertext. Routes exist only when userManagement.observerLogins is enabled.", Tag: "users", Session: true},
		"POST /api/admin/observer-logins/{id}/revoke":          {Summary: "Revoke a user's observer MQTT login (admin)", Description: "Takes effect at once for the broker hooks. 404 when the user has no login. Records an observer.login.revoke audit row.", Tag: "users", Session: true},
		"POST /api/admin/observer-logins/{id}/reissue":         {Summary: "Issue new observer MQTT credentials (admin)", Description: "New username and password, revocation cleared, credentials mailed to the account address. 200 {sent: true}; 404 without a login; 503 when the mail fails (the new login is already active). Records an observer.login.reissue audit row without the password.", Tag: "users", Session: true},
		"PUT /api/admin/observer-bindings/{pubkey}":            {Summary: "Reassign or unbind an observer (admin)", Description: "Body {userId: n} binds the pubkey to that user (bound_by admin, no per-user cap); {userId: null} removes the binding so the next publisher can claim it. Records an observer.binding.set audit row.", Tag: "users", Session: true},
		"GET /api/admin/users-backup":                          {Summary: "Download a users.db snapshot (admin)", Description: "A fresh, consistent copy of users.db (VACUUM INTO) as application/octet-stream, attachment corescope-users-<YYYYMMDD-HHMMSS>.db (UTC). It holds every password hash and address: store it encrypted. Records a user.backup audit row. This route works the same with a PostgreSQL analyzer database, which is backed up with pg_dump instead (GET /api/backup answers 501). With the accounts in PostgreSQL (userManagement.dsn) there is no users.db: 501 {\"error\": \"accounts are stored in PostgreSQL; back them up with pg_dump\"}. The analyzer database has its own route, GET /api/backup.", Tag: "users", Session: true},
		"POST /api/proposals":                                  {Summary: "Propose a hashtag channel", Description: "Body {kind: \"hashtag_channel\", subject}. subject is trimmed and gets a leading # when missing; at most 31 UTF-8 bytes including the #, no control or invisible characters (ZWJ allowed), not Public. 201 with the proposal {id, kind, subject, status, note, createdAt, decidedAt}. 400 invalid kind or name, 409 already pending, already approved or rejected, or already decrypted on this instance (a name in config.json hashChannels or channelKeys, case-sensitive), 429 when the caller created userManagement.channelProposals.perUserPerDay proposals in 24 hours or maxPending proposals wait for review. Registered only when userManagement.channelProposals.enabled.", Tag: "users", Session: true},
		"GET /api/account/proposals":                           {Summary: "List own proposals", Description: "The caller's proposals, newest first: [{id, kind, subject, status, note, createdAt, decidedAt}]. note is the reviewer's reason.", Tag: "users", Session: true},
		"GET /api/admin/proposals":                             {Summary: "List proposals (admin)", Description: "Newest first, at most 500: the proposal fields plus proposer and reviewer ({id, displayName, email}, or null once the account is deleted). 400 on an invalid filter.", Tag: "users", Session: true, QueryParams: []paramMeta{{Name: "status", Description: "pending | approved | rejected | revoked", Type: "string"}, {Name: "kind", Description: "hashtag_channel", Type: "string"}}},
		"POST /api/admin/proposals/{id}/approve":               {Summary: "Approve a proposal (admin)", Description: "Body {note} (at most 500 characters). Pending only (409 otherwise). The ingestor decrypts the channel from its next refresh (at most a minute) and /api/channels lists it in approvedChannels. 409 when userManagement.channelProposals.maxApproved channels are approved.", Tag: "users", Session: true},
		"POST /api/admin/proposals/{id}/reject":                {Summary: "Reject a proposal (admin)", Description: "Body {note}. Pending only (409 otherwise). The name cannot be proposed again until the row is pruned, 90 days after the decision.", Tag: "users", Session: true},
		"POST /api/admin/proposals/{id}/revoke":                {Summary: "Revoke an approved proposal (admin)", Description: "Body {note}. Approved only (409 otherwise). The ingestor stops decrypting the channel from its next refresh unless the channel is configured; stored messages stay. The name can be proposed again.", Tag: "users", Session: true},
		"POST /api/mail/brevo/webhook":                         {Summary: "Brevo delivery-event webhook", Description: "Authenticated with Authorization: Bearer <userManagement.mail.webhookSecret>. Registered only when mail.provider is brevo and the secret is set.", Tag: "users"},
		"POST /api/mqtt-hook/emqx/authn":                       {Summary: "EMQX authentication hook", Description: "Body {username, password, clientid}; answers {result: allow|deny|ignore}. ignore for usernames that are not a managed observer login, so the broker falls through to its own users. Authenticated with the X-CoreScope-Hook-Secret header (401 otherwise). Registered only when userManagement.observerLogins.enabled.", Tag: "users"},
		"POST /api/mqtt-hook/emqx/authz":                       {Summary: "EMQX authorization hook", Description: "Body {username, topic, action}, action publish or subscribe; answers {result: allow|deny|ignore}. A managed login may publish only to meshcore/<iata>/<pubkey>/<type> for a pubkey it owns; an unbound pubkey is bound to the login on first publish. Everything else is denied for managed logins and ignored for other usernames. Authenticated with the X-CoreScope-Hook-Secret header (401 otherwise). Registered only when userManagement.observerLogins.enabled.", Tag: "users"},
		"POST /api/mail/postal/webhook":                        {Summary: "Postal message-event webhook", Description: "Authenticated with HTTP Basic auth whose password is userManagement.mail.webhookSecret (put it in the webhook URL: https://postal:<secret>@host/api/mail/postal/webhook). Registered only when mail.provider is postal and the secret is set.", Tag: "users"},

		// Repeater claim requests (userManagement.repeaterClaimApproval)
		"POST /api/repeaters/{pubkey}/claim-requests/{userId}/approve": {Summary: "Approve a request to join a repeater's claimers", Description: "A browser session (with the CSRF header) or a device token with repeater:claim (audit detail via=device). No body. Allowed for an admin, or an active claimer of the repeater unless userManagement.repeaterClaimApproval is admin. The requester becomes a claimer. An admin can also approve a declined request, overruling the decline. 200 the repeater info as the caller sees it. Writes a repeater.claim.approve audit row with actor = the caller, target = the requester and detail {pubkey}. 400 malformed pubkey or user id; 401 not logged in; 403 not allowed or CSRF failure; 404 no pending request from that user (for an admin: no pending or declined one), or the requester is no longer active; 429 rate limited.", Tag: "users", Session: true},
		"POST /api/repeaters/{pubkey}/claim-requests/{userId}/decline": {Summary: "Decline a request to join a repeater's claimers", Description: "A browser session (with the CSRF header) or a device token with repeater:claim (audit detail via=device). No body. Same permission as approve. The request is kept as declined, and the requester can ask again for this repeater after 7 days. 200 the repeater info as the caller sees it. Writes a repeater.claim.decline audit row with actor = the caller, target = the requester and detail {pubkey}. 400 malformed pubkey or user id; 401 not logged in; 403 not allowed or CSRF failure; 404 no pending request from that user; 429 rate limited.", Tag: "users", Session: true},
		"GET /api/admin/repeater-claim-requests":                       {Summary: "Pending requests to join repeater claimers (admin)", Description: "Browser session only; device tokens answer 403. {requests: [{pubkey, userId, displayName, requestedAt}]}: every pending request of an active user, oldest first, at most 500. 401 not logged in; 403 not an admin.", Tag: "users", Session: true},

		// Node notifications (user management, part E)
		"GET /api/account/notifications":                             {Summary: "Get own notification settings", Description: "Returns {enabled, events, availableEvents, externalLabel, watches: [{pubkey, name, known, createdAt}], limits: {maxWatches, perUserPerDay, mailsLast24h}}. node.external and externalLabel appear only when notifications.externalAlerts is configured. A configured push relay adds pushRelay: {relayOrigin, analyzerId, contractVersion, platforms}. A configured Pushover adds pushover: {subscribe?, configured, enabled, keyHint?, validatedAt?}; subscribe is true when Connect Pushover is offered. enabled controls email delivery. Creates the default settings (on, node.offline and node.battery) on first use. known is false once the node left the analyzer database. Registered only when userManagement.notifications.enabled.", Tag: "users", Session: true},
		"PUT /api/account/notifications":                             {Summary: "Change own notification settings", Description: "Body {enabled, events}. events from node.offline, node.battery, node.external (when externalAlerts is configured) and, for admins, foreign.new and observer.offline; for everyone observer.offline.own (mails about the observers bound to the caller's own MQTT login, offered when userManagement.observerLogins is enabled). Answers the GET body. 400 unknown event type or node.external without externalAlerts, 403 an admin event chosen by a non-admin. Events left out lose their stored state, so choosing them again starts without a mail.", Tag: "users", Session: true},
		"PUT /api/account/notifications/devices/{installationID}":    {Summary: "Link or renew a push device", Description: "Body {proof}, issued by the configured relay for this installation and analyzer. Requires an active account and CSRF. Returns 200 {subscription_id, status, expires_at}. Replay the same proof after an ambiguous failure. 409 for a binding conflict or device limit, 410 for an expired proof, 429 for relay throttling, and 503 for temporary unavailability. Registered when a push relay is configured.", Tag: "users", Session: true},
		"DELETE /api/account/notifications/devices/{installationID}": {Summary: "Stop push on a device", Description: "Disables only the caller's binding for this installation and queues relay revocation. Requires an active account and CSRF. Returns 204, including when the caller has no binding. Registered when a push relay is configured.", Tag: "users", Session: true},
		"PUT /api/account/notifications/pushover":                    {Summary: "Save a Pushover user key, or turn Pushover on or off", Description: "Body {userKey?, enabled?}. A new userKey is checked with Pushover, saved and turned on; 400 for a malformed or unknown key, 502 when Pushover is unreachable, 429 above 10 key checks and tests per hour. enabled alone turns a saved key on or off (409 without one). Returns the notification state. Requires an active account and CSRF. Registered only when notifications.pushover is configured.", Tag: "users", Session: true},
		"DELETE /api/account/notifications/pushover":                 {Summary: "Remove the Pushover user key", Description: "Removes the key and queued messages. Returns the notification state. Requires CSRF. Registered only when notifications.pushover is configured.", Tag: "users", Session: true},
		"POST /api/account/notifications/pushover/test":              {Summary: "Send a Pushover test message", Description: "Sends one message to the saved key now; 204 when Pushover accepted it, 409 without a key that is on, 400 when Pushover rejects the key (then turned off), 429 after notifications.perUserPerDay Pushover messages to the caller in 24 hours, 503 at the monthly cap. Counts toward the cap and the caller's daily limit. Requires CSRF. Registered only when notifications.pushover is configured.", Tag: "users", Session: true},
		"POST /api/account/notifications/pushover/subscribe":         {Summary: "Start Connect Pushover", Description: "Returns {url}: the pushover.net subscription page, with return links carrying a one-time token for the caller, valid 15 minutes. Requires CSRF. Registered only when notifications.pushover.subscriptionCode is set.", Tag: "users", Session: true},
		"GET /api/account/notifications/pushover/subscribed/{token}": {Summary: "Return from a Pushover subscription", Description: "pushover.net sends the browser here with pushover_user_key. Needs the session of the user who started, and that user's unused token; checks the key with Pushover, saves it, and redirects (303) to #/account?section=notifications&pushover=connected, or pushover=expired, busy or failed. Without a session it redirects to #/account/login?pushover=signin. busy (key checks rate-limited) leaves the token unused, so the same link works again within its 15 minutes. An empty key with pushover_unsubscribed=1 removes the saved key if it equals pushover_unsubscribed_user_key, then pushover=disconnected.", Tag: "users", QueryParams: []paramMeta{{Name: "pushover_user_key", Type: "string"}}},
		"GET /api/account/notifications/pushover/subscribe-failed":   {Summary: "Return from a cancelled Pushover subscription", Description: "Redirects (303) to #/account?section=notifications&pushover=cancelled.", Tag: "users"},
		"PUT /api/account/notifications/watches/{pubkey}":            {Summary: "Watch a node", Description: "Answers the GET body. 400 when pubkey is not 64 hex characters, 404 when the node is not in the analyzer database, 409 when userManagement.notifications.maxWatchesPerUser nodes are watched. Watching a watched node is 200.", Tag: "users", Session: true},
		"DELETE /api/account/notifications/watches/{pubkey}":         {Summary: "Stop watching a node", Description: "Answers the GET body; removing a node that is not watched is 200. 400 when pubkey is not 64 hex characters.", Tag: "users", Session: true},
		"POST /api/account/notifications/watch-my-nodes":             {Summary: "Watch the synced My nodes", Description: "Copies the pubkeys of the caller's synced meshcore-my-nodes setting into the watch list, up to the limit. Answers {added, already, skipped, account}; skipped counts malformed keys, nodes not in the analyzer database and nodes over the limit; account is the GET body.", Tag: "users", Session: true},
		"GET /api/notifications/unsubscribe":                         {Summary: "Unsubscribe link (redirect)", Description: "303 to <publicBaseUrl>/#/account/unsubscribe?token=, the confirm view. Changes nothing, so link scanners cannot unsubscribe anyone.", Tag: "users", QueryParams: []paramMeta{{Name: "token", Description: "The unsubscribe token from the mail", Type: "string"}}},
		"POST /api/notifications/unsubscribe":                        {Summary: "Turn notification mails off", Description: "No session and no Origin check: the confirm button and the mail provider's List-Unsubscribe-Post one-click both land here. 200 {ok, message}, also when already off; 410 for an unknown token. The token can do nothing else.", Tag: "users", QueryParams: []paramMeta{{Name: "token", Description: "The unsubscribe token from the mail", Type: "string"}}},

		// Packets
		"GET /api/packets": {Summary: "List packets", Description: "Returns decoded packets with filtering, sorting, and pagination.", Tag: "packets",
			QueryParams: []paramMeta{
				{Name: "limit", Description: "Maximum transmissions per page. Defaults to 50 for omitted, invalid or non-positive values. Positive values are capped by listLimits.packetsMax (10000 by default).", Type: "integer"},
				{Name: "offset", Description: "Pagination offset. Defaults to 0 when omitted or invalid; use a non-negative integer.", Type: "integer"},
				{Name: "order", Description: "Sort by ingest ID: asc selects ascending; any other value selects descending. Defaults to desc. Ignored when groupByHash=true.", Type: "string"},
				{Name: "type", Description: "Filter by numeric payload_type value.", Type: "integer"},
				{Name: "route", Description: "Filter by numeric route_type value.", Type: "integer"},
				{Name: "observer", Description: "Comma-separated observer IDs; matches transmissions heard by any listed observer. Whitespace around IDs is trimmed.", Type: "string"},
				{Name: "excludeTx", Description: "Set exactly true to require an observation whose direction is not tx, from one of the selected observer IDs when observer is set, otherwise from any observer. Missing/empty directions remain eligible. Filters transmission membership only; displayed direction and signal values still come from the representative observation. Defaults to false; ignored in multi-node mode.", Type: "boolean"},
				{Name: "radio", Description: "Only packets some observer heard on this radio setting, \"MHz,kHz,SF,CR\" (e.g. 869.618,62.5,8,8). Resolved from each observer's radio history at the time of the observation (#1869); every observation and packet (grouped rows: their header observation) carries the resolved value as radio. Combined with observer, only those observers' observations count. Served from the in-memory window only: a since/until before it does not fall back to SQL for a radio query.", Type: "string"},
				{Name: "hash", Description: "Exact transmission hash, with input lowercased before matching. This is not a prefix search.", Type: "string"},
				{Name: "since", Description: "Lower time bound; RFC3339 recommended. In-memory lists require first_seen > since; SQL uses observations >= since for RFC3339 values, otherwise first_seen > since. Multi-node mode uses first_seen >= since. Omit for no lower bound.", Type: "string"},
				{Name: "until", Description: "Upper time bound; RFC3339 recommended. In-memory lists require first_seen < until; SQL uses observations <= until for RFC3339 values, otherwise first_seen < until. Multi-node mode uses first_seen <= until. Omit for no upper bound.", Type: "string"},
				{Name: "region", Description: "Comma-separated IATA codes of the receiving observers. Blank or All means no filter.", Type: "string"},
				{Name: "node", Description: "Filter by node public key or exact name. SQL fallback matches the originating node; cached results can also include indexed relay involvement.", Type: "string"},
				{Name: "nodes", Description: "Comma-separated node public keys or exact names, up to 50 non-empty entries after trimming whitespace. Selects multi-node mode: only limit, offset, order, since and until also apply; other packet filters and modes are ignored. More than 50 entries returns 400.", Type: "string"},
				{Name: "channel", Description: "Exact channel identifier: a decoded channel name (for example #test) or enc_<HEX> for an encrypted channel hash.", Type: "string"},
				{Name: "area", Description: "Configured area key, filtering cached packets by the decoded originator's GPS position. An area with no located nodes gives an empty result. The filter is ignored for unknown areas and SQL queries.", Type: "string"},
				{Name: "expand", Description: "Set to observations to include observation details in in-memory, ungrouped results. Otherwise omitted; ignored in SQL queries, multi-node mode and grouped results.", Type: "string"},
				{Name: "groupByHash", Description: "Set exactly true to return one summary per transmission hash, ordered by latest observation descending; order and expand are ignored. Defaults to false.", Type: "boolean"},
			}},
		"GET /api/packets/{id}":          {Summary: "Get packet detail", Tag: "packets"},
		"GET /api/packets/timestamps":    {Summary: "Get packet timestamp ranges", Tag: "packets"},
		"POST /api/packets/observations": {Summary: "Batch submit observations", Description: "Submit multiple observer sightings for existing packets.", Tag: "packets"},

		// Decode
		"POST /api/decode": {Summary: "Decode a raw packet", Description: "Decodes a hex-encoded packet without storing it.", Tag: "packets"},

		// Nodes
		"GET /api/nodes": {Summary: "List nodes", Description: "Returns all known mesh nodes with status and metadata. Repeater/room rows carry the issue #672 usefulness metrics (traffic_share_score, bridge_score, coverage_score, redundancy_score), the composite usefulness_score + usefulness_grade, and relay-activity counters. See the Node schema.", Tag: "nodes",
			Response: schemaRef("NodeListResponse"),
			QueryParams: []paramMeta{
				{Name: "role", Description: "Filter by node role", Type: "string"},
				{Name: "status", Description: "Filter by status (active/stale/offline)", Type: "string"},
			}},
		"GET /api/nodes/resolve": {
			Summary: "Resolve a node prefix", Tag: "nodes", Response: schemaRef("NodeResolveResponse"),
			Description: "Resolves against nodes and eligible client_node_names entries (reported nodes heard directly), counting distinct public keys across both sources. A unique visible match includes pubkey and a non-empty name when available. No match, or a unique blacklisted or hidden-name match, returns only prefix and ambiguous=false. Multiple candidates return ambiguous=true without pubkey/name. Errors use text/plain: 400 (prefix must be hex / prefix must be at least 4 hex chars), 503 (unavailable database), or 500 (query failed).",
			QueryParams: []paramMeta{{Name: "prefix", Type: "string", Required: true, Description: "Hex prefix or full public key, 4 to 64 characters after trimming whitespace and lowercasing. Odd lengths are accepted. Missing, empty, non-hex, shorter or longer values return 400."}},
		},
		"GET /api/nodes/{pubkey}/battery": {
			Summary: "Get node battery history", Tag: "nodes", Response: schemaRef("NodeBatteryResponse"),
			Description: "Battery voltage history from observer_metrics for the exact stored pubkey. The node lookup does not normalize case or validate hex; unknown keys return 404. Observer IDs are matched in lowercase or uppercase. Samples with non-null battery_mv in the lookback window are sorted oldest first. With no samples, samples is [], latest_mv and latest_ts are null, and status is unknown. Errors use application/json objects with an error string: 404 (node not found), or 500 for node/history database query failures.",
			QueryParams: []paramMeta{{Name: "days", Type: "integer", Description: "Lookback in whole days, 1 through 365. Defaults to 7 when omitted, invalid, non-positive or above 365; values are not clamped."}},
		},
		"GET /api/nodes/search": {Summary: "Search nodes", Description: "Search nodes by name or public key prefix.", Tag: "nodes", QueryParams: []paramMeta{{Name: "q", Description: "Search query", Type: "string", Required: true}, {Name: "exact", Description: "1: only nodes whose name equals q (ASCII case-insensitive)", Type: "string"}}},
		"GET /api/nodes/neighbor-rank": {Summary: "Neighbour-count leaderboard", Tag: "nodes", Response: schemaRef("NeighborRankResponse"),
			Description: "Nodes ranked by distinct neighbor_edges count (the ingestor deletes an edge that was not seen for neighborEdgesMaxAgeDays, default 5), the same rank the Reach page's Rank card shows. Population: nodes with a nodes row and at least one edge that are visible (not blacklisted, name not hidden, inside geo_filter); only edges whose both ends are 64-hex pubkeys count. Ties share a rank (1, 1, 3). q and role narrow the list but never renumber it. This is a neighbour count, not radio quality. 503 when the degree snapshot is unavailable; 400 for a bad parameter.",
			QueryParams: []paramMeta{
				{Name: "q", Type: "string", Description: "Case-insensitive name substring or pubkey prefix, max 64 characters."},
				{Name: "role", Type: "string", Description: "One of repeater, room, companion, sensor."},
				{Name: "offset", Type: "integer", Description: "Entries to skip, 0 through 1000000. Default 0."},
				{Name: "limit", Type: "integer", Description: "Page size, 1 through 200. Default 50."},
				{Name: "focus", Type: "string", Description: "64-hex pubkey (case-insensitive); anything else is 400. When that node is in the filtered list, offset is ignored and the limit-aligned page containing it is returned. Otherwise offset applies."},
			}},
		"GET /api/nodes/reported":           {Summary: "Repeaters known only from their reported name", Description: "Repeaters that told a mobile companion their own name (client_node_names, ANON_REQ_TYPE_OWNER) have no row in nodes or inactive_nodes, and were heard directly at least once (a discover or advert reception). 404 when clientRxCoverage is disabled. Each carries its reception counts and, when companions heard it directly from at least `method.min_spots` spots at least `method.min_spread_m` apart, an `estimate`: a SNR-weighted centroid of those spots with `radius_m` (never below `method.min_radius_m`). The estimate is where companions stood, weighted, not a measured position. Cached for 5 minutes.", Tag: "nodes"},
		"GET /api/nodes/bulk-health":        {Summary: "Bulk node health", Description: "Returns health status for all nodes in one call.", Tag: "nodes"},
		"GET /api/nodes/network-status":     {Summary: "Network status summary", Description: "Returns counts of active, stale, and offline nodes.", Tag: "nodes"},
		"GET /api/nodes/{pubkey}":           {Summary: "Get node detail", Description: "Returns full detail for a single node by public key. For repeater/room nodes this includes the issue #672 usefulness axes + composite score/grade (see the Node schema).", Tag: "nodes", Response: schemaRef("NodeDetailResponse")},
		"GET /api/nodes/{pubkey}/health":    {Summary: "Get node health", Description: "Each stored transmission involving this node contributes its longest observed nonempty path. stats.pathHops contains the median and nearest-rank p90 of these lengths in hops. With no samples, pathHops is omitted and the rounded stats.avgHops is zero.", Tag: "nodes"},
		"GET /api/nodes/{pubkey}/paths":     {Summary: "Get node routing paths", Tag: "nodes"},
		"GET /api/nodes/{pubkey}/analytics": {Summary: "Get node analytics", Description: "Per-node packet counts, timing, and RF stats.", Tag: "nodes"},
		"GET /api/nodes/{pubkey}/hop_analytics": {Summary: "Get node hop counts", Description: "One entry per flood packet the node forwarded in the window, with the hop count its flood.max check saw (the node's zero-based index in the path) and tags (flood, scoped or unscoped, advert). The scan uses RX and TX paths that match their flood frames. Legacy receptions without a frame use the stored path. DIRECT paths are excluded even when they share a flood's packet hash. A packet counts when the node's prefix appears at a single index across these paths, belongs to no other known relay or relay retired in the last 14 days, and meets pathTrust.minHashBytesForMapping. Other packets carrying this node's prefix are counted in `ambiguous`.", Tag: "nodes",
			QueryParams: []paramMeta{
				{Name: "days", Description: "Lookback window in days (default 7, clamped 1-365)", Type: "integer"},
			}},
		"GET /api/nodes/{pubkey}/reach": {Summary: "Get observed node reach", Description: "Directional links and direct observers for a 64-character hex public key. The report uses up to 200,000 matching receptions and excludes TX reports. Check window.truncated for partial results. Hops count when they certainly name one relay (pathTrust applies). Neighbor degree and rank use every edge in the neighbour graph, whatever the window. Returns 400 for a malformed key, 404 for an unknown or hidden node, 429 with Retry-After when a cold report must be retried, or 500 when report computation fails.", Tag: "nodes",
			QueryParams: []paramMeta{{Name: "days", Type: "integer", Description: "Lookback in days. Missing or non-integer values use 7. Parsed integers are clamped to 1–30."}}, Response: schemaRef("NodeReachResponse")},
		"GET /api/nodes/{pubkey}/neighbors": {Summary: "Get node neighbors", Description: "Returns the queried node's first-hop neighbors with affinity scores and observation metadata (count, SNR, distance, observers). Ambiguous edges carry candidate pubkeys: no candidate is picked. An edge over 100 km counts only with a 3-byte path hash or a direct reception.", Tag: "nodes", Response: schemaRef("NodeNeighborsResponse")},

		"GET /api/nodes/clock-skew": {Summary: "Fleet clock-skew summaries", Description: "Returns an array of clock-skew summaries for nodes with available data, enriched with nodeName/nodeRole when known. Fleet rows omit samples, recentHashEvidence and calibrationSummary; use the single-node endpoint for that detail. Returns an empty array when no store or no clock-skew data is available.", Tag: "nodes", Response: schemaRef("FleetClockSkewResponse"),
			QueryParams: []paramMeta{{Name: "area", Description: "Configured area key. Omit for the unfiltered fleet. An area with no located nodes gives an empty list; an unknown key leaves the fleet unfiltered.", Type: "string"}}},
		"GET /api/nodes/{pubkey}/clock-skew": {Summary: "Get node clock skew", Description: "Returns clock-skew statistics and available sample/calibration evidence for the path pubkey. Returns 404 when the packet store is unavailable or the node has no clock-skew data.", Tag: "nodes"},

		"GET /api/rf-noise": {Summary: "RF noise-floor hex grid", Description: "GeoJSON hex cells of the LoRa noise floor measured by mobile clients along their tracks, from client_rf_samples. Lower (more negative) dBm is quieter, the opposite direction to the SNR-coloured coverage layer. Stationary samples are excluded: a parked companion logs hundreds of samples at one point and would otherwise define the cell. Gated on clientRfSamples.", Tag: "coverage",
			QueryParams: []paramMeta{
				{Name: "bbox", Description: "Bounding box as minLat,minLon,maxLat,maxLon", Type: "string", Required: true},
				{Name: "z", Description: "Leaflet zoom level; sets the hex resolution", Type: "integer"},
				{Name: "days", Description: "Look-back window in days (1-30, default 7)", Type: "integer"},
				{Name: "rx", Description: "Only this companion's samples", Type: "string"},
				{Name: "mine", Description: "1 = only samples of companions linked to the logged-in user (browser session; 401 without one)", Type: "string"},
			}},
		"GET /api/rx-coverage": {Summary: "Mobile RX coverage hex grid", Description: "GeoJSON hex cells where mobile clients directly heard nodes (client_receptions): count, best SNR and the nodes heard per cell. With gaps=1 the payload also carries a `gaps` member: cells a companion drove through (moving client_rf_samples) with no reception in the same window, each with its sample count, plus `gaps_truncated` when capped. Gaps are only returned without a node filter and with clientRfSamples on; they mean nothing was received in this period, not that there is no coverage. Gated on clientRxCoverage.", Tag: "coverage",
			QueryParams: []paramMeta{
				{Name: "bbox", Description: "Bounding box as minLat,minLon,maxLat,maxLon", Type: "string", Required: true},
				{Name: "z", Description: "Leaflet zoom level; sets the hex resolution", Type: "integer"},
				{Name: "days", Description: "Look-back window in days (1-30, default 7)", Type: "integer"},
				{Name: "node", Description: "Only receptions of this node (pubkey or 2-3 byte prefix); disables gaps", Type: "string"},
				{Name: "rx", Description: "Only this companion's receptions (and, with gaps=1, its own track)", Type: "string"},
				{Name: "gaps", Description: "1 = add cells driven through with nothing received", Type: "string"},
			}},
		"GET /api/nodes/{pubkey}/rx-coverage": {
			Summary: "Get mobile RX coverage for one node", Tag: "coverage", Response: schemaRef("NodeRxCoverageResponse"),
			Description: "GeoJSON hex cells show where mobile clients heard the node identified by the 64-character hex public key. " +
				"The server matches the full key and its 8-byte prefix. Shorter path prefixes count only when they uniquely identify the node under the path trust rules. " +
				"The bbox limits the cells. The node-wide mobile_receptions and mobile_clients totals cover the same time window across all locations. " +
				"Errors use text/plain. HTTP 400 indicates a malformed key or a missing or invalid bbox. HTTP 404 means clientRxCoverage is disabled or the node is hidden or blacklisted. " +
				"HTTP 503 means the database is unavailable. HTTP 500 indicates a failed coverage query.",
			QueryParams: []paramMeta{
				{Name: "bbox", Type: "string", Required: true, Description: "Bounding box as minLat,minLon,maxLat,maxLon. With location privacy enabled, the bounds apply to privacy cell centres."},
				{Name: "days", Type: "integer", Description: "Positive lookback windows are capped at 30 days. Missing, non-integer, zero or negative values select all retained history."},
				{Name: "z", Type: "integer", Description: "Leaflet zoom sets the hex resolution. The server clamps it to the range 3 to 18. Missing or non-integer values use 3. Location privacy can further limit resolution."},
			}},
		"GET /api/rx-leaderboard": {
			Summary: "Rank mobile observers by RX coverage", Tag: "coverage", Response: schemaRef("RxLeaderboardResponse"),
			Description: "Rankings use at most the 500,000 most recent receptions in the window, so results can be partial. The server omits entries on the observer blacklist before applying the limit. " +
				"Errors use text/plain. The server returns 404 when clientRxCoverage is disabled, 503 when the database is unavailable and 500 when the query fails.",
			QueryParams: []paramMeta{
				{Name: "days", Type: "integer", Description: "Lookback in days. Missing or non-integer values use 7. Parsed integers are clamped to 1–30."},
				{Name: "limit", Type: "integer", Description: "Maximum observers to return (1–100). Missing, non-integer or out-of-range values use 20."},
			}},
		"GET /api/scope-audit": {Summary: "Network-wide scope audit", Description: "For every repeater that has answered a declared-regions request: the regions it declares, which of those it has NOT been observed forwarding in the window, which scopes it forwards without declaring, and whether it forwards unscoped floods while omitting the '*' wildcard. '*' is never listed as a region — it governs unscoped floods, not a scope. Repeaters never successfully asked are absent rather than shown as declaring nothing. Rows with missing regions sort first; a short window is weak evidence, since a quiet region simply has no traffic.", Tag: "analytics",
			QueryParams: []paramMeta{
				{Name: "window", Description: "Time window: 1h, 24h, or 7d (default 24h)", Type: "string"},
				{Name: "mode", Description: "declared (default) or transport", Type: "string"},
				{Name: "scope", Description: "mode=transport only: region scope to split the fleet by", Type: "string"},
				{Name: "region", Description: "Observer IATA codes, comma-separated: count only forwarding heard by observers there. All means no filter", Type: "string"},
			}},

		// Analytics
		"GET /api/scope-stats": {
			Summary: "Get transmission counts by scope", Tag: "analytics", Response: schemaRef("ScopeStatsResponse"),
			Description: "Counts transmissions by first-seen time across all regions. Results are cached for 30 seconds per window. If no transmissions were first seen during the selected period, the response contains zero counts and empty arrays. An invalid window returns 400. Database errors, including a missing scope_name migration, return 500.",
			QueryParams: []paramMeta{{Name: "window", Type: "string", Enum: []string{"1h", "24h", "7d"}, Default: "24h", AllowEmptyValue: true, Description: "Lookback duration. An omitted or empty value selects 24h."}},
			JSONErrors:  map[string]string{"400": "window must be 1h, 24h, or 7d", "500": "internal error"},
		},
		"GET /api/analytics/roles": {Summary: "Node roles and clock-skew statistics", Description: "Groups this instance's cached node roster by role. Query parameters do not filter the result. Results may lag newly loaded data. An unavailable store or empty roster returns totalNodes: 0 and roles: []. Responses use Cache-Control: no-store.", Tag: "analytics", Response: schemaRef("RoleAnalyticsResponse")},
		"GET /api/analytics/rf":    {Summary: "RF analytics", Description: "SNR/RSSI distributions and statistics.", Tag: "analytics"},
		"GET /api/analytics/relay-airtime-share": {
			Summary: "Estimated relay airtime by payload type", Tag: "analytics", Response: schemaRef("RelayAirtimeShareResponse"),
			Description: "Compares packet counts with estimated relay airtime. Filters packets by first-seen time, then counts each nonempty hash once. ADVERT rows split by routing evidence, which can include observations outside the window. If the packet store is unavailable, returns empty rows and zero totals without a preset.",
			QueryParams: []paramMeta{
				{Name: "window", Type: "string", Description: "Look back 1h, 24h (1d), 3d, 7d (1w) or 30d. An omitted or unrecognized value selects all retained data. A nonempty from or to overrides window even if invalid."},
				{Name: "from", Type: "string", Description: "Inclusive RFC3339 start time. Fractional seconds are truncated, so the range starts at the beginning of that second. An omitted or invalid value leaves the absolute range open at the start."},
				{Name: "to", Type: "string", Description: "Inclusive RFC3339 end time. Fractional seconds are truncated, so packets later in that second are excluded. An omitted or invalid value leaves the absolute range open at the end."},
			},
		},
		"GET /api/analytics/observer-comparison": {
			Summary: "Compare receivers with a reference observer", Tag: "analytics",
			Description: "Distinct received transmissions during the last 24 hours. Regions share a reference snapshot for up to 30 seconds. Cold comparisons and Reach reports share two scan slots and eight queue places. A full queue or a three-second wait without a slot returns HTTP 429 with Retry-After. Shared counts include transmissions with missing SNR. snrDelta is the mean peer minus reference SNR in dB over snrPairs shared transmissions with both measurements, averaging each receiver's repeated receptions first. Returns an empty peers array when only the reference is visible.",
			QueryParams: []paramMeta{{Name: "ref", Type: "string", Required: true, Description: "Reference observer ID."}, {Name: "region", Type: "string", Description: "Optional comma-separated IATA codes for peers. The reference is independent of this filter."}},
			Response:    schemaRef("ObserverComparisonResponse"),
		},
		"GET /api/analytics/topology":        {Summary: "Network topology", Description: "Hop-count distribution and route analysis.", Tag: "analytics"},
		"GET /api/analytics/channels":        {Summary: "Channel analytics", Description: "Message counts and activity per channel.", Tag: "analytics"},
		"GET /api/analytics/distance":        {Summary: "Distance analytics", Description: "Lengths of the links between consecutive nodes in flood paths whose hops are all certain. Takes region and area.", Tag: "analytics"},
		"GET /api/analytics/hash-sizes":      {Summary: "Hash size analysis", Description: "Distribution of hash prefix sizes across the network. window (or from/to) limits total, distribution, hourly and topHops; multiByteNodes and distributionByRepeaters always cover all retained data.", Tag: "analytics"},
		"GET /api/analytics/hash-collisions": {Summary: "Hash collision detection", Description: "Identifies nodes sharing hash prefixes.", Tag: "analytics"},
		"GET /api/analytics/subpaths":        {Summary: "Subpath analysis", Description: "The most travelled runs of relays in flood paths whose hops are all certain. Takes region and window (or from/to).", Tag: "analytics"},
		"GET /api/analytics/subpaths-bulk":   {Summary: "Bulk subpath analysis", Description: "Several length ranges of /api/analytics/subpaths in one scan: groups=min-max:limit,... Takes region and window (or from/to).", Tag: "analytics"},
		"GET /api/analytics/subpath-detail":  {Summary: "Subpath detail", Description: "Statistics of one route (hops, comma-separated prefixes) over the paths /api/analytics/subpaths counts for the same region and window (or from/to).", Tag: "analytics"},
		"GET /api/analytics/neighbor-graph":  {Summary: "Neighbor graph", Description: "Full neighbor affinity graph for visualization. Edges that a shared path hash cannot name stay ambiguous. stats.unproven_far_edges counts the edges over 100 km left out because no 3-byte path hash or direct reception proves them.", Tag: "analytics"},
		"GET /api/analytics/retransmissions": {Summary: "Retransmission pressure over time", Description: "Collision-pressure proxy (#1699): per time bucket, the average number of distinct repeaters in the union of all observed paths of each flood event (route types 0/1, TRACE excluded). A transmission's observations are split into flood events at gaps of more than 5 minutes; each event is bucketed by its first observation, and events before the store retention floor are left out. Hop prefixes are not resolved: a prefix counts once per event, so colliding 1-byte prefixes make this a lower bound. Only repeaters some observer heard are counted, so the value also follows observer coverage; each bucket carries its observer count.", Tag: "analytics",
			QueryParams: []paramMeta{
				{Name: "region", Description: "Comma-separated IATA codes; only observations from observers in the region are counted. A region without observers gives an empty result", Type: "string"},
				{Name: "window", Description: "Relative window: 1h, 24h, 3d, 7d or 30d", Type: "string"},
				{Name: "from", Description: "Absolute window start (RFC3339)", Type: "string"},
				{Name: "to", Description: "Absolute window end (RFC3339)", Type: "string"},
				{Name: "bucket", Description: "Bucket size: 5m, 15m, 1h, 6h or 1d (default 1h)", Type: "string"},
			}},

		// Channels
		"GET /api/channels":                 {Summary: "List channels", Description: "Returns known mesh channels with message counts. With userManagement.channelProposals.enabled the response also carries approvedChannels: the approved hashtag channel names, oldest approval first, at most maxApproved, listed also before they have traffic.", Tag: "channels"},
		"GET /api/channels/{hash}/messages": {Summary: "Get channel messages", Description: "Returns messages for a specific channel.", Tag: "channels"},
		"GET /api/known-channels": {
			Summary: "Get the community channel catalogue", Tag: "channels", Response: schemaRef("KnownChannelsResponse"),
			Description: "Returns the cached community channel catalogue without waiting for an upstream fetch. Catalogue entries do not establish observed traffic or successful decryption. An unavailable cache (including disabled fetching) returns 200 with empty entries, an empty source and the zero fetchedAt timestamp. Failed refreshes retain the last successful snapshot. Result order is unspecified. Cache-Control: public, max-age=30 without a snapshot; public, max-age=300 with a snapshot, including an empty catalogue.",
			QueryParams: []paramMeta{{Name: "region", Type: "string", Description: "Single catalogue region label (not the IATA observer filter), matched by a case-insensitive comparison after trimming whitespace. Omitted or blank returns all entries. Unknown values return an empty entries array; comma-separated values are not expanded."}},
		},

		// Observers
		"GET /api/observers":                 {Summary: "List observers", Description: "Returns all known packet observers/gateways. neighbors_report_at (when the latest /neighbors report arrived) and neighbors_count (how many neighbors it named) are present for observers that ever sent one (#2270).", Tag: "observers"},
		"GET /api/observers/clock-skew":      {Summary: "Observer clock calibrations", Description: "Returns an array of observer clock calibrations: observerID, offsetSec (seconds; positive means the observer clock is ahead) and samples (number of multi-observer packet samples used). Returns an empty array when the store or calibration data is unavailable.", Tag: "observers", Response: schemaRef("ObserverClockSkewResponse")},
		"GET /api/observers/{id}":            {Summary: "Get observer detail", Description: "radio_history lists every radio setting the observer reported, oldest first: {radio_id, radio, first_seen, last_seen}. radio_id is empty for the main radio and the node's own id for an entry of a multi-radio status radios map (#1869). neighbor_report is the latest /neighbors report (#2271): {received_at, reported_at, neighbor_count, queried_neighbors, self_scopes, self_default_scope, neighbors: [{pubkey, name, role, snr, heard_secs_ago, status, scopes}]}; name and role come from the node table when known. Absent when the observer never sent one.", Tag: "observers"},
		"GET /api/radios":                    {Summary: "Radio settings heard on", Description: "Every radio setting (canonical \"MHz,kHz,SF,CR\") some observer has listened on, with those observers and the span of time, for the radio filter of /api/packets (#1869).", Tag: "observers"},
		"GET /api/observers/{id}/metrics":    {Summary: "Get observer metrics", Description: "Packet rates, uptime, and performance metrics.", Tag: "observers"},
		"GET /api/observers/{id}/analytics":  {Summary: "Get observer analytics", Tag: "observers"},
		"GET /api/observers/metrics/summary": {Summary: "Observer metrics summary", Description: "Aggregate metrics across all observers within window (noise floor, battery, sparkline). Each row also carries tx_airtime_pct_1h / rx_airtime_pct_1h: the airtime share over the last hour regardless of window, null with under 30 minutes of samples since the last reboot or no sample in the last 15 minutes. duty_cycle_warn_pct is the configured warning threshold (dutyCycleWarnPct, default 10).", Tag: "observers", QueryParams: []paramMeta{{Name: "window", Description: "Lookback such as 1h, 24h, 7d (default 24h)", Type: "string"}, {Name: "region", Description: "Observer IATA codes, comma-separated. All means no filter", Type: "string"}}},

		// Misc
		"GET /api/resolve-hops":      {Summary: "Resolve hop path", Description: "Names the node of each hop hash prefix when that is certain: one relay has the prefix, no recently retired relay shares it, and it has at least pathTrust.minHashBytesForMapping bytes. Other hops have name null and list the relays that share the prefix in candidates.", Tag: "nodes", QueryParams: []paramMeta{{Name: "hops", Description: "Comma-separated hop hash prefixes", Type: "string", Required: true}}},
		"GET /api/traces/{hash}":     {Summary: "Get packet traces", Description: "Returns all observer sightings for a packet hash.", Tag: "packets"},
		"GET /api/planner/profile":   {Summary: "Terrain profiles for a multi-point LOS chain", Description: "Opt-in (config planner.enabled). pts is a flat comma list of 2-16 points near the mesh; legs[i] is pts[i] to pts[i+1] with distance_km and elev_m (SRTM terrain, ~90 m spacing) or error too_long|out_of_area|no_terrain. 202 + {state,progress,retry_after_s} while terrain loads: re-poll the same URL.", Tag: "map"},
		"GET /api/planner/relay":     {Summary: "Best relay site between two points", Description: "Opt-in (config planner.enabled). Direct A-B link plus ranked relay options among known repeaters and open terrain in the corridor, each with both legs' clearance and profiles. 202 while computing: re-poll the same URL.", Tag: "map"},
		"GET /api/planner/viewshed":  {Summary: "Theoretical reach of one candidate repeater site", Description: "Opt-in (config planner.enabled). For site=lat,lon (near a known node) at h metres (default planner.newAntennaM) within range km (one of the planner's ranges, default planner.defaultRangeKm): a grid of cells over bbox [s,w,n,e], row 0 north, row-major, base64 in cells, one byte per cell: low nibble the Users class 1-5 (handheld reach curve planner.userReach, lowered in deep terrain shadow), high nibble the Repeaters class 1-3 (blocked below -20% first-Fresnel clearance, slightly blocked -20% to 0%, line of sight 0% or more, for a receiver at rx metres, default planner.existingAntennaM), 0 for no data. links lists the known repeaters within range (rooms, stale repeaters and repeaters within 100 m of the site excluded), nearest first, with the site-to-repeater link at h and rx (no elev_m profile). truncated is true only when the 300-node cap may have dropped a repeater within range. 202 while computing: re-poll the same URL.", Tag: "map"},
		"GET /api/planner/coverage":  {Summary: "Repeater backbone plan for an area", Description: "Opt-in (config planner.enabled). For bbox s,w,n,e (each side at most config planner.maxAreaKm, 100 km by default, settable from 20 to 250; must contain known repeaters) suggests up to sites=N new repeater sites, greedily minimising backbone components, then single points of failure, then maximising repeaters reached. 202 while computing: re-poll the same URL.", Tag: "map"},
		"GET /api/ducting":           {Summary: "Tropospheric ducting forecast grid", Description: "Opt-in (config ducting.enabled; 404 otherwise). Per grid cell and forecast hour: duct class (0 no data, 1 normal, 2 super-refraction, 3 elevated duct, 4 surface-based duct), lowest trapped frequency in MHz, duct base and top in m above ground, strength x10, min dN/dh (g) and mean dN/dh over the lowest 1.5 km (n, N/km, the quantity the map is coloured by; over the available depth down to 1 km where the model's levels stop lower, 0 = no data), computed from Open-Meteo pressure-level forecasts. status is pending until the first refresh (or while no cells are known); a forecast is reported expired one hour after its last time. ok responses may be cached for 5 minutes.", Tag: "map"},
		"GET /api/elevation/profile": {Summary: "Terrain elevation along route legs", Description: "Opt-in (config los.enabled). Query pts is a flat comma list lat1,lon1,lat2,lon2,... of 2-16 points; legs[i] is pts[i] to pts[i+1] with distance_km (great-circle) and elev_m, terrain heights in metres evenly spaced along the great circle (about one per 90 m, 64-600, as /api/planner/profile samples a leg), or error too_long (leg over 300 km), unknown_point (endpoint is not a known node), too_many_tiles (the request would load more than 16 terrain tiles), upstream (a terrain tile could not be loaded; retry later) or no_terrain (no terrain data there). Terrain is the planner's SRTM tiles (config terrain block), held in memory; source names it for attribution. Every point must be a known node position. 202 with {state, progress, retry_after_s} while tiles download: re-poll the same URL. 404 when disabled, 400 on bad pts, 429 with Retry-After when the request would start more tile downloads than the client's per-IP allowance.", Tag: "map"},
		"GET /api/rf-params":         {Summary: "LoRa RF parameters per node", Description: "Opt-in (config rfParams.nodesUrl, issue #1268). Frequency, SF, bandwidth and coding rate the MeshCore map holds for the nodes this instance knows, keyed by lower-case pubkey, limited to adverts within rfParams.maxAgeDays (default 7). Also returns the named presets and fetched_at, the time of the last successful map fetch (null before the first one), and deviations: the nodes whose frequency, SF or bandwidth differs from a setting that more than half of the nodes within rfParams.compareRadiusKm (default 50) on the same band share, the node itself counted, with that majority and the counts. Frequencies within a quarter of the bandwidth count as the same channel. enabled is false when the feature is off.", Tag: "nodes"},
		"GET /api/iata-coords":       {Summary: "Get IATA airport coordinates", Description: "Returns lat/lon for known airport codes (used for observer positioning).", Tag: "config"},
		"GET /api/audio-lab/buckets": {Summary: "Audio lab frequency buckets", Description: "Returns frequency bucket data for audio analysis.", Tag: "analytics"},
	}
}

// openAPISchema is a typed OpenAPI schema object, for component schemas that
// would otherwise be nested untyped map literals (AGENTS.md).
type openAPISchema struct {
	Type                 string                   `json:"type"`
	Format               string                   `json:"format,omitempty"`
	Pattern              string                   `json:"pattern,omitempty"`
	Description          string                   `json:"description,omitempty"`
	Nullable             bool                     `json:"nullable,omitempty"`
	Enum                 []string                 `json:"enum,omitempty"`
	Default              string                   `json:"default,omitempty"`
	Items                *openAPISchema           `json:"items,omitempty"`
	MinItems             int                      `json:"minItems,omitempty"`
	MaxItems             int                      `json:"maxItems,omitempty"`
	Properties           map[string]openAPISchema `json:"properties,omitempty"`
	Required             []string                 `json:"required,omitempty"`
	AdditionalProperties *openAPISchema           `json:"additionalProperties,omitempty"`
}

type openAPIErrorResponse struct {
	Description string                              `json:"description"`
	Content     map[string]map[string]openAPISchema `json:"content"`
}

// schemaRef returns an OpenAPI $ref pointing at a named component schema.
func schemaRef(name string) map[string]interface{} {
	return map[string]interface{}{"$ref": "#/components/schemas/" + name}
}

// nodeRxCoverageSchema describes the per-node GeoJSON collection. Only the
// global coverage endpoint can include gaps and gaps_truncated.
func nodeRxCoverageSchema() openAPISchema {
	position := openAPISchema{
		Type: "array", MinItems: 2, MaxItems: 2, Description: "[longitude, latitude] in degrees.",
		Items: &openAPISchema{Type: "number", Format: "double"},
	}
	ring := openAPISchema{Type: "array", MinItems: 7, MaxItems: 7, Items: &position, Description: "Six vertices and the first vertex repeated to close the hexagon."}
	polygon := openAPISchema{
		Type: "object", Required: []string{"type", "coordinates"},
		Properties: map[string]openAPISchema{
			"type":        {Type: "string", Enum: []string{"Polygon"}},
			"coordinates": {Type: "array", MinItems: 1, MaxItems: 1, Items: &ring},
		},
	}
	node := openAPISchema{
		Type: "object", Required: []string{"prefix", "snr", "count"},
		Properties: map[string]openAPISchema{
			"prefix": {Type: "string", Description: "Heard key prefix or full public key."},
			"name":   {Type: "string", Description: "Resolved display name, omitted when unavailable."},
			"snr":    {Type: "number", Format: "double", Nullable: true, Description: "SNR of the latest reception, or null if it lacked an SNR reading."},
			"count":  {Type: "integer", Description: "Receptions attributed to this entry in the cell."},
		},
	}
	cell := openAPISchema{
		Type: "object", Required: []string{"cell", "count", "best_snr", "has_sig", "nodes"},
		Properties: map[string]openAPISchema{
			"cell":            {Type: "string", Description: "Hex cell identifier."},
			"count":           {Type: "integer", Description: "Total receptions in this cell."},
			"best_snr":        {Type: "number", Format: "double", Nullable: true, Description: "Highest SNR in the cell, or null if none was recorded."},
			"has_sig":         {Type: "boolean", Description: "True if at least one reception had an SNR reading."},
			"nodes":           {Type: "array", MaxItems: coverageCellNodeCap, Items: &node, Description: "Sorted by latest SNR descending, with missing readings last."},
			"nodes_truncated": {Type: "boolean", Description: "Present and true only when more entries matched than were returned."},
		},
	}
	feature := openAPISchema{
		Type: "object", Required: []string{"type", "geometry", "properties"},
		Properties: map[string]openAPISchema{
			"type":       {Type: "string", Enum: []string{"Feature"}},
			"geometry":   polygon,
			"properties": cell,
		},
	}
	return openAPISchema{
		Type: "object", Required: []string{"type", "features"},
		Properties: map[string]openAPISchema{
			"type":              {Type: "string", Enum: []string{"FeatureCollection"}},
			"features":          {Type: "array", MaxItems: coverageFeatureCap, Items: &feature, Description: "Cells sorted by identifier. Empty when no receptions match the view."},
			"truncated":         {Type: "boolean", Description: "Present and true only when the server kept just the cells with the most receptions."},
			"mobile_receptions": {Type: "integer", Description: "Total receptions of this node across all locations in the window. Omitted when zero."},
			"mobile_clients":    {Type: "integer", Description: "Distinct mobile clients that heard this node across all locations in the window. Omitted when zero."},
		},
	}
}

// componentSchemas returns the reusable OpenAPI schemas surfaced under
// components/schemas. The Node schema documents the per-node usefulness
// metrics (issue #672) that the /api/nodes handlers attach to repeater/room
// rows — previously these were set on the wire but undocumented (issue
// #672 / E). Score axes are bounded [0,1]; usefulness_score is the weighted
// composite and usefulness_grade its A–F letter.
func componentSchemas() map[string]interface{} {
	score01 := func(desc string) map[string]interface{} {
		// "double" matches the Go float64 wire type (some linters flag "float").
		return map[string]interface{}{
			"type": "number", "format": "double", "minimum": 0, "maximum": 1,
			"description": desc,
		}
	}
	str := func(desc string) map[string]interface{} {
		m := map[string]interface{}{"type": "string"}
		if desc != "" {
			m["description"] = desc
		}
		return m
	}
	return map[string]interface{}{
		"ObserverComparisonResponse": openAPISchema{
			Type: "object", Required: []string{"referenceTotal", "peers"},
			Properties: map[string]openAPISchema{
				"referenceTotal": {Type: "integer"},
				"peers": {Type: "array", Items: &openAPISchema{
					Type: "object", Required: []string{"id", "name", "total", "shared", "snrPairs", "snrDelta"},
					Properties: map[string]openAPISchema{
						"id": {Type: "string"}, "name": {Type: "string"},
						"total": {Type: "integer"}, "shared": {Type: "integer"},
						"snrPairs": {Type: "integer"}, "snrDelta": {Type: "number", Nullable: true},
					},
				}},
			},
		},
		"NodeRxCoverageResponse": nodeRxCoverageSchema(),
		"RxLeaderboardResponse": openAPISchema{
			Type: "object", Required: []string{"days", "observers"},
			Properties: map[string]openAPISchema{
				"days": {Type: "integer", Description: "Effective lookback window in days."},
				"observers": {Type: "array", MaxItems: 100, Description: "Sorted by score descending, then receptions descending, then pubkey ascending. Empty array when no observers qualify.", Items: &openAPISchema{
					Type: "object", Required: []string{"pubkey", "name", "receptions", "nodes", "cells", "score"},
					Properties: map[string]openAPISchema{
						"pubkey":     {Type: "string", Description: "Observer public key."},
						"name":       {Type: "string", Description: "Advertised name or, if absent, the companion's reported name. Empty when unknown, hidden or on the node blacklist."},
						"receptions": {Type: "integer", Description: "Receptions counted for this observer."},
						"nodes":      {Type: "integer", Description: "Distinct nodes identified with certainty."},
						"cells":      {Type: "integer", Description: "Distinct hex cells covered. Location privacy groups fixes at privacy cell centres and caps the hex resolution."},
						"score":      {Type: "number", Format: "double", Description: "Each covered cell adds 1/N, where N counts observers in that cell before limiting results, excluding those on the observer or node blacklist. Cells with N = 0 add nothing."},
					},
				}},
			},
		},
		"ConfigAreasResponse": openAPISchema{
			Type: "array", Items: &openAPISchema{
				Type: "object", Required: []string{"key", "label"},
				Properties: map[string]openAPISchema{
					"key":   {Type: "string", Description: "Area configuration map key, preserved verbatim."},
					"label": {Type: "string", Description: "Non-empty configured display label, preserved verbatim."},
				},
			},
		},
		"DroppedPacketsResponse": openAPISchema{
			Type: "array", MaxItems: 500, Items: &openAPISchema{
				Type: "object", Required: []string{"id", "hash", "reason", "observer_id", "observer_name", "node_pubkey", "node_name", "dropped_at"},
				Properties: map[string]openAPISchema{
					"id":            {Type: "integer"},
					"hash":          {Type: "string", Nullable: true},
					"raw_hex":       {Type: "string", Description: "Raw packet bytes in hex. Omitted when unavailable."},
					"reason":        {Type: "string", Nullable: true, Description: "The ingestor records a reason for each drop."},
					"observer_id":   {Type: "string", Nullable: true},
					"observer_name": {Type: "string", Nullable: true},
					"node_pubkey":   {Type: "string", Nullable: true},
					"node_name":     {Type: "string", Nullable: true},
					"dropped_at":    {Type: "string", Format: "date-time", Nullable: true},
				},
			},
		},
		"NeighborRankResponse": openAPISchema{
			Type: "object", Required: []string{"entries", "total", "offset", "ranked", "snapshot_at"},
			Properties: map[string]openAPISchema{
				"entries": {Type: "array", Description: "One page, never null.", Items: &openAPISchema{
					Type: "object", Required: []string{"rank", "pubkey", "name", "role", "neighbors"},
					Properties: map[string]openAPISchema{
						"rank":      {Type: "integer", Description: "Placement in the whole visible population; ties share it (1, 1, 3)."},
						"pubkey":    {Type: "string", Description: "Lowercase hex."},
						"name":      {Type: "string", Description: "Empty when the node has no nodes row."},
						"role":      {Type: "string", Description: "Empty when unknown."},
						"neighbors": {Type: "integer", Description: "Distinct neighbours in the neighbour graph."},
					},
				}},
				"total":       {Type: "integer", Description: "Entries matching q and role, before paging."},
				"offset":      {Type: "integer", Description: "Offset of entries[0] in the filtered list: the requested offset, or the focus page's."},
				"ranked":      {Type: "integer", Description: "Size of the visible ranked population."},
				"snapshot_at": {Type: "string", Description: "RFC3339 UTC time of the degree snapshot (refreshed at most every 60 s)."},
			},
		},
		"ConfigAreaPolygonsResponse": openAPISchema{
			Type: "array", Items: &openAPISchema{
				Type: "object", Required: []string{"key", "label"},
				Properties: map[string]openAPISchema{
					"key":   {Type: "string", Description: "Area configuration map key, preserved verbatim."},
					"label": {Type: "string", Description: "Configured display label; may be empty."},
					"polygon": {
						Type: "array", MinItems: 1, Description: "Vertices in configuration order. The endpoint omits empty polygons and returns nonempty polygons without validating their geometry.",
						Items: &openAPISchema{
							Type: "array", MinItems: 2, MaxItems: 2, Description: "The configuration decoder reads each vertex as a fixed [latitude, longitude] pair in degrees. It fills missing positions with zero and discards elements after the second.",
							Items: &openAPISchema{Type: "number"},
						},
					},
					"latMin": {Type: "number", Description: "Configured minimum latitude in degrees. Omitted when unset; included when set to zero."},
					"latMax": {Type: "number", Description: "Configured maximum latitude in degrees. Omitted when unset; included when set to zero."},
					"lonMin": {Type: "number", Description: "Configured minimum longitude in degrees. Omitted when unset; included when set to zero."},
					"lonMax": {Type: "number", Description: "Configured maximum longitude in degrees. Omitted when unset; included when set to zero."},
				},
			},
		},
		"ReadinessResponse": openAPISchema{
			Type: "object", Required: []string{"ready", "loadedTx", "loadedObs", "from_pubkey_backfill", "db", "dbLastOkUnix"},
			Properties: map[string]openAPISchema{
				"ready":        {Type: "boolean", Description: "True in the 200 response; false with reason loading in the 503 response."},
				"loadedTx":     {Type: "integer", Description: "Transmissions currently loaded in the in-memory store."},
				"loadedObs":    {Type: "integer", Description: "Observations currently loaded in the in-memory store."},
				"db":           {Type: "string", Enum: []string{dbStateOK, dbStateBusy, dbStateUnreachable}, Description: "State of the database (SQLite or PostgreSQL) from the server's background probe. Normally under 7 seconds old; when a probe hangs, its last result is served for up to 12 seconds before this reads unreachable. ok: it answered the last probe. busy: every pooled connection stayed in use for the whole probe, so it was not asked; the database is slow, or it has stopped answering the queries that hold the connections, so alert on any value but ok. unreachable: the probe failed or got no answer in time; reported until the database answers again. The reason is in the server log only. Not sent in the 503 response."},
				"dbLastOkUnix": {Type: "integer", Description: "When the database last answered a probe, in Unix seconds; 0 when it has not answered since the server started. Not sent in the 503 response."},
				"from_pubkey_backfill": {
					Type: "object", Description: "Fixed compatibility placeholder, not actual ingestor migration progress.", Required: []string{"total", "processed", "done"},
					Properties: map[string]openAPISchema{
						"total":     {Type: "integer", Description: "Compatibility value: always 0."},
						"processed": {Type: "integer", Description: "Compatibility value: always 0."},
						"done":      {Type: "boolean", Description: "Compatibility value: always true; does not establish ingestor migration completion."},
					},
				},
				"ingest_liveness": {
					Type: "object", Description: "Optional source-name map from the ingestor stats snapshot; not a broker connection-status check.",
					AdditionalProperties: &openAPISchema{
						Type: "object", Required: []string{"lastReceiptUnix", "lastMessageUnix"},
						Properties: map[string]openAPISchema{
							"lastReceiptUnix": {Type: "integer", Description: "Last reported MQTT callback receipt time in Unix seconds for the current ingestor source state; retained across reconnects. 0 means no receipt has been recorded in that state."},
							"lastMessageUnix": {Type: "integer", Description: "Last reported message-handler entry time in Unix seconds, before decoding or database writes. Reset to 0 on each MQTT connection/reconnection; 0 means no entry has been recorded since initialization or the latest connection reset, even if older traffic exists."},
						},
					},
				},
			},
		},
		"NodeResolveResponse": openAPISchema{
			Type: "object", Required: []string{"prefix", "ambiguous"},
			Properties: map[string]openAPISchema{
				"prefix":    {Type: "string", Description: "Trimmed, lowercase query prefix."},
				"pubkey":    {Type: "string", Description: "Present only for a unique visible match."},
				"name":      {Type: "string", Description: "Present only when a unique visible match has a non-empty name."},
				"ambiguous": {Type: "boolean", Description: "True when multiple distinct public keys match; pubkey and name are then omitted."},
			},
		},
		"NodeBatteryResponse": openAPISchema{
			Type: "object", Required: []string{"public_key", "days", "samples", "latest_mv", "latest_ts", "status", "thresholds"},
			Properties: map[string]openAPISchema{
				"public_key": {Type: "string", Description: "The requested public key, lowercased in the response."},
				"days":       {Type: "integer", Description: "Effective lookback window in days."},
				"samples": {Type: "array", Description: "Battery samples in timestamp order, oldest first; empty array when none are available.", Items: &openAPISchema{
					Type: "object", Required: []string{"timestamp", "battery_mv"},
					Properties: map[string]openAPISchema{
						"timestamp":  {Type: "string", Description: "Stored sample timestamp."},
						"battery_mv": {Type: "integer", Description: "Battery voltage in millivolts."},
					},
				}},
				"latest_mv": {Type: "integer", Nullable: true, Description: "Newest sample voltage in millivolts, or null when the window is empty."},
				"latest_ts": {Type: "string", Nullable: true, Description: "Newest sample timestamp, or null when the window is empty."},
				"status":    {Type: "string", Enum: []string{"critical", "low", "ok", "unknown"}, Description: "critical below critical_mv; otherwise low below low_mv; otherwise ok. unknown when the window has no samples."},
				"thresholds": {Type: "object", Required: []string{"low_mv", "critical_mv"}, Properties: map[string]openAPISchema{
					"low_mv":      {Type: "integer", Description: "Configured low-battery threshold in millivolts; default 3300."},
					"critical_mv": {Type: "integer", Description: "Configured critical-battery threshold in millivolts; default 3000."},
				}},
			},
		},
		"ScopeStatsResponse": openAPISchema{
			Type: "object", Required: []string{"window", "summary", "byRegion", "timeSeries", "advertsByRole"},
			Properties: map[string]openAPISchema{
				"window": {Type: "string", Enum: []string{"1h", "24h", "7d"}, Description: "Effective lookback duration."},
				"summary": {
					Type: "object", Description: "Transmission counts over the window. Use total for the overall scoped share and floodTotal for the scoped share of floods.",
					Required: []string{"total", "transportTotal", "scoped", "unscoped", "unscopedTransport", "unscopedFlood", "unscopedDirect", "unknownScope", "floodTotal", "scopedFlood"},
					Properties: map[string]openAPISchema{
						"total":             {Type: "integer", Description: "All transmissions on routes 0 through 3, equal to scoped plus unscoped."},
						"transportTotal":    {Type: "integer", Description: "Transport routes 0 and 3, equal to scoped plus unscopedTransport."},
						"scoped":            {Type: "integer", Description: "Transport transmissions with a scope, including unknownScope."},
						"unscoped":          {Type: "integer", Description: "Sum of unscopedTransport, unscopedFlood and unscopedDirect."},
						"unscopedTransport": {Type: "integer", Description: "Transport transmissions without a scope on routes 0 and 3."},
						"unscopedFlood":     {Type: "integer", Description: "All FLOOD transmissions on route 1."},
						"unscopedDirect":    {Type: "integer", Description: "All DIRECT transmissions on route 2."},
						"unknownScope":      {Type: "integer", Description: "Scoped transmissions without a matching region name."},
						"floodTotal":        {Type: "integer", Description: "All flood transmissions on routes 0 and 1."},
						"scopedFlood":       {Type: "integer", Description: "Scoped TRANSPORT_FLOOD transmissions on route 0."},
					},
				},
				"byRegion": {Type: "array", Description: "Named regions only, ordered by descending transmission count.", Items: &openAPISchema{
					Type: "object", Required: []string{"name", "count"}, Properties: map[string]openAPISchema{
						"name":  {Type: "string", Description: "Matched region name."},
						"count": {Type: "integer", Description: "Transport transmissions scoped to this region."},
					},
				}},
				"timeSeries": {Type: "array", Description: "Nonempty UTC buckets in chronological order. The 1h window uses 5-minute buckets, 24h uses 1-hour buckets and 7d uses 6-hour buckets.", Items: &openAPISchema{
					Type: "object", Required: []string{"t", "scoped", "unscoped"}, Properties: map[string]openAPISchema{
						"t":        {Type: "string", Format: "date-time", Description: "Start of the bucket in UTC."},
						"scoped":   {Type: "integer", Description: "Scoped transmissions in the bucket, including unknown scopes."},
						"unscoped": {Type: "integer", Description: "Unscoped transmissions in the bucket across all four routes."},
					},
				}},
				"advertsByRole": {Type: "array", Description: "Flood adverts on routes 0 and 1 grouped by the sender's current role, ordered by descending advert count then role.", Items: &openAPISchema{
					Type: "object", Required: []string{"role", "unscoped", "unknownScope", "named"}, Properties: map[string]openAPISchema{
						"role":         {Type: "string", Description: "Sender role, or unknown when the sender or role is unavailable."},
						"unscoped":     {Type: "integer", Description: "Flood adverts without a scope."},
						"unknownScope": {Type: "integer", Description: "Scoped flood adverts without a matching region name."},
						"named":        {Type: "integer", Description: "Flood adverts scoped to a named region."},
					},
				}},
			},
		},
		"RoleAnalyticsResponse": openAPISchema{
			Type: "object", Required: []string{"totalNodes", "roles"},
			Properties: map[string]openAPISchema{
				"totalNodes": {Type: "integer", Description: "Total nodes in the cached roster, including nodes without clock-skew data."},
				"roles": {Type: "array", Description: "Role groups ordered by nodeCount descending, then role name ascending. Empty array when no nodes are available.", Items: &openAPISchema{
					Type: "object", Description: "Each group summarizes one role's population and clock skew. For each node with clock-skew data, the mean and median use the absolute corrected recentMedianSkewSec, falling back to the absolute lastSkewSec when the recent median is zero. Both statistics are in seconds, rounded to two decimal places, and zero when no clock-skew data is available. The five severity counters exclude bimodal_clock, so their sum can be smaller than withSkew.",
					Required: []string{"role", "nodeCount", "withSkew", "meanAbsSkewSec", "medianAbsSkewSec", "okCount", "warningCount", "criticalCount", "absurdCount", "noClockCount"},
					Properties: map[string]openAPISchema{
						"role":             {Type: "string", Description: "The stored role has surrounding whitespace removed and letters lowercased. Empty roles become `unknown`."},
						"nodeCount":        {Type: "integer", Description: "Nodes in this role in the cached roster, including nodes without clock-skew data."},
						"withSkew":         {Type: "integer", Description: "Nodes in this role with clock-skew data, including no_clock and bimodal_clock classifications."},
						"meanAbsSkewSec":   {Type: "number", Description: "This is the mean absolute corrected skew in seconds across nodes with clock-skew data."},
						"medianAbsSkewSec": {Type: "number", Description: "This is the median absolute corrected skew in seconds across nodes with clock-skew data."},
						"okCount":          {Type: "integer", Description: "Nodes whose clock-skew severity is ok."},
						"warningCount":     {Type: "integer", Description: "Nodes whose clock-skew severity is warning."},
						"criticalCount":    {Type: "integer", Description: "Nodes whose clock-skew severity is critical."},
						"absurdCount":      {Type: "integer", Description: "Nodes whose clock-skew severity is absurd."},
						"noClockCount":     {Type: "integer", Description: "Nodes whose clock-skew severity is no_clock. Does not count nodes with missing clock-skew data."},
					},
				}},
			},
		},
		"RelayAirtimeShareResponse": openAPISchema{
			Type: "object", Required: []string{"rows", "total_count", "total_score", "window", "cached"},
			Properties: map[string]openAPISchema{
				"rows": {Type: "array", Description: "Groups ordered by descending airtime_pct. Empty when no packets qualify.", Items: &openAPISchema{
					Type: "object", Required: []string{"payload_type", "type", "count", "count_pct", "score", "airtime_pct"},
					Properties: map[string]openAPISchema{
						"payload_type": {Type: "string", Description: "Payload type name, or UNK for an unknown code."},
						"type":         {Type: "integer", Description: "Numeric payload type code."},
						"advert_kind":  {Type: "string", Enum: []string{"flood", "zero_hop", "mixed", "other"}, Description: "Routing evidence for ADVERT packets. Omitted for other payload types."},
						"count":        {Type: "integer", Description: "Packets in this group, including those with no observed relays."},
						"count_pct":    {Type: "number", Description: "Group count as a percentage of total_count."},
						"score":        {Type: "integer", Format: "int64", Description: "Estimated relay airtime in nanoseconds. Each packet contributes its LoRa time on air multiplied by the number of distinct hop prefixes across its observed paths. The originating transmission is excluded."},
						"airtime_pct":  {Type: "number", Description: "Group score as a percentage of total_score, or zero when total_score is zero."},
					},
				}},
				"total_count": {Type: "integer", Description: "Packet count across all groups."},
				"total_score": {Type: "integer", Format: "int64", Description: "Sum of all group scores in nanoseconds."},
				"window":      {Type: "string", Description: "Requested relative window label, preserving aliases. Empty for absolute or unbounded ranges and when the store is unavailable."},
				"cached":      {Type: "boolean", Description: "True when the server reused a cached result for this time window."},
				"preset": {Type: "object", Description: "LoRa settings assumed for the airtime estimate. Omitted when the store is unavailable.",
					Required: []string{"freq_hz", "bw_khz", "sf", "cr", "preamble", "source"},
					Properties: map[string]openAPISchema{
						"freq_hz":  {Type: "number", Description: "Radio frequency in Hz."},
						"bw_khz":   {Type: "number", Description: "Bandwidth in kHz."},
						"sf":       {Type: "integer", Description: "Spreading factor."},
						"cr":       {Type: "integer", Description: "Denominator of the 4/N coding rate."},
						"preamble": {Type: "integer", Description: "Preamble length in symbols."},
						"source":   {Type: "string", Enum: []string{presetSourceConfig, presetSourceObservers, presetSourceDefault}, Description: "Source of the airtime settings. A frequency override alone leaves the source unchanged."},
					},
				},
			},
		},
		"FleetClockSkewResponse": openAPISchema{
			Type: "array", Items: &openAPISchema{Type: "object"},
		},
		"ObserverClockSkewResponse": openAPISchema{
			Type: "array", Items: &openAPISchema{Type: "object"},
		},
		"Node": map[string]interface{}{
			"type": "object",
			// additionalProperties:true — the node object carries more fields
			// than documented here (e.g. foreign, default_scope, hash-size and
			// multi-byte enrichment); only the stable + #672 fields are spelled
			// out. The #672 usefulness fields are emitted only by a server that
			// has shipped issue #672 (PR #1762); on an older server they are
			// simply absent.
			"additionalProperties": true,
			"description":          "A mesh node. Repeater and room nodes additionally carry the issue #672 usefulness metrics and relay-activity fields below; those fields are absent on other roles. NOTE: coverage_score, redundancy_score and usefulness_grade ship only with the #672 4-axis scorer (PR #1762) and are absent on every build without it; until that lands usefulness_score is aliased to traffic_share_score. Only traffic_share_score and bridge_score ship today.",
			"properties": map[string]interface{}{
				"public_key":               str("Node public key (hex)."),
				"name":                     str("Node display name (most recent advert name)."),
				"role":                     str("Node role (e.g. repeater, room, client, sensor)."),
				"lat":                      map[string]interface{}{"type": "number", "nullable": true},
				"lon":                      map[string]interface{}{"type": "number", "nullable": true},
				"last_seen":                str("RFC3339 timestamp of the most recent observation."),
				"first_seen":               str("RFC3339 timestamp of the first observation."),
				"advert_count":             map[string]interface{}{"type": "integer"},
				"flood_advert_count_7d":    map[string]interface{}{"type": "integer", "description": "Distinct FLOOD adverts originated in the last 7 days (zero-hop adverts excluded). Present on the node detail endpoint."},
				"battery_mv":               map[string]interface{}{"type": "integer", "nullable": true},
				"temperature_c":            map[string]interface{}{"type": "number", "nullable": true},
				"relay_active":             map[string]interface{}{"type": "boolean", "description": "Repeater/room only: true when last_relayed lies within the active window."},
				"relay_count_1h":           map[string]interface{}{"type": "integer", "description": "Repeater/room only: non-advert transmissions first seen in the last hour that this node certainly relayed, see last_relayed. A lower bound."},
				"relay_count_24h":          map[string]interface{}{"type": "integer", "description": "Repeater/room only: non-advert transmissions first seen in the last 24 hours that this node certainly relayed, see last_relayed. A lower bound."},
				"unscoped_relay_count_24h": map[string]interface{}{"type": "integer", "description": "Repeater/room only: subset of relay_count_24h that were unscoped floods (route_type FLOOD). A well-configured repeater sets flood.max.unscoped 0, so a non-trivial count flags a base-config problem."},
				"last_relayed":             str("Repeater/room only: first_seen of the newest non-advert transmission this node certainly relayed: a flood path with a hop of at least pathTrust.minHashBytesForMapping bytes that fits no other known relay. Absent when there is none."),
				"last_certain_relay":       str("Repeater/room only: UTC RFC3339 timestamp of the newest valid transmission first_seen accepted as a certain relay. Requires a matching hop in that observation's eligible FLOOD/TRANSPORT_FLOOD frame, a unique prefix at that width and no retired namesake; excludes direct/TRACE paths and failed advert signatures. An originated advert alone does not count; forwarding another node's advert can count even when non-advert relay counts are zero. Uses first_seen, not a late observation's timestamp; uniqueness is checked when evidence is ingested. State is omitted when absent and cleared when the node's packet-store membership is evicted. Unlike last_relayed it has no minimum hop length."),
				"declared_regions":         map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Repeater/room only (#1862): named regions from this node's newest declared-regions answer, spelled as GET /api/scope-audit declaredRegions spells them (leading '#' stripped, '*' wildcard excluded). Empty array: it answered and named no region. Absent: it never answered, this database has no declared-regions source, or the declared-regions lookup failed. Absence is not evidence the node lacks a region."},
				"region_placement":         schemaRef("NodeRegionPlacement"),
				"relay_window_hours":       map[string]interface{}{"type": "integer", "description": "Repeater/room only, /api/nodes/{pubkey} detail endpoint only: width (hours) of the relay-activity window the relay_count_* values cover."},
				"traffic_share_score":      score01("#672 Traffic axis: share of the non-advert flood transmissions in memory that this repeater certainly relayed. A lower bound. Repeater/room only."),
				"bridge_score":             score01("#672 Bridge axis: normalized betweenness centrality (chokepoint importance). Repeater/room only."),
				"coverage_score":           score01("#672 Coverage axis: normalized harmonic reach centrality (how much of the mesh the node can reach). Repeater/room only."),
				"redundancy_score":         score01("#672 Redundancy axis: normalized articulation-point criticality — 1 means removing the node fragments the mesh, 0 means alternate paths exist. Repeater/room only."),
				"usefulness_score":         score01("#672 composite usefulness = 0.30·bridge + 0.25·coverage + 0.25·redundancy + 0.20·traffic. Until the 4-axis scorer ships (PR #1762) this is aliased to traffic_share_score. Repeater/room only."),
				"usefulness_grade": map[string]interface{}{
					"type": "string", "enum": []string{"A", "B", "C", "D", "F"},
					"description": "Letter grade derived from usefulness_score. Repeater/room only.",
				},
				"declared_regions_truncated": map[string]interface{}{"type": "boolean", "description": "Repeater/room only (#1862): present, and true, only when the answer behind declared_regions was flagged as truncated, so that list is partial. GET /api/scope-audit shows the same flag as truncated. Absent otherwise, including for a source that does not record truncation, so absence does not mean the list is complete."},
			},
		},
		"NodeRegionPlacement": openAPISchema{
			Type:        "object",
			Description: "#1879: which rule puts this node in regions for the /api/nodes ?region= filter, and which regions. Present on every node row.",
			Required:    []string{"basis"},
			Properties: map[string]openAPISchema{
				"basis": {
					Type: "string",
					Enum: []string{string(RegionBasisZeroHop), string(RegionBasisFewestHops), string(RegionBasisNone), string(RegionBasisObserverScan)},
					Description: "zero_hop: observers heard the node zero-hop (a direct advert, not relayed); it is in their regions, and a node on a boundary can have several. " +
						"fewest_hops: never heard zero-hop; it is in the regions that heard it in the fewest hops. " +
						"none: never heard zero-hop, and even its closest hearing is more than regionFallback.maxHops (default 3) hops out, so no ?region= filter includes it, even one listing every region; it still shows unfiltered. " +
						"observer_scan: not in the last placement recompute (its first advert is newer, the packet store holds none, or no hearing of it recorded a path), so the filter puts it in each region whose observers heard any of its adverts.",
				},
				"regions": {Type: "array", Items: &openAPISchema{Type: "string"}, Description: "IATA codes, sorted. Present for zero_hop and fewest_hops."},
				"hops":    {Type: "integer", Description: "Fewest hops any region heard the node over. Present for fewest_hops and none."},
			},
		},
		"NodeListResponse": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"nodes":    map[string]interface{}{"type": "array", "items": schemaRef("Node")},
				"total":    map[string]interface{}{"type": "integer", "description": "Total nodes matching the query after filtering."},
				"counts":   map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "integer"}, "description": "Per-role node counts."},
				"has_more": map[string]interface{}{"type": "boolean", "description": "True when rows exist past this page. Decided before the blacklist / hidden-prefix / geo-filter / area passes, which drop rows from the page and rewrite total — so neither the page length nor total can be used to stop paginating. Paginate until this is false."},
			},
		},
		"NodeDetailResponse": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"node":          schemaRef("Node"),
				"recentAdverts": map[string]interface{}{"type": "array", "items": schemaRef("NodeAdvert"), "description": "Up to 20 most recent transmissions from this node (newest first)."},
			},
		},
		"NodeAdvert": map[string]interface{}{
			"type":                 "object",
			"description":          "A recent transmission/advert from a node (the /api/packets transmission shape). Only the commonly-used fields are documented.",
			"additionalProperties": true,
			"properties": map[string]interface{}{
				"id":           map[string]interface{}{"type": "integer"},
				"hash":         str("Transmission content hash."),
				"payload_type": map[string]interface{}{"type": "integer", "description": "MeshCore payload type."},
				"first_seen":   str("RFC3339 time the transmission was first observed."),
				"from_pubkey":  str("Originating node public key."),
			},
		},
		"CandidateEntry": map[string]interface{}{
			"type":        "object",
			"description": "A candidate pubkey offered when a neighbor edge is ambiguous.",
			"properties": map[string]interface{}{
				"pubkey": str("Candidate node public key (hex)."), "name": str("Candidate node display name."), "role": str("Candidate node role (e.g. repeater, room)."),
			},
		},
		"NeighborEntry": map[string]interface{}{
			"type":        "object",
			"description": "One neighbor of the queried node, with affinity score and observation metadata.",
			"properties": map[string]interface{}{
				"pubkey":         map[string]interface{}{"type": "string", "nullable": true, "description": "Resolved neighbor public key, or null when only a hop prefix is known."},
				"prefix":         str("Raw hop hash prefix that established this edge."),
				"name":           map[string]interface{}{"type": "string", "nullable": true},
				"role":           map[string]interface{}{"type": "string", "nullable": true},
				"count":          map[string]interface{}{"type": "integer", "description": "Total observations supporting this neighborship."},
				"score":          score01("Affinity score: count saturation × recency decay × observer-diversity confidence."),
				"counts_by_mode": map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "integer"}, "description": "#1638: observation counts keyed by hash-prefix mode in bytes (1/2/3; 0 = legacy/unknown)."},
				"first_seen":     str(""),
				"last_seen":      str(""),
				"avg_snr":        map[string]interface{}{"type": "number", "nullable": true},
				"distance_km":    map[string]interface{}{"type": "number", "nullable": true},
				"observers":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"ambiguous":      map[string]interface{}{"type": "boolean"},
				"unresolved":     map[string]interface{}{"type": "boolean"},
				"candidates":     map[string]interface{}{"type": "array", "items": schemaRef("CandidateEntry")},
			},
		},
		"NodeReachResponse": openAPISchema{
			Type: "object", Required: []string{"node", "window", "reliable_tokens", "min_prefix_bytes", "importance", "direct_observers", "links", "far_links_left_out"},
			Properties: map[string]openAPISchema{
				"node": {
					Type: "object", Required: []string{"pubkey", "name", "role", "lat", "lon", "first_seen"},
					Properties: map[string]openAPISchema{
						"pubkey": {Type: "string"}, "name": {Type: "string"}, "role": {Type: "string"},
						"lat": {Type: "number", Nullable: true}, "lon": {Type: "number", Nullable: true},
						"first_seen":          {Type: "string", Description: "Empty when unknown."},
						"default_scope":       {Type: "string", Description: "Scope inferred from observed adverts, when available."},
						"configured_scope":    {Type: "string", Description: "Confirmed scope read back from the node, when available."},
						"configured_scope_at": {Type: "string", Description: "Time of the confirmed scope reading, when available."},
					},
				},
				"window": {Type: "object", Required: []string{"days", "since", "truncated"}, Properties: map[string]openAPISchema{
					"days":      {Type: "integer", Description: "Lookback after clamping to 1–30 days."},
					"since":     {Type: "string", Format: "date-time", Description: "Inclusive UTC cutoff used to select observations. Retained history and the scan cap can limit the evidence available."},
					"truncated": {Type: "boolean", Description: "True only when more than 200,000 receptions matched. Links and counts may then omit observations from any part of the requested window."},
				}},
				"reliable_tokens":  {Type: "array", Items: &openAPISchema{Type: "string", Pattern: "^([0-9A-F]{2}){1,3}$"}, Description: "Sorted 1-, 2- or 3-byte uppercase hex prefixes that resolve uniquely to this node among relay-capable nodes."},
				"min_prefix_bytes": {Type: "integer", Description: "Shortest path prefix, in bytes, that Reach accepts (pathTrust.minHashBytesForMapping; 1 = all lengths)."},
				"importance": {Type: "object", Required: []string{"neighbor_degree", "degree_rank", "nodes_with_edges", "relay_observations", "bidirectional_links", "direct_observers"}, Properties: map[string]openAPISchema{
					"neighbor_degree":     {Type: "integer", Description: "Distinct neighbours in the neighbour graph, whatever the window."},
					"degree_rank":         {Type: "integer", Description: "Rank by neighbor_degree. Ties share a rank and zero means unranked."},
					"nodes_with_edges":    {Type: "integer", Description: "Size of the ranked population."},
					"relay_observations":  {Type: "integer", Description: "Eligible observations in the window with this node in the path."},
					"bidirectional_links": {Type: "integer"}, "direct_observers": {Type: "integer"},
				}},
				"direct_observers": {Type: "array", Items: &openAPISchema{Type: "object", Required: []string{"pubkey", "name", "count", "avg_snr", "lat", "lon", "distance_km"}, Properties: map[string]openAPISchema{
					"pubkey": {Type: "string"}, "name": {Type: "string"}, "count": {Type: "integer"},
					"avg_snr": {Type: "number", Nullable: true, Description: "Mean reported SNR in dB, or null without a reading."},
					"lat":     {Type: "number", Nullable: true}, "lon": {Type: "number", Nullable: true},
					"distance_km": {Type: "number", Nullable: true, Description: "Distance between reported positions, or null if either is missing."},
				}}},
				"far_links_left_out": {Type: "integer", Description: "Possible neighbors over 100 km away left out because no 3-byte path hash or direct reception proves the link."},
				"links": {Type: "array", Items: &openAPISchema{Type: "object", Required: []string{"pubkey", "name", "role", "lat", "lon", "we_hear", "they_hear", "bottleneck", "bidir", "distance_km"}, Properties: map[string]openAPISchema{
					"pubkey": {Type: "string"}, "name": {Type: "string"}, "role": {Type: "string"},
					"lat": {Type: "number", Nullable: true}, "lon": {Type: "number", Nullable: true},
					"we_hear":     {Type: "integer", Description: "Attributed incoming hop occurrences from this neighbor to the node."},
					"they_hear":   {Type: "integer", Description: "Attributed outgoing hop occurrences from the node to this neighbor."},
					"bottleneck":  {Type: "integer", Description: "The smaller directional count."},
					"bidir":       {Type: "boolean", Description: "Both directions have observations."},
					"distance_km": {Type: "number", Nullable: true, Description: "Distance between reported positions, or null if either is missing."},
				}}},
			},
		},
		"NodeNeighborsResponse": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"node":               str("The queried node's public key."),
				"neighbors":          map[string]interface{}{"type": "array", "items": schemaRef("NeighborEntry")},
				"total_observations": map[string]interface{}{"type": "integer"},
			},
		},
		"KnownChannelsResponse": openAPISchema{
			Type: "object", Required: []string{"fetchedAt", "source", "entries"},
			Properties: map[string]openAPISchema{
				"fetchedAt":   {Type: "string", Description: "Server fetch timestamp in RFC3339 form; 0001-01-01T00:00:00Z when no snapshot is available."},
				"source":      {Type: "string", Description: "Catalogue source URL; empty when no snapshot is available."},
				"generatedAt": {Type: "string", Description: "Upstream generation value, copied verbatim without timestamp validation; omitted when empty."},
				"license":     {Type: "string", Description: "Upstream license text, copied verbatim; omitted when empty."},
				"entries": {Type: "array", Description: "Catalogue entries for the selected region, or all entries without a filter. An empty catalogue, unavailable cache or unmatched region yields an empty array.", Items: &openAPISchema{
					Type: "object", Required: []string{"channel", "region"},
					Properties: map[string]openAPISchema{
						"channel":     {Type: "string", Description: "Upstream channel name with surrounding whitespace trimmed. Empty names are skipped; a # prefix is preserved when supplied."},
						"region":      {Type: "string", Description: "Upstream region label, trimmed and lowercased. May be empty or an arbitrary label; no country-code validation is applied."},
						"description": {Type: "string", Description: "Upstream description, copied verbatim; omitted when empty."},
						"key":         {Type: "string", Description: "Upstream channel key, copied verbatim without format validation; omitted when empty."},
						"regionName":  {Type: "string", Description: "Upstream display name for the region, copied verbatim; omitted when empty."},
					},
				}},
			},
		},
	}
}

// buildOpenAPISpec constructs an OpenAPI 3.0 spec by walking the mux router.
func buildOpenAPISpec(router *mux.Router, version string) map[string]interface{} {
	descriptions := routeDescriptions()

	// Collect routes from the router
	type routeInfo struct {
		path    string
		method  string
		authReq bool
	}
	var routes []routeInfo

	router.Walk(func(route *mux.Route, router *mux.Router, ancestors []*mux.Route) error {
		path, err := route.GetPathTemplate()
		if err != nil {
			return nil
		}
		if !strings.HasPrefix(path, "/api/") {
			return nil
		}
		// Skip the spec/docs endpoints themselves
		if path == "/api/spec" || path == "/api/docs" {
			return nil
		}
		methods, err := route.GetMethods()
		if err != nil {
			return nil
		}
		for _, m := range methods {
			routes = append(routes, routeInfo{path: path, method: m})
		}
		return nil
	})

	// Sort routes for deterministic output
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].path != routes[j].path {
			return routes[i].path < routes[j].path
		}
		return routes[i].method < routes[j].method
	})

	// Build paths object
	paths := make(map[string]interface{})
	tagSet := make(map[string]bool)

	for _, ri := range routes {
		key := ri.method + " " + ri.path
		meta, hasMeta := descriptions[key]

		// Convert mux path params {name} to OpenAPI {name} (same format, convenient)
		openAPIPath := ri.path

		// Documented routes can declare a concrete 200 response schema;
		// everything else falls back to the generic object placeholder.
		respSchema := map[string]interface{}{"type": "object"}
		if hasMeta && meta.Response != nil {
			respSchema = meta.Response
		}

		responses := map[string]interface{}{
			"200": map[string]interface{}{
				"description": "Success",
				"content": map[string]interface{}{
					"application/json": map[string]interface{}{
						"schema": respSchema,
					},
				},
			},
		}
		for status, message := range meta.JSONErrors {
			body := openAPISchema{Type: "object", Required: []string{"error"}, Properties: map[string]openAPISchema{
				"error": {Type: "string", Enum: []string{message}},
			}}
			responses[status] = openAPIErrorResponse{
				Description: message,
				Content:     map[string]map[string]openAPISchema{"application/json": {"schema": body}},
			}
		}

		// Build operation
		op := map[string]interface{}{
			"summary": func() string {
				if hasMeta {
					return meta.Summary
				}
				return ri.path
			}(),
			"responses": responses,
		}

		if hasMeta {
			if meta.Description != "" {
				op["description"] = meta.Description
			}
			if meta.Tag != "" {
				op["tags"] = []string{meta.Tag}
				tagSet[meta.Tag] = true
			}
			var security []map[string][]string
			if meta.Auth {
				security = append(security, map[string][]string{"ApiKeyAuth": {}})
			}
			if meta.Session {
				security = append(security, map[string][]string{"CookieAuth": {}})
			}
			if len(security) > 0 {
				op["security"] = security
			}

			// Add query parameters
			if len(meta.QueryParams) > 0 {
				params := make([]interface{}, 0, len(meta.QueryParams))
				for _, qp := range meta.QueryParams {
					p := map[string]interface{}{
						"name":     qp.Name,
						"in":       "query",
						"required": qp.Required,
						"schema":   openAPISchema{Type: qp.Type, Enum: qp.Enum, Default: qp.Default},
					}
					if qp.Description != "" {
						p["description"] = qp.Description
					}
					if qp.AllowEmptyValue {
						p["allowEmptyValue"] = true
					}
					params = append(params, p)
				}
				op["parameters"] = params
			}
		}

		// Extract path parameters from {name} patterns
		pathParams := extractPathParams(openAPIPath)
		if len(pathParams) > 0 {
			existing, _ := op["parameters"].([]interface{})
			for _, pp := range pathParams {
				existing = append(existing, map[string]interface{}{
					"name":     pp,
					"in":       "path",
					"required": true,
					"schema":   map[string]interface{}{"type": "string"},
				})
			}
			op["parameters"] = existing
		}

		// Add to paths
		methodLower := strings.ToLower(ri.method)
		if _, ok := paths[openAPIPath]; !ok {
			paths[openAPIPath] = make(map[string]interface{})
		}
		paths[openAPIPath].(map[string]interface{})[methodLower] = op
	}

	// Build tags array (sorted)
	tagOrder := []string{"admin", "analytics", "channels", "config", "nodes", "observers", "packets", "users"}
	tagDescriptions := map[string]string{
		"admin":     "Server administration and diagnostics",
		"analytics": "Network analytics and statistics",
		"channels":  "Mesh channel operations",
		"config":    "Server configuration",
		"nodes":     "Mesh node operations",
		"observers": "Packet observer/gateway operations",
		"packets":   "Packet capture and decoding",
		"users":     "Optional user management (accounts, sessions, admin)",
	}
	var tags []interface{}
	for _, t := range tagOrder {
		if tagSet[t] {
			tags = append(tags, map[string]interface{}{
				"name":        t,
				"description": tagDescriptions[t],
			})
		}
	}

	spec := map[string]interface{}{
		"openapi": "3.0.3",
		"info": map[string]interface{}{
			"title":       "CoreScope API",
			"description": "MeshCore network analyzer — packet capture, node tracking, and mesh analytics.",
			"version":     version,
			"license": map[string]interface{}{
				"name": "MIT",
			},
		},
		"paths": paths,
		"tags":  tags,
		"components": map[string]interface{}{
			"securitySchemes": map[string]interface{}{
				"ApiKeyAuth": map[string]interface{}{
					"type": "apiKey",
					"in":   "header",
					"name": "X-API-Key",
				},
				"CookieAuth": map[string]string{
					"type":        "apiKey",
					"in":          "cookie",
					"name":        "cs_session",
					"description": "User-management session (only when userManagement.enabled). Unsafe methods also need the X-CS-CSRF header from GET /api/auth/me.",
				},
			},
			"schemas": componentSchemas(),
		},
	}

	return spec
}

// extractPathParams returns parameter names from a mux-style path like /api/nodes/{pubkey}.
func extractPathParams(path string) []string {
	var params []string
	for {
		start := strings.Index(path, "{")
		if start == -1 {
			break
		}
		end := strings.Index(path[start:], "}")
		if end == -1 {
			break
		}
		params = append(params, path[start+1:start+end])
		path = path[start+end+1:]
	}
	return params
}

// handleOpenAPISpec serves the OpenAPI 3.0 spec as JSON.
// The router is injected via RegisterRoutes storing it on the Server.
func (s *Server) handleOpenAPISpec(w http.ResponseWriter, r *http.Request) {
	spec := buildOpenAPISpec(s.router, s.version)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(spec); err != nil {
		http.Error(w, fmt.Sprintf("failed to encode spec: %v", err), http.StatusInternalServerError)
	}
}

// handleSwaggerUI serves a minimal Swagger UI page.
func (s *Server) handleSwaggerUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, swaggerUIHTML)
}

const swaggerUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <title>CoreScope API — Swagger UI</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5.33.1/swagger-ui.css"
    integrity="sha384-Ov4/wv3j2bmct8cDc5X4ngJZohVPzEmc6uDPH8WeljUxO5vtoykvMEfbu9Vh6RaW"
    crossorigin="anonymous">
  <style>
    html { box-sizing: border-box; overflow-y: scroll; }
    *, *:before, *:after { box-sizing: inherit; }
    body { margin: 0; background: #fafafa; }
    .topbar { display: none; }
  </style>
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5.33.1/swagger-ui-bundle.js"
    integrity="sha384-ZPehFMQommnnuaZ4rpxgkgTT2DKFVp4hZC/7pLit+9Lek9T1YGSo23eHFbvNkXkw"
    crossorigin="anonymous"></script>
  <script>
    SwaggerUIBundle({
      url: '/api/spec',
      dom_id: '#swagger-ui',
      deepLinking: true,
      presets: [
        SwaggerUIBundle.presets.apis,
        SwaggerUIBundle.SwaggerUIStandalonePreset
      ],
      layout: 'BaseLayout'
    });
  </script>
</body>
</html>`
