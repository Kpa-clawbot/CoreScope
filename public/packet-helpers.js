/* === CoreScope — packet-helpers.js (shared packet utilities) === */
'use strict';

/**
 * Cached JSON.parse helpers for packet data (issue #387).
 * Avoids repeated parsing of path_json / decoded_json on the same packet object.
 * Results are cached as _parsedPath / _parsedDecoded properties on the packet.
 *
 * Handles pre-parsed objects (non-string values) gracefully — returns them as-is.
 */

window.getParsedPath = function getParsedPath(p) {
  if (p._parsedPath !== undefined) return p._parsedPath || [];
  var raw = p.path_json;
  if (typeof raw !== 'string') {
    p._parsedPath = Array.isArray(raw) ? raw : [];
    return p._parsedPath;
  }
  try { p._parsedPath = JSON.parse(raw) || []; } catch (e) { p._parsedPath = []; }
  return p._parsedPath;
};

/**
 * Clear cached _parsedPath/_parsedDecoded from a packet object.
 * Must be called after spreading a parent packet into an observation/child,
 * otherwise the child inherits stale cached values from the parent (issue #504).
 */
window.clearParsedCache = function clearParsedCache(p) {
  delete p._parsedPath;
  delete p._parsedDecoded;
  delete p._parsedResolvedPath;
  return p;
};

/**
 * Parse resolved_path (server-side resolved full pubkeys).
 * Returns array of pubkey strings (or null entries) if present, or null if absent.
 * Cached as _parsedResolvedPath on the packet object.
 */
window.getResolvedPath = function getResolvedPath(p) {
  if (p._parsedResolvedPath !== undefined) return p._parsedResolvedPath;
  var raw = p.resolved_path;
  if (!raw) { p._parsedResolvedPath = null; return null; }
  if (typeof raw !== 'string') {
    p._parsedResolvedPath = Array.isArray(raw) ? raw : null;
    return p._parsedResolvedPath;
  }
  try { p._parsedResolvedPath = JSON.parse(raw) || null; } catch (e) { p._parsedResolvedPath = null; }
  return p._parsedResolvedPath;
};

window.getParsedDecoded = function getParsedDecoded(p) {
  if (p._parsedDecoded !== undefined) return p._parsedDecoded || {};
  var raw = p.decoded_json;
  if (typeof raw !== 'string') {
    p._parsedDecoded = (raw && typeof raw === 'object') ? raw : {};
    return p._parsedDecoded;
  }
  try { p._parsedDecoded = JSON.parse(raw) || {}; } catch (e) { p._parsedDecoded = {}; }
  return p._parsedDecoded;
};

// Both Live and Packets get the ingestor's flag on the decoded payload.
window.packetDamageNote = function packetDamageNote(payload) {
  if (payload && payload.damaged === 'length') {
    return 'Unexpected payload length or type. The path may contain payload bytes.';
  }
  if (payload && payload.damaged === 'tail') {
    return 'Only the last payload bytes differ from an earlier packet. Either copy may be damaged.';
  }
  return '';
};

window.packetDamageLabel = function packetDamageLabel(offMap) {
  return offMap ? 'damaged · off map' : 'damaged';
};

window.packetDamageBadge = function packetDamageBadge(payload, offMap) {
  var note = window.packetDamageNote(payload);
  if (!note) return '';
  return ' <span class="badge badge-damaged" title="' + note + '">' +
    window.packetDamageLabel(offMap) + '</span>';
};

// Firmware PAYLOAD_TYPE_TRACE; same value as PayloadLabels.enums.TRACE.enumId.
// Not read from PayloadLabels: unit tests load this file without it.
var TRACE_PAYLOAD_TYPE = 9;
var ADVERT_PAYLOAD_TYPE = 4;

// HopResolver options that follow from the packet: its payload type and, for
// an advert, its sender.
function packetPathOpts(pkt) {
  var decoded = Number(pkt.payload_type) === ADVERT_PAYLOAD_TYPE ? window.getParsedDecoded(pkt) : null;
  return { from: decoded ? decoded.pubKey : null, allowRevisit: Number(pkt.payload_type) === TRACE_PAYLOAD_TYPE };
}

/**
 * The hops of a packet row, one HopResolver.resolvePath entry each. Empty
 * until ensureHopResolver() has the nodes: the hops then show their prefixes.
 */
window.packetHopEntries = function packetHopEntries(p) {
  if (!window.HopResolver || !window.HopResolver.ready()) return [];
  return window.HopResolver.resolvePath(window.getParsedPath(p),
    Object.assign(packetPathOpts(p), { resolvedPath: window.getResolvedPath(p) }));
};

