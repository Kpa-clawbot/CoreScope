/**
 * Hops in the packet detail pane and the map route view.
 *
 * The detail pane shows one observation's path by position: a prefix seen
 * twice can be two different nodes. A hop has a name only when its node is
 * certain; the candidates of another hop are ranked for the observer that
 * heard the packet (HopResolver.inferPath).
 * Every node here is synthetic.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const { loadApiBase } = require('./api-base-sandbox');
const fs = require('fs');
const vm = require('vm');

let passed = 0, failed = 0;
function assert(cond, msg) {
  if (cond) { passed++; console.log('  ✓ ' + msg); }
  else { failed++; console.error('  ✗ ' + msg); }
}

const pad = s => s + '0'.repeat(64 - s.length);
const OBS = 'OBSERVER0001';
const OTHER = 'OBSERVER0002';
const NODES = [
  { public_key: pad('aa01'), name: 'A-START', role: 'repeater', lat: 40.00, lon: -100 },
  { public_key: pad('b1b1'), name: 'B-MID', role: 'repeater', lat: 40.25, lon: -100 },
  { public_key: pad('aa02'), name: 'A-END', role: 'repeater', lat: 40.50, lon: -100 },
  // Two equidistant candidates for "f3", either side of the B-MID → A-END line.
  { public_key: pad('f300'), name: 'F-WEST', role: 'repeater', lat: 40.375, lon: -100.3 },
  { public_key: pad('f311'), name: 'F-EAST', role: 'repeater', lat: 40.375, lon: -99.7 },
  // The only "56" node is ~1000 km away.
  { public_key: pad('5600'), name: 'FAR-56', role: 'repeater', lat: 49.5, lon: -100 },
  { public_key: pad('6600'), name: 'NO-GPS-66', role: 'repeater', lat: null, lon: null },
];
const pk = name => NODES.find(n => n.name === name).public_key;
const OBSERVERS = [
  { id: OBS, name: 'Obs One', iata: 'TST', lat: 40.6, lon: -100 },
  { id: OTHER, name: 'Obs Two', iata: 'TST', lat: 40.0, lon: -100.1 },
];

// trust: pathTrust.minHashBytesForMapping as /api/config/client would give it.
// The fixtures use 1-byte hops, so the suite runs at 1 unless a case asks for
// the default.
function loadPage(trust = 1) {
  const appended = [];
  // ctx.clock, when set, is what Date.now() returns: the graph refresh TTL.
  class FakeDate extends Date {
    static now() { return ctx.clock != null ? ctx.clock : Date.now(); }
  }
  const ctx = {
    window: { addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {}, innerWidth: 1200, PacketFilter: null, scrollX: 0, scrollY: 0 },
    document: {
      readyState: 'complete',
      createElement: () => ({ id: '', textContent: '', innerHTML: '', className: '', style: {},
        appendChild: () => {}, setAttribute: () => {}, addEventListener: () => {}, remove: () => {},
        querySelectorAll: () => [], querySelector: () => null,
        classList: { add: () => {}, remove: () => {}, contains: () => false } }),
      head: { appendChild: () => {} }, getElementById: () => null,
      addEventListener: () => {}, removeEventListener: () => {},
      querySelectorAll: () => [], querySelector: () => null, body: { appendChild: el => appended.push(el) },
    },
    console, Date: FakeDate, Infinity, Math, Array, Object, String, Number, JSON, RegExp,
    Error, TypeError, RangeError, parseInt, parseFloat, isNaN, isFinite,
    encodeURIComponent, decodeURIComponent,
    setTimeout: () => {}, clearTimeout: () => {}, setInterval: () => {}, clearInterval: () => {},
    fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
    performance: { now: () => Date.now() },
    localStorage: (() => { const st = {}; return {
      getItem: k => st[k] || null, setItem: (k, v) => { st[k] = String(v); }, removeItem: k => { delete st[k]; },
    }; })(),
    location: { hash: '' }, history: { replaceState: () => {} },
    CustomEvent: class CustomEvent {}, Map, Set, Promise, URLSearchParams,
    addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
    requestAnimationFrame: () => {},
    registerPage: () => {},
  };
  vm.createContext(ctx);
  loadApiBase(ctx);
  const loadFile = f => {
    vm.runInContext(fs.readFileSync(REPO_ROOT + '/public/' + f, 'utf8'), ctx, { filename: f });
    for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];
  };
  ['payload-labels.js', 'roles.js', 'app.js', 'packet-helpers.js', 'hop-resolver.js', 'hop-filter.js',
    'hop-display.js', 'packets.js'].forEach(loadFile);
  if (trust != null) ctx.window.PATH_TRUST = trust;
  ctx.apiCalls = [];
  ctx.fetchAllNodes = () => Promise.resolve({ nodes: NODES });
  ctx.api = path => {
    ctx.apiCalls.push(path);
    return Promise.resolve(
      path === '/observers' ? { observers: OBSERVERS }
      : path === '/iata-coords' ? { coords: { TST: { lat: 40.5, lon: -100 } } }
      : path === '/analytics/neighbor-graph' ? (ctx.graphReply ? ctx.graphReply() : { edges: [] })
      : {});
  };
  ctx.appended = appended;
  return ctx;
}

const hopParts = html => html.split('<span class="arrow">→</span>');
const text = html => html.replace(/<[^>]+>/g, '').trim();
const hasBadge = part => /hop-conflict-btn/.test(part);
const panelStub = () => ({ innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} });

// A panel whose hop containers record what is written to them after render,
// as the graph-arrival refresh writes into them in place.
function recordingPanel() {
  const slot = () => {
    const el = { writes: [], dataset: {} };
    Object.defineProperty(el, 'innerHTML', { get() { return this.writes[this.writes.length - 1] || ''; }, set(v) { this.writes.push(v); } });
    return el;
  };
  const els = { '.detail-path-hops': slot(), '.detail-aggregate-hops': slot() };
  const byIdx = [];
  const panel = {
    html: '', els, byIdx,
    addEventListener: () => {},
    querySelector: sel => els[sel] || null,
    querySelectorAll: sel => {
      if (sel !== '.detail-hop-name') return [];
      const n = (panel.html.match(/data-hop-idx="/g) || []).length;
      while (byIdx.length < n) { const el = slot(); el.dataset.hopIdx = String(byIdx.length); byIdx.push(el); }
      return byIdx.slice(0, n);
    },
  };
  Object.defineProperty(panel, 'innerHTML', { get() { return panel.html; }, set(v) { panel.html = v; } });
  return panel;
}
const flush = () => new Promise(r => setImmediate(r));
const rowHtml = (html, dt) => {
  const m = html.match(new RegExp('<dt>' + dt + '</dt><dd>([\\s\\S]*?)</dd>'));
  return m ? m[1] : '';
};

(async () => {
  console.log('\n=== HopDisplay renders the entries ===');
  {
    const ctx = loadPage();
    const H = ctx.HopResolver, HD = ctx.HopDisplay;
    H.init(NODES, { observers: OBSERVERS, iataCoords: { TST: { lat: 40.5, lon: -100 } } });
    const obsPos = { lat: 40.6, lon: -100 };

    const out = H.inferPath(['b1b1', 'f3', 'f300', 'b1b1', '5600', 'f311', '6600', 'e0'], { observer: obsPos, allowRevisit: true });
    const [sure, shared, , , far, , noGps, unknown] = out.map(e => HD.renderHop(e.hop, e));
    assert(text(sure) === 'B-MID' && /hop-link/.test(sure) && !hasBadge(sure), 'a certain hop shows its name and links, without a badge');
    assert(/^f3/.test(text(shared)) && !/F-(WEST|EAST)</.test(shared) && !/hop-link/.test(shared), 'a shared prefix stays a prefix and links to no node');
    assert(hasBadge(shared) && /2 known nodes share this prefix/.test(shared), 'its badge and title give the candidate count');
    assert(/FAR-56/.test(far) && /hop-unreliable-btn/.test(far), 'a name too far from the hops around it carries the warning');
    assert(text(noGps) === 'NO-GPS-66' && /hop-link/.test(noGps), 'a node without GPS keeps its name and link');
    assert(text(unknown) === 'e0' && !hasBadge(unknown) && /no known node/.test(unknown), 'a prefix no node has shows no badge');
    assert(!hasBadge(HD.renderHop('f3', out[1], { badge: false })), 'badge: false leaves the badge out');
    assert(/hop-group/.test(shared) && !/hop-group/.test(sure), 'only a hop with a badge is wrapped with it');
    const one = HD.renderHop('aa', H.resolvePath(['b1b1'], { resolvedPath: [null] })[0]);
    assert(/one known node has this prefix/.test(one) && hasBadge(one), 'a hop the server leaves open says so');

    // The popover reads the badge's data attribute, as a click would.
    const attr = (shared.match(/data-conflict='([^']*)'/) || [])[1] || '';
    const data = attr.replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&');
    ctx.appended.length = 0;
    HD._showFromBtn({ dataset: { conflict: data }, getBoundingClientRect: () => ({ bottom: 0, left: 0 }) });
    const pop = ctx.appended.length ? ctx.appended[0].innerHTML : '';
    assert(/F-WEST/.test(pop) && /F-EAST/.test(pop), 'the popover lists both candidates');
    assert(/\d+%/.test(pop), 'with how well each fits');
  }

  console.log('\n=== packets.js renderPath renders entries by position ===');
  {
    const ctx = loadPage();
    const t = ctx._packetsTestAPI;
    ctx.HopResolver.init(NODES);
    const hops = ['aa01', 'b1b1', 'aa', 'aa02'];
    const entries = ctx.HopResolver.resolvePath(hops);
    const parts = hopParts(t.renderPath(hops, entries)).map(text);
    assert(parts.join() === 'A-START,B-MID,aa 2,A-END', 'names where certain, else the prefix (' + parts.join(' → ') + ')');
    assert(hopParts(t.renderPath(hops, [])).map(text).join() === 'aa01,b1b1,aa,aa02', 'without entries the prefixes show');
    ctx.MC_setHide1ByteHops(true);
    const filtered = hopParts(t.renderPath(hops, entries)).map(text);
    assert(filtered.join() === 'A-START,B-MID,A-END', 'with 1-byte hops hidden, entries stay aligned (' + filtered.join(' → ') + ')');
    ctx.MC_setHide1ByteHops(false);
  }

  console.log('\n=== renderDetail names the hops of the shown observation, not of the packet ===');
  {
    const ctx = loadPage();
    const t = ctx._packetsTestAPI;
    const panel = panelStub();
    // The packet row came from another observer, with another path. The detail
    // must not borrow it.
    const pkt = { id: 7, hash: 'h7', observer_id: OTHER, route_type: 1, payload_type: 5,
      raw_hex: '1503AAB1AA' + 'CC'.repeat(24), path_json: '["aa02","b1b1","aa01"]',
      resolved_path: JSON.stringify([pk('A-END'), pk('B-MID'), pk('A-START')]),
      decoded_json: JSON.stringify({ type: 'CHAN', channel: '#test', sender: 'S', text: 'S: hi' }) };
    const observations = [
      { id: 71, observer_id: OBS, path_json: '["aa","b1b1","aa"]', resolved_path: null, raw_hex: '1503AAB1AA' + 'CC'.repeat(24) },
      { id: 72, observer_id: OTHER, path_json: pkt.path_json, resolved_path: pkt.resolved_path, raw_hex: '1503AAB1AA' + 'CC'.repeat(24) },
    ];
    await t.renderDetail(panel, { packet: pkt, observations }, 71);
    const path = hopParts(rowHtml(panel.innerHTML, 'Path')).map(text);
    assert(path.length === 3, 'the Path row shows the observation\'s 3 hops');
    assert(/aa 2$/.test(path[0]) && path[1] === 'B-MID' && /^aa 2/.test(path[2]),
      'only its certain hop has a name (' + path.join(' → ') + ')');
    assert(/Hop 0 — [\s\S]*AA/.test(panel.innerHTML) && /Hop 1 — [\s\S]*B-MID/.test(panel.innerHTML),
      'the byte breakdown names each hop by position');
    assert(ctx.apiCalls.filter(p => p === '/analytics/neighbor-graph').length === 1, 'the neighbour graph is fetched once');

    const agg = (panel.innerHTML.match(/Longest observed path:([\s\S]*?)<\/div>/) || [])[1] || '';
    const aggHops = hopParts(agg).map(text);
    assert(/A-END/.test(aggHops[0] || '') && /A-START/.test(aggHops[2] || ''),
      'the aggregate row keeps the packet\'s own server-resolved path (' + aggHops.join(' → ') + ')');

    await t.renderDetail(panel, { packet: pkt, observations }, 71);
    assert(ctx.apiCalls.filter(p => p === '/analytics/neighbor-graph').length === 1, 'a second render reuses it');
  }

  console.log('\n=== packet detail uses the selected observation\'s radio ===');
  {
    const { _packetsTestAPI: api } = loadPage();
    const panel = panelStub();
    const primary = '869.525,62.5,7,5';
    const secondary = '915,125,9,5';
    // Older servers put the radio only in packet.observations. Its order may differ.
    const packet = { id: 7, hash: 'h7', path_json: '[]', radio: primary, observations: [
      { id: 12, radio: secondary }, { id: 11, radio: secondary }, { id: 13, radio: primary },
    ] };
    const observations = [{ id: 11, radio: primary }, { id: '12' }, { id: 13, radio: null }, { id: 14 }];
    const selectedRadio = () => {
      const field = panel.innerHTML.match(/<dd data-testid="detail-radio"[^>]*>([^<]*)<\/dd>/);
      return field ? field[1] : null;
    };
    for (const [id, radio] of [[11, primary], [12, secondary], [13, null], [14, null]]) {
      await api.renderDetail(panel, { packet, observations }, id);
      assert(selectedRadio() === radio, 'observation ' + id + ' shows its own radio or explicit unknown');
    }
    await api.renderDetail(panel, { packet, observations: [{ id: 14 }] }, 14);
    assert(selectedRadio() === primary, 'a sole legacy row may use the packet radio');
  }

  console.log('\n=== renderDetail does not wait for the neighbour graph ===');
  {
    const ctx = loadPage();
    const t = ctx._packetsTestAPI;
    let landGraph;
    ctx.graphReply = () => new Promise(res => { landGraph = res; });
    const raw = '1503B1F3AA' + 'CC'.repeat(24);
    const pkt = { id: 8, hash: 'h8', observer_id: OBS, route_type: 1, payload_type: 5, raw_hex: raw,
      path_json: '["b1","f3","aa"]', decoded_json: JSON.stringify({ type: 'CHAN', channel: '#test', sender: 'S', text: 'S: hi' }) };
    const observations = [
      { id: 81, observer_id: OBS, path_json: '["b1","f3","aa"]', raw_hex: raw },
      { id: 82, observer_id: OBS, path_json: '["aa"]', raw_hex: '1501AA' + 'CC'.repeat(24) },
    ];
    const panel = recordingPanel();
    const done = t.renderDetail(panel, { packet: pkt, observations }, 81).then(() => 'rendered');
    const raced = await Promise.race([done, new Promise(r => setTimeout(() => r('waited'), 1000))]);
    assert(raced === 'rendered', 'the pane renders while the graph is still loading (' + raced + ')');
    const before = hopParts(rowHtml(panel.html, 'Path')).map(text);
    assert(before.length === 3 && /^f3/.test(before[1]), '"f3" is shared, so it has no name (' + before.join(' → ') + ')');
    assert(/class="detail-path-hops"/.test(panel.html) && /data-hop-idx="1"/.test(panel.html), 'the hop rows are marked for an in-place refresh');

    landGraph({ edges: [{ source: pk('B-MID'), target: pk('F-EAST'), score: 1 }] });
    await flush();
    const path = panel.els['.detail-path-hops'];
    assert(path.writes.length === 1, 'when the graph lands, the Path row is redrawn once (' + path.writes.length + ')');
    // The candidates in the badge, best fit first.
    const ranked = html => JSON.parse((hopParts(html)[1].match(/data-conflict='([^']*)'/) || [])[1].replace(/&quot;/g, '"')).candidates;
    const was = ranked(rowHtml(panel.html, 'Path')), now = ranked(path.innerHTML);
    assert(now[0].name === 'F-EAST' && now[0].confidence > was.find(c => c.name === 'F-EAST').confidence,
      'with the graph, the linked candidate ranks first');
    assert(/^f3/.test(text(hopParts(path.innerHTML)[1])), 'and the hop still has no name');
    assert(/F-EAST/.test(panel.byIdx[1].innerHTML), 'the byte breakdown row for hop 1 is redrawn too');
    assert(panel.els['.detail-aggregate-hops'].writes.length === 1, 'and so is the aggregate row');

    await t.renderDetail(panel, { packet: pkt, observations }, 81);
    await flush();
    assert(path.writes.length === 1, 'once a graph is loaded, a render schedules no second pass');
  }

  console.log('\n=== a late graph never overwrites a newer render of the same panel ===');
  {
    const ctx = loadPage();
    const t = ctx._packetsTestAPI;
    let landGraph;
    ctx.graphReply = () => new Promise(res => { landGraph = res; });
    const raw = '1503B1F3AA' + 'CC'.repeat(24);
    const pkt = { id: 9, hash: 'h9', observer_id: OBS, route_type: 1, payload_type: 5, raw_hex: raw,
      path_json: '["b1","f3","aa"]', decoded_json: JSON.stringify({ type: 'CHAN', channel: '#test', sender: 'S', text: 'S: hi' }) };
    const observations = [
      { id: 91, observer_id: OBS, path_json: '["b1","f3","aa"]', raw_hex: raw },
      { id: 92, observer_id: OBS, path_json: '["aa"]', raw_hex: '1501AA' + 'CC'.repeat(24) },
    ];
    const panel = recordingPanel();
    await t.renderDetail(panel, { packet: pkt, observations }, 91);
    // The reader clicks the other observation before the graph arrives.
    await t.renderDetail(panel, { packet: pkt, observations }, 92);
    landGraph({ edges: [{ source: pk('B-MID'), target: pk('F-EAST'), score: 1 }] });
    await flush();
    const writes = panel.els['.detail-path-hops'].writes;
    assert(!writes.some(w => /B-MID|F-(WEST|EAST)/.test(w)), 'the first render\'s refresh is dropped (' + writes.length + ' writes)');
    assert(writes.length === 1 && /^aa/.test(text(writes[0])), 'only the shown observation is redrawn');
  }

  console.log('\n=== the neighbour graph is refreshed after the api() TTL ===');
  {
    const ctx = loadPage();
    ctx.clock = 1000000;
    const calls = () => ctx.apiCalls.filter(p => p === '/analytics/neighbor-graph').length;
    assert(ctx.hasHopAffinity() === false, 'no graph before the first load');
    await ctx.ensureHopAffinity();
    await ctx.ensureHopAffinity();
    assert(calls() === 1 && ctx.hasHopAffinity(), 'loaded once, then reused');
    ctx.clock += 299 * 1000;
    await ctx.ensureHopAffinity();
    assert(calls() === 1, 'still reused just inside 5 minutes');
    ctx.clock += 2 * 1000;
    let landRefresh;
    ctx.graphReply = () => new Promise(res => { landRefresh = res; });
    const refresh = ctx.ensureHopAffinity();
    assert(calls() === 2, 'refetched once 5 minutes have passed');
    assert(ctx.hasHopAffinity(), 'the previous graph stays in use while the refresh is in flight');
    landRefresh({ edges: [] });
    assert(await refresh === true, 'the refresh reports that a graph landed');
    ctx.clock += 301 * 1000;
    ctx.graphReply = () => Promise.reject(new Error('offline'));
    assert(await ctx.ensureHopAffinity() === false, 'a failed refresh reports false');
    assert(ctx.hasHopAffinity(), 'and keeps the graph it had');
    ctx.graphReply = null;
    await ctx.ensureHopAffinity();
    assert(calls() === 4, 'the next call retries');
  }

  console.log('\n=== shared helpers for the map route view ===');
  {
    const ctx = loadPage();
    ctx.HopResolver.init(NODES, { observers: OBSERVERS, iataCoords: {} });
    const path = JSON.stringify(['b1b1', 'f300', '5600', '6600', 'aa', 'e0']);
    const entries = ctx.packetHopEntries({ payload_type: 5, path_json: path });
    assert(entries.map(e => e.name || e.hop).join() === 'B-MID,F-WEST,FAR-56,NO-GPS-66,aa,e0', 'packetHopEntries names the certain hops of a packet row');
    const byServer = ctx.packetHopEntries({ payload_type: 5, path_json: '["aa01","b1b1"]', resolved_path: JSON.stringify([pk('A-START'), null]) });
    assert(byServer[0].name === 'A-START' && byServer[1].name === null, 'a null in its resolved_path leaves the hop open');
    const advert = ctx.packetHopEntries({ payload_type: 4, path_json: '["b1b1","66"]', decoded_json: JSON.stringify({ pubKey: pk('B-MID') }) });
    assert(advert[0].name === null && advert[1].name === 'NO-GPS-66', 'the sender of an advert is no hop of it');
    const atDefault = loadPage(null);
    atDefault.HopResolver.init(NODES, { observers: OBSERVERS, iataCoords: {} });
    const advertDefault = atDefault.packetHopEntries({ payload_type: 4, path_json: '["b1b1","66"]', decoded_json: JSON.stringify({ pubKey: pk('B-MID') }) });
    assert(advertDefault[1].name === null, 'at the default pathTrust (2) a 1-byte hop names nobody');
    const text2 = ctx.packetHopEntries({ payload_type: 2, path_json: '["b1b1"]', decoded_json: JSON.stringify({ pubKey: pk('B-MID') }) });
    assert(text2[0].name === 'B-MID', 'other payloads do not prove their sender');

    const route = entries.map(e => ctx.routeHopFromInferred(e));
    assert(route[0].resolved === true && route[0].lat === 40.25 && route[0].name === 'B-MID' && route[0].role === 'repeater', 'a certain hop with a position is placed');
    assert(route[2].resolved === false && route[2].unreliable === true && route[2].lat === undefined, 'an unreliable one is not');
    assert(route[3].resolved === false && route[3].gpsless === true && route[3].name === 'NO-GPS-66', 'nor one without GPS, which keeps its name');
    assert(route[4].resolved === false && route[4].pubkey === 'aa' && route[4].candidateCount === 2, 'a shared prefix becomes a placeholder with its candidate count');

    let loads = 0;
    const empty = loadPage();
    assert(empty.packetHopEntries({ payload_type: 5, path_json: path }).length === 0, 'no entries before the nodes are loaded');
    empty.fetchAllNodes = q => { loads++; assert(q === '', 'ensureHopResolver asks for every node'); return Promise.resolve({ nodes: NODES }); };
    await Promise.all([empty.ensureHopResolver(), empty.ensureHopResolver()]);
    await empty.ensureHopResolver();
    assert(loads === 1 && empty.HopResolver.ready(), 'once');
    empty.clock = Date.now() + 11 * 60 * 1000;
    empty.fetchAllNodes = () => { loads++; return Promise.resolve({ nodes: NODES.concat([{ public_key: pad('b1b1ff'), name: 'B-NEW', role: 'repeater' }]) }); };
    await empty.ensureHopResolver();
    assert(empty.HopResolver.certainNode('b1b1').name === 'B-MID', 'after 10 minutes it loads again without making the caller wait');
    await flush();
    assert(loads === 2 && empty.HopResolver.certainNode('b1b1') === null, 'and a new relay then takes the name of its prefix away');
    empty.clock += 11 * 60 * 1000;
    empty.fetchAllNodes = () => { loads++; return Promise.reject(new Error('offline')); };
    await empty.ensureHopResolver();
    await flush();
    await empty.ensureHopResolver();
    await flush();
    assert(loads === 3 && empty.HopResolver.ready(), 'a failed reload keeps the list and waits for the next round');
  }

  console.log('\n=== a TRACE route may revisit a node (#2520) ===');
  {
    const ctx = loadPage();
    // C-ONLY is the one "c7" node, ~13 km from B-MID.
    const nodes = NODES.concat([{ public_key: pad('c700'), name: 'C-ONLY', role: 'repeater', lat: 40.25, lon: -99.85 }]);
    ctx.HopResolver.init(nodes, { observers: OBSERVERS, iataCoords: {} });
    const obs = { observer_id: OBS, path_json: '["c7","b1b1","c7"]', resolved_path: null };
    const names = es => es.map(e => e.name || e.hop).join(' → ');
    const trace = ctx.inferObservationPath(obs, { lat: 40.6, lon: -100 }, null, { payload_type: 9 });
    assert(trace[0].name === 'C-ONLY' && trace[2].name === 'C-ONLY' && !trace.some(e => e.unreliable),
      'inferObservationPath lets a TRACE (payload_type 9) visit a node twice (' + names(trace) + ')');
    const txt = ctx.inferObservationPath(obs, { lat: 40.6, lon: -100 }, null, { payload_type: 2 });
    assert(txt[0].name === 'C-ONLY' && txt[2].name === null,
      'any other payload type keeps one visit per node (' + names(txt) + ')');
  }

  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})();
