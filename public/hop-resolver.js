/**
 * Client-side hop resolver. A hop gets a name only when that is certain, the
 * rule of certainHopNode and packetpath.ResolveHops on the server: one relay
 * has the prefix, the prefix is long enough (pathTrust) and the path does not
 * list the node earlier. Other hops keep their candidates and no name. The
 * server also knows recently retired relays, so with the resolved_path of a
 * packet a hop needs both: rows stored before the server had this rule can
 * hold a guess.
 */
window.HopResolver = (function() {
  'use strict';

  const MAX_HOP_DIST = 1.8; // ~200km in degrees
  const FAR_PROOF_HEX = 6; // a 3-byte hash proves a hop of any length

  // Only repeaters and room servers can appear as path hops per protocol.
  // Companions/sensors originate but never relay packets.
  function canAppearInPath(role) {
    if (!role) return false;
    var r = String(role).toLowerCase();
    return r.indexOf('repeater') >= 0 || r.indexOf('room_server') >= 0 || r === 'room';
  }
  let prefixIdx = {};   // lowercase hex prefix → [node, ...]
  let pubkeyIdx = {};   // full lowercase pubkey → node (O(1) lookup)
  let pubkeyPrefix8Idx = {}; // lowercase 8-byte (16 hex) pubkey prefix → node, null when ambiguous
  let nodesList = [];
  let observerIataMap = {}; // observer_id → iata
  let iataCoords = {};  // iata → {lat, lon}
  let affinityMap = {}; // pubkey → { neighborPubkey → score }

  function dist(lat1, lon1, lat2, lon2) {
    return Math.sqrt((lat1 - lat2) ** 2 + (lon1 - lon2) ** 2);
  }

  function haversineKm(lat1, lon1, lat2, lon2) {
    const R = 6371;
    const dLat = (lat2 - lat1) * Math.PI / 180;
    const dLon = (lon2 - lon1) * Math.PI / 180;
    const a = Math.sin(dLat / 2) ** 2 +
      Math.cos(lat1 * Math.PI / 180) * Math.cos(lat2 * Math.PI / 180) *
      Math.sin(dLon / 2) ** 2;
    return R * 2 * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
  }

  /** Index one node; a node that is already there is left as it is. */
  function add(n) {
    const pk = n.public_key ? n.public_key.toLowerCase() : '';
    if (!pk || pubkeyIdx[pk]) return;
    nodesList.push(n);
    // pubkeyIdx includes ALL nodes, for lookups by full pubkey.
    pubkeyIdx[pk] = n;
    const p8 = pk.slice(0, 16);
    pubkeyPrefix8Idx[p8] = (p8 in pubkeyPrefix8Idx) ? null : n;
    // prefixIdx only includes nodes that can appear as path hops.
    if (!canAppearInPath(n.role)) return;
    for (let len = 1; len <= 3; len++) {
      const p = pk.slice(0, len * 2);
      if (!prefixIdx[p]) prefixIdx[p] = [];
      prefixIdx[p].push(n);
    }
  }

  /**
   * Initialize (or rebuild) the prefix index from the full nodes list.
   * @param {Array} nodes - every known node {public_key, name, lat, lon, ...}:
   *   with a filtered list a shared prefix looks unique
   * @param {Object} [opts] - Optional: { observers: [{id, iata}], iataCoords: {code: {lat,lon}} }
   */
  function init(nodes, opts) {
    nodesList = [];
    prefixIdx = {};
    pubkeyIdx = {};
    pubkeyPrefix8Idx = {};
    (nodes || []).forEach(add);
    // Store observer IATA mapping and coords if provided
    observerIataMap = {};
    if (opts && opts.observers) {
      for (const o of opts.observers) {
        if (o.id && o.iata) observerIataMap[o.id] = o.iata;
      }
    }
    iataCoords = (opts && opts.iataCoords) || (window.IATA_COORDS_GEO) || {};
  }

  /** The node a hop certainly names, null without one. A full pubkey names itself. */
  function certainNode(hop) {
    const h = String(hop).toLowerCase();
    if (pubkeyIdx[h]) return pubkeyIdx[h];
    const c = prefixIdx[h] || [];
    return c.length === 1 && trusted(h) ? c[0] : null;
  }

  function trusted(h) {
    return !window.MC_meetsPathTrust || window.MC_meetsPathTrust(h);
  }

  // The node of a hop the server resolved to pubkey, null unless the node list
  // agrees. A node missing from the list goes by the start of its pubkey.
  function confirmedNode(hop, pubkey) {
    if (!pubkey) return null;
    const pk = String(pubkey).toLowerCase(), h = String(hop).toLowerCase();
    if (!prefixIdx[h] && !pubkeyIdx[h]) {
      return !trusted(h) ? null : pubkeyIdx[pk] || { public_key: pubkey, name: pk.slice(0, 8), role: null, lat: null, lon: null };
    }
    const n = certainNode(h);
    return n && n.public_key.toLowerCase() === pk ? n : null;
  }

  // The certain node of every hop, null where there is none. Options as in
  // resolvePath.
  function certainNodes(hops, opts) {
    const rp = Array.isArray(opts.resolvedPath) && opts.resolvedPath.length === hops.length ? opts.resolvedPath : null;
    const out = [];
    const from = opts.from ? String(opts.from).toLowerCase() : '';
    hops.forEach((hop, i) => {
      const n = rp ? confirmedNode(hop, rp[i]) : certainNode(hop);
      const earlier = opts.allowRevisit ? out.slice(Math.max(0, i - 1)) : out;
      const visited = n && (earlier.indexOf(n) !== -1 ||
        ((!opts.allowRevisit || i === 0) && n.public_key.toLowerCase() === from));
      out.push(visited ? null : n);
    });
    return out;
  }

  // The entry of one hop: node is its certain node, or null.
  function hopEntry(hop, node) {
    const nodes = node ? [node] : (prefixIdx[String(hop).toLowerCase()] || []);
    return {
      hop, name: node ? node.name : null, pubkey: node ? node.public_key : null, role: node ? node.role : null,
      lat: node ? node.lat : null, lon: node ? node.lon : null, located: isLocated(node), unreliable: false,
      candidates: nodes.map(n => ({ name: n.name, pubkey: n.public_key, lat: n.lat, lon: n.lon, located: isLocated(n) })),
    };
  }

  /**
   * Resolve the hops of one path.
   *
   * @param {string[]} hops - hex prefixes or full pubkeys, in path order
   * @param {Object} [opts]
   * @param {Array<string|null>} [opts.resolvedPath] - the server's pubkeys,
   *   aligned with hops; null where it knows no certain node. It can take a
   *   name away, never add one
   * @param {string} [opts.from] - the sender's full pubkey, when known
   * @param {boolean} [opts.allowRevisit] - the path is a TRACE route, which
   *   may come back to a node (never at the next hop)
   * @returns {Array} one entry per hop: { hop, name, pubkey, role, lat, lon,
   *   located, unreliable, candidates }. name and pubkey are null unless
   *   certain; unreliable marks a name that does not fit the hops around it.
   */
  function resolvePath(hops, opts) {
    if (!hops || !hops.length) return [];
    const nodes = certainNodes(hops, opts || {});
    const entries = hops.map((hop, i) => hopEntry(hop, nodes[i]));
    // A hop far from every located hop next to it is probably a node we do not
    // know. One between two others is judged first: it, not they, is the odd one.
    const around = i => [entries[i - 1], entries[i + 1]].filter(n => n && n.located && !n.unreliable);
    const odd = min => entries.filter((e, i) => {
      if (!e.located || e.unreliable || String(e.hop).length >= FAR_PROOF_HEX) return false;
      const near = around(i);
      return near.length >= min && near.every(n => dist(e.lat, e.lon, n.lat, n.lon) > MAX_HOP_DIST);
    });
    [2, 1].forEach(min => odd(min).forEach(e => { e.unreliable = true; }));
    return entries;
  }

  // ── Whole-path inference for one observation ──
  //
  // resolvePath() plus, for the detail view, how likely each candidate of an
  // unnamed hop is. That likelihood orders the candidate list; it never names
  // a hop. inferPath() scores the path as a whole, using two firmware facts
  // (Mesh::routeRecvPacket, wasSeen): a relayer appends its own hash, so the last hop is the one the
  // observer heard directly; and a node forwards a packet once, so it appears
  // at most once in a path. A TRACE is the exception (opts.allowRevisit):
  // Packet::calculatePacketHash mixes path_len into its hash, so its route can
  // come back through a node (A → B → A). Only the radio rule remains there: a
  // node does not hear its own transmission, so it is never its own next hop.
  //
  // Each hop is either one of the located repeaters sharing its prefix, or
  // "unlisted": a node missing from the list or without GPS. With 1-byte
  // prefixes the second is common, and naming it beats drawing a 300 km hop.
  // The cheapest sequence is found by dynamic programming over (hop, node),
  // and each hop's confidence comes from comparing the best path through each
  // of its alternatives.
  //
  // TODO(customizer): expose these once the detail view settles (AGENTS rule 8).
  const PATH_MODEL = {
    typicalHopKm: 50,  // a hop this long costs 1
    maxHopKm: 100,     // per hop; past it the cost climbs 4× as fast
    unlistedCost: 1.6, // a hop whose node is not located
    linkFactor: 0.5,   // a neighbour-graph link makes a hop this much cheaper
    temperature: 0.7,  // turns cost differences into confidence
    regionSlackKm: 50, // an IATA centre stands in for the observer, loosely
  };

  function isLocated(n) {
    return n != null && n.lat != null && n.lon != null &&
      Number.isFinite(Number(n.lat)) && Number.isFinite(Number(n.lon)) &&
      !(Number(n.lat) === 0 && Number(n.lon) === 0);
  }

  // A point on the path: a candidate node or an anchor, with its radians
  // cached for the cost function.
  function pathPoint(lat, lon, node, slackKm) {
    const rlat = Number(lat) * Math.PI / 180;
    return { rlat, rlon: Number(lon) * Math.PI / 180, cos: Math.cos(rlat),
      node: node || null, pubkey: node ? node.public_key : null, slackKm: slackKm || 0 };
  }

  // Equirectangular distance — within a mesh's extent it agrees with
  // haversine to well under a percent, at a fraction of the cost.
  function pointKm(a, b) {
    const x = (b.rlon - a.rlon) * (a.cos + b.cos) / 2;
    const y = b.rlat - a.rlat;
    return 6371 * Math.sqrt(x * x + y * y);
  }

  // Hops further apart than this are not compared directly. Past it the
  // distance limit (MAX_GAP × maxHopKm) spans any regional mesh, so a longer
  // run of unlisted hops costs a flat longBase() instead, which a running
  // minimum handles. This keeps the work at O(hops × MAX_GAP × cands²).
  const MAX_GAP = 8;

  // Cost of the stretch from a (at one position) to b (gap positions later):
  // the unlisted hops between them, plus the distance when both are located.
  function spanCost(a, b, gap) {
    const c = (gap - 1) * PATH_MODEL.unlistedCost;
    if (!a || !b) return c;
    if (gap > MAX_GAP) return c + longBase();
    const d = Math.max(0, pointKm(a, b) - a.slackKm - b.slackKm);
    const lim = gap * PATH_MODEL.maxHopKm;
    let geo = d <= lim ? d / PATH_MODEL.typicalHopKm
      : (lim + 4 * (d - lim)) / PATH_MODEL.typicalHopKm;
    if (gap === 1 && a.pubkey && b.pubkey && getAffinity(a.pubkey, b.pubkey) > 0) geo *= PATH_MODEL.linkFactor;
    return c + geo;
  }

  // The flat part of a span longer than MAX_GAP between two located points:
  // span(p → q) = longBase() + (q - p - 1) × unlistedCost.
  function longBase() {
    return PATH_MODEL.maxHopKm / PATH_MODEL.typicalHopKm;
  }

  // steps[p][g][j * |C[p+g]| + l] = cost from candidate j at hop p to
  // candidate l at hop p+g. Infinity for the same node twice, or with
  // allowRevisit for the same node at the next hop only. Computed once,
  // shared by every solve and the confidence pass.
  function buildSteps(C, allowRevisit) {
    const L = C.length;
    const steps = [];
    for (let p = 0; p < L; p++) {
      steps.push([null]);
      for (let g = 1; g <= MAX_GAP && p + g < L; g++) {
        const A = C[p], Bq = C[p + g], row = new Float64Array(A.length * Bq.length);
        const sameBanned = !allowRevisit || g === 1;
        for (let j = 0; j < A.length; j++) {
          for (let l = 0; l < Bq.length; l++) {
            row[j * Bq.length + l] = sameBanned && A[j].pubkey === Bq[l].pubkey ? Infinity : spanCost(A[j], Bq[l], g);
          }
        }
        steps[p].push(row);
      }
    }
    return steps;
  }

  // Best path cost forward (F) and backward (B) through every (hop, candidate).
  // bans[i] holds pubkeys excluded at hop i, to keep a node to one position.
  function solvePath(C, steps, start, end, bans) {
    const L = C.length, U = PATH_MODEL.unlistedCost, LONG = longBase();
    const F = C.map(c => new Float64Array(c.length).fill(Infinity));
    const B = C.map(c => new Float64Array(c.length).fill(Infinity));
    const backP = C.map(c => new Int32Array(c.length).fill(-1));
    const backK = C.map(c => new Int32Array(c.length).fill(-1));
    const isBanned = (i, k) => bans[i] !== null && bans[i].has(C[i][k].pubkey);

    // Forward. longF tracks min(F[p][j] - p·U) over hops more than MAX_GAP back.
    let longF = Infinity, longP = -1, longK = -1;
    for (let i = 0; i < L; i++) {
      const old = i - MAX_GAP - 1;
      if (old >= 0) {
        for (let j = 0; j < C[old].length; j++) {
          const v = F[old][j] - old * U;
          if (v < longF) { longF = v; longP = old; longK = j; }
        }
      }
      const K = C[i].length;
      for (let k = 0; k < K; k++) {
        if (isBanned(i, k)) continue;
        let best = spanCost(start, C[i][k], i + 1), bp = -1, bk = -1;
        for (let g = 1; g <= MAX_GAP && g <= i; g++) {
          const p = i - g, Fp = F[p], row = steps[p][g];
          for (let j = 0; j < Fp.length; j++) {
            const v = Fp[j] + row[j * K + k];
            if (v < best) { best = v; bp = p; bk = j; }
          }
        }
        const vLong = longF + (i - 1) * U + LONG;
        if (vLong < best) { best = vLong; bp = longP; bk = longK; }
        F[i][k] = best; backP[i][k] = bp; backK[i][k] = bk;
      }
    }

    // Backward. longB tracks min(B[q][l] + q·U) over hops more than MAX_GAP on.
    let longB = Infinity;
    for (let i = L - 1; i >= 0; i--) {
      const old = i + MAX_GAP + 1;
      if (old < L) {
        for (let l = 0; l < C[old].length; l++) longB = Math.min(longB, B[old][l] + old * U);
      }
      for (let k = 0; k < C[i].length; k++) {
        if (isBanned(i, k)) continue;
        let best = Math.min(spanCost(C[i][k], end, L - i), longB - (i + 1) * U + LONG);
        for (let g = 1; g <= MAX_GAP && i + g < L; g++) {
          const Bq = B[i + g], row = steps[i][g], base = k * Bq.length;
          for (let l = 0; l < Bq.length; l++) {
            const v = Bq[l] + row[base + l];
            if (v < best) best = v;
          }
        }
        B[i][k] = best;
      }
    }

    let total = spanCost(start, end, L + 1), lastP = -1, lastK = -1;
    for (let i = 0; i < L; i++) {
      for (let k = 0; k < C[i].length; k++) {
        const v = F[i][k] + spanCost(C[i][k], end, L - i);
        if (v < total) { total = v; lastP = i; lastK = k; }
      }
    }
    const assign = new Int32Array(L).fill(-1);
    for (let p = lastP, k = lastK; p >= 0;) {
      assign[p] = k;
      const np = backP[p][k], nk = backK[p][k];
      p = np; k = nk;
    }
    return { F, B, total, assign };
  }

  // Lowest total cost of any path leaving hop i unlisted: some span from a
  // point before i (or the start) to a point after it (or the end), with
  // every hop between unlisted.
  function unlistedMarginals(C, steps, start, end, F, B) {
    const L = C.length, U = PATH_MODEL.unlistedCost, LONG = longBase();
    const mu = new Float64Array(L).fill(Infinity);
    const cover = (p, q, v) => { for (let i = p + 1; i < q; i++) if (v < mu[i]) mu[i] = v; };
    const minOf = arr => arr.reduce((m, v) => Math.min(m, v), Infinity);

    for (let p = -1; p < L - 1; p++) {
      for (let g = 2; g <= MAX_GAP && p + g <= L; g++) {
        const q = p + g;
        let best = Infinity;
        if (p < 0 && q >= L) {
          best = spanCost(start, end, g);
        } else if (p < 0) {
          for (let l = 0; l < C[q].length; l++) best = Math.min(best, spanCost(start, C[q][l], g) + B[q][l]);
        } else if (q >= L) {
          for (let j = 0; j < C[p].length; j++) best = Math.min(best, F[p][j] + spanCost(C[p][j], end, g));
        } else {
          const row = steps[p][g], K = C[q].length;
          for (let j = 0; j < C[p].length; j++) {
            for (let l = 0; l < K; l++) best = Math.min(best, F[p][j] + row[j * K + l] + B[q][l]);
          }
        }
        cover(p, q, best);
      }
    }
    // Spans longer than MAX_GAP cost the same whichever nodes bound them, as
    // in spanCost(): the flat part only applies between two located points.
    const Fmin = F.map(minOf), Bmin = B.map(minOf);
    for (let p = -1; p < L; p++) {
      for (let q = p + MAX_GAP + 1; q <= L; q++) {
        const flat = (p < 0 && !start) || (q >= L && !end) ? 0 : LONG;
        cover(p, q, (p < 0 ? 0 : Fmin[p]) + (q - p - 1) * U + flat + (q >= L ? 0 : Bmin[q]));
      }
    }
    return mu;
  }

  /**
   * resolvePath() for one observation, with the candidates of an unnamed hop
   * ranked by how well they fit the path.
   *
   * @param {string[]} hops - hex prefixes, in path order (last = heard by observer)
   * @param {Object} [opts] - those of resolvePath, and:
   * @param {{lat,lon}} [opts.observer] - the observer's position
   * @param {string} [opts.observerId] - falls back to its IATA centre when the
   *   observer reports no position (or 0,0)
   * @param {{lat,lon}} [opts.origin] - the sender's position, when known
   * @returns {Array} the entries of resolvePath. The candidates of an unnamed
   *   hop carry a confidence (null without GPS) and are sorted by it; one the
   *   path names at another hop carries usedAt (that hop's index)
   */
  function inferPath(hops, opts) {
    if (!hops || !hops.length) return [];
    opts = opts || {};
    const L = hops.length;
    let end = null;
    if (isLocated(opts.observer)) {
      end = pathPoint(opts.observer.lat, opts.observer.lon);
    } else if (opts.observerId) {
      const center = iataCoords[observerIataMap[opts.observerId]];
      if (isLocated(center)) end = pathPoint(center.lat, center.lon, null, PATH_MODEL.regionSlackKm);
    }
    const start = isLocated(opts.origin) ? pathPoint(opts.origin.lat, opts.origin.lon) : null;

    // A TRACE route may revisit a node, so a node named at one hop stays a
    // candidate at another, and the bans below are skipped.
    const revisit = opts.allowRevisit === true;
    const entries = resolvePath(hops, opts);
    const namedAt = new Map();
    if (!revisit) entries.forEach((e, i) => { if (e.pubkey) namedAt.set(e.pubkey, i); });
    const C = [], unplaced = [];
    entries.forEach(e => {
      const nodes = e.pubkey ? [] : (prefixIdx[String(e.hop).toLowerCase()] || []);
      const free = n => isLocated(n) && !namedAt.has(n.public_key);
      C.push(e.pubkey && e.located && !e.unreliable ? [pathPoint(e.lat, e.lon, { public_key: e.pubkey })]
        : nodes.filter(free).map(n => pathPoint(n.lat, n.lon, n)));
      unplaced.push(nodes.filter(n => !free(n)));
    });

    // Keep each node to one position: when the best path uses a node twice,
    // ban it from whichever of the two positions costs less to give up.
    const bans = C.map(() => null);
    const banned = (i, pubkey) => bans.map((s, j) => j === i ? new Set([...(s || []), pubkey]) : s);
    const steps = buildSteps(C, revisit);
    let sol = solvePath(C, steps, start, end, bans);
    for (let guard = 0; guard < L && !revisit; guard++) {
      const seenAt = new Map();
      let dup = null;
      for (let i = 0; i < L && !dup; i++) {
        if (sol.assign[i] < 0) continue;
        const key = C[i][sol.assign[i]].pubkey;
        if (seenAt.has(key)) dup = [seenAt.get(key), i, key];
        else seenAt.set(key, i);
      }
      if (!dup) break;
      const banFirst = banned(dup[0], dup[2]), banSecond = banned(dup[1], dup[2]);
      const s1 = solvePath(C, steps, start, end, banFirst), s2 = solvePath(C, steps, start, end, banSecond);
      const firstWins = s1.total <= s2.total;
      bans.splice(0, L, ...(firstWins ? banFirst : banSecond));
      sol = firstWins ? s1 : s2;
    }

    // For confidence, a node the path uses at one hop is no alternative at
    // another. The best path stays feasible, so the assignment is unchanged.
    const usedAt = new Map();
    if (!revisit) sol.assign.forEach((k, i) => { if (k >= 0) usedAt.set(C[i][k].pubkey, i); });
    const confidenceBans = C.map((c, i) => {
      const s = new Set(bans[i] || []);
      for (const pt of c) {
        const j = usedAt.get(pt.pubkey);
        if (j !== undefined && j !== i) s.add(pt.pubkey);
      }
      return s.size ? s : null;
    });
    sol = solvePath(C, steps, start, end, confidenceBans);
    const mu = unlistedMarginals(C, steps, start, end, sol.F, sol.B);
    const T = PATH_MODEL.temperature;
    return entries.map((entry, i) => {
      if (entry.pubkey) return entry;
      const costs = Array.from(C[i], (_, k) => sol.F[i][k] + sol.B[i][k]);
      const lowest = Math.min(mu[i], ...costs);
      const weights = costs.map(c => c === Infinity ? 0 : Math.exp(-(c - lowest) / T));
      const wUnlisted = mu[i] === Infinity ? 0 : Math.exp(-(mu[i] - lowest) / T);
      const sum = weights.reduce((s, w) => s + w, wUnlisted) || 1;

      const candidates = C[i].map((pt, k) => {
        return { name: pt.node.name, pubkey: pt.pubkey, lat: pt.node.lat, lon: pt.node.lon,
          located: true, confidence: weights[k] / sum };
      }).sort((a, b) => b.confidence - a.confidence);
      for (const n of unplaced[i]) {
        const c = { name: n.name, pubkey: n.public_key, lat: n.lat, lon: n.lon, located: isLocated(n), confidence: null };
        if (namedAt.has(n.public_key)) c.usedAt = namedAt.get(n.public_key);
        candidates.push(c);
      }

      return Object.assign(entry, { candidates });
    });
  }

  /**
   * Check if the resolver has been initialized with nodes.
   */
  function ready() {
    return nodesList.length > 0;
  }

  /**
   * Load neighbor-graph affinity data.
   * @param {Object} graph - { edges: [{source, target, score, weight}, ...] }
   */
  function setAffinity(graph) {
    affinityMap = {};
    if (!graph || !graph.edges) return;
    for (const e of graph.edges) {
      if (!affinityMap[e.source]) affinityMap[e.source] = {};
      affinityMap[e.source][e.target] = e.score || e.weight || 1;
      if (!affinityMap[e.target]) affinityMap[e.target] = {};
      affinityMap[e.target][e.source] = e.score || e.weight || 1;
    }
  }

  /**
   * Get the affinity score between two pubkeys (0 if not neighbors).
   */
  function getAffinity(pubkeyA, pubkeyB) {
    if (!pubkeyA || !pubkeyB || !affinityMap[pubkeyA]) return 0;
    return affinityMap[pubkeyA][pubkeyB] || 0;
  }

  // #1864: O(1) node-name lookup by FULL pubkey (64-char hex). Returns the
  // node name when a node with this exact public key is known, else null.
  // Used to resolve ANON_REQ source pubkeys to a display name.
  function nameForKey(pubkey) {
    if (!pubkey) return null;
    const n = pubkeyIdx[String(pubkey).toLowerCase()];
    return n && n.name ? n.name : null;
  }

  // #1868: O(1) node lookup by FULL pubkey (64 hex) or by the 8-byte prefix
  // (16 hex) a CONTROL DISCOVER_RESP carries when the request set prefix_only.
  // A shorter hash (src/dest of a message) names the one node of any role that
  // has it, under pathTrust as a hop. Returns null when unknown or ambiguous.
  function nodeForKey(key) {
    if (!key) return null;
    const k = String(key).toLowerCase();
    if (k.length === 16) return pubkeyPrefix8Idx[k] || null;
    if (k.length > 16 || pubkeyIdx[k]) return pubkeyIdx[k] || null;
    if (!trusted(k)) return null;
    const c = nodesList.filter(n => n.public_key.toLowerCase().startsWith(k));
    return c.length === 1 ? c[0] : null;
  }

  return { init, add, certainNode, resolvePath, inferPath, ready, haversineKm, setAffinity, getAffinity, nameForKey, nodeForKey };
})();