/**
 * One observation's hops with their candidates ranked (HopResolver.inferPath).
 * Names are those of packetHopEntries().
 *
 * @param {Object} obs - an observation (path_json, observer_id, resolved_path)
 * @param {{lat,lon}|null} observer - where its observer is, when known
 * @param {{lat,lon}|null} origin - where the sender is, when known
 * @param {Object} pkt - its packet (payload_type, decoded_json); a TRACE route
 *   may come back through a node (#2520), no other path visits one twice
 * @returns {Array} one inferPath entry per hop
 */
window.inferObservationPath = function inferObservationPath(obs, observer, origin, pkt) {
  return window.HopResolver.inferPath(window.getParsedPath(obs), Object.assign(packetPathOpts(pkt), {
    observer: observer,
    observerId: obs.observer_id,
    origin: origin,
    resolvedPath: window.getResolvedPath(obs),
  }));
};

/**
 * Fill HopResolver with every node, and again in the background when that list
 * is over 10 minutes old: a new relay can share a prefix that was unique. A
 * page must not fill it with its own filtered list, for the same reason.
 *
 * @returns {Promise<void>} settles either way; without nodes the hops stay hex
 */
var hopResolverLoad = null;
var hopResolverAt = 0;
var HOP_NODES_MAX_AGE_MS = 10 * 60 * 1000;
window.ensureHopResolver = function ensureHopResolver() {
  var ready = window.HopResolver.ready();
  if (ready && (!hopResolverAt || Date.now() - hopResolverAt < HOP_NODES_MAX_AGE_MS)) return Promise.resolve();
  if (!hopResolverLoad) {
    hopResolverLoad = Promise.all([
      fetchAllNodes('', { ttl: 60000 }),
      api('/observers', { ttl: 60000 }),
      api('/iata-coords', { ttl: 300000 }).catch(function () { return {}; }),
    ]).then(function (r) {
      window.HopResolver.init(r[0].nodes || [], { observers: r[1].observers || r[1] || [], iataCoords: r[2].coords || {} });
    }).catch(function (e) {
      console.warn('[hops] loading the nodes failed:', e);
    }).then(function () {
      hopResolverLoad = null;
      hopResolverAt = Date.now(); // also after a failed reload: the old list stays for another round
    });
  }
  return ready ? Promise.resolve() : hopResolverLoad;
};

/**
 * Load the neighbour graph into HopResolver. Its links are evidence for
 * inferPath(), not a prerequisite: inferPath() works without them, so callers
 * render with whatever is loaded (hasHopAffinity) rather than wait.
 *
 * The graph is refetched once it is older than the api() cache TTL, on the
 * next call; the previous graph stays in use until the new one lands, and a
 * failed fetch keeps it and is retried on the following call.
 *
 * @returns {Promise<boolean>} true once a graph is in place, false on failure
 */
var HOP_AFFINITY_TTL_MS = 300000;
var hopAffinityLoad = null;
var hopAffinityRequestedAt = 0;
var hopAffinityLoaded = false;
window.ensureHopAffinity = function ensureHopAffinity() {
  if (!hopAffinityLoad || Date.now() - hopAffinityRequestedAt > HOP_AFFINITY_TTL_MS) {
    hopAffinityRequestedAt = Date.now();
    hopAffinityLoad = api('/analytics/neighbor-graph', { ttl: HOP_AFFINITY_TTL_MS })
      .then(function (graph) {
        window.HopResolver.setAffinity(graph);
        hopAffinityLoaded = true;
        return true;
      })
      .catch(function () {
        hopAffinityLoad = null;
        return false;
      });
  }
  return hopAffinityLoad;
};

/** Whether HopResolver holds a neighbour graph (possibly a previous one). */
window.hasHopAffinity = function hasHopAffinity() {
  return hopAffinityLoaded;
};

/**
 * A route-view hop for one HopResolver entry. Only a certain node gets a place
 * on the map; another hop becomes a placeholder.
 *
 * @param {Object} entry - the entry
 */
window.routeHopFromInferred = function routeHopFromInferred(entry) {
  var e = entry;
  if (!e.pubkey) return { name: String(e.hop).slice(0, 8), pubkey: e.hop, resolved: false, candidateCount: e.candidates.length };
  var hop = { name: e.name || String(e.pubkey).slice(0, 8), pubkey: e.pubkey, role: e.role || null, resolved: e.located && !e.unreliable };
  if (hop.resolved) return Object.assign(hop, { lat: Number(e.lat), lon: Number(e.lon) });
  return Object.assign(hop, e.unreliable ? { unreliable: true } : { gpsless: true });
};
