/**
 * Packets list sort: each sortable column orders by the value it shows
 * (buildGroupRowHtml / buildFlatRowHtml), not by fields the API never sends.
 */
'use strict';
const vm = require('vm');
const { loadApiBase } = require('./api-base-sandbox');
const fs = require('fs');
const assert = require('assert');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}
async function atest(name, fn) {
  try { await fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

function makeSandbox() {
  const registeredPages = {};
  const ctx = {
    window: {
      addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
      innerWidth: 1200, PacketFilter: null,
    },
    document: {
      readyState: 'complete',
      createElement: () => ({ id: '', textContent: '', innerHTML: '', className: '', style: {},
        appendChild: () => {}, setAttribute: () => {}, addEventListener: () => {},
        querySelectorAll: () => [], querySelector: () => null,
        classList: { add: () => {}, remove: () => {}, contains: () => false } }),
      head: { appendChild: () => {} }, getElementById: () => null,
      addEventListener: () => {}, removeEventListener: () => {},
      querySelectorAll: () => [], querySelector: () => null, body: { appendChild: () => {} },
    },
    console, Date, Infinity, Math, Array, Object, String, Number, JSON, RegExp,
    Error, TypeError, RangeError, parseInt, parseFloat, isNaN, isFinite,
    encodeURIComponent, decodeURIComponent,
    setTimeout: () => {}, clearTimeout: () => {}, setInterval: () => {}, clearInterval: () => {},
    fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
    performance: { now: () => Date.now() },
    localStorage: (() => { const s = {}; return {
      getItem: k => s[k] || null, setItem: (k, v) => { s[k] = String(v); }, removeItem: k => { delete s[k]; },
    }; })(),
    location: { hash: '' }, history: { replaceState: () => {} },
    CustomEvent: class CustomEvent {}, Map, Set, Promise, URLSearchParams,
    addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
    requestAnimationFrame: (cb) => setTimeout(cb, 0),
    registerPage: (name, handler) => { registeredPages[name] = handler; },
  };
  vm.createContext(ctx);
  loadApiBase(ctx);
  return ctx;
}

function loadInCtx(ctx, file) {
  vm.runInContext(fs.readFileSync(file, 'utf8'), ctx, { filename: file });
  for (const k of Object.keys(ctx.window)) { ctx[k] = ctx.window[k]; }
}

function loadPacketsSandbox() {
  const ctx = makeSandbox();
  loadInCtx(ctx, 'public/payload-labels.js');
  loadInCtx(ctx, 'public/roles.js');
  loadInCtx(ctx, 'public/app.js');
  loadInCtx(ctx, 'public/packet-helpers.js');
  loadInCtx(ctx, 'public/hop-resolver.js');
  vm.runInContext(`
    window.HopDisplay = {
      renderHop: function(h) { return '<span>' + h + '</span>'; },
      _showFromBtn: function() {}
    };
  `, ctx);
  loadInCtx(ctx, 'public/table-sort.js');
  loadInCtx(ctx, 'public/packets.js');
  ctx.fetchAllNodes = () => Promise.resolve({ nodes: [] });
  ctx.api = (path) => Promise.resolve(path === '/observers' ? { observers: [] } : {});
  return ctx;
}

const ctx = loadPacketsSandbox();
const T = ctx._packetsTestAPI;
// Header 0x15 = GRP_TXT flood; path byte 0x01 = one 1-byte hop, 0x41 = two 2-byte hops, 0x81 = one 3-byte hop.
const rows = [
  { hash: 'a', payload_type: 5, raw_hex: '15' + '01' + 'aa' + '0102030405', observation_count: 3, observer_id: 'O2', timestamp: '2026-12-12T10:00:03Z' },
  { hash: 'b', payload_type: 5, raw_hex: '15' + '41' + 'aaaabbbb' + '01', observation_count: 1, observer_id: 'O1', timestamp: '2026-12-12T10:00:01Z' },
  { hash: 'c', payload_type: 5, raw_hex: '15' + '81' + 'aabbcc' + '010203', observation_count: 7, observer_id: 'O3', timestamp: '2026-12-12T10:00:02Z' },
];
T._setObserverMap(new Map([['O1', { iata: 'BRU' }], ['O2', { iata: 'ANR' }], ['O3', { iata: 'LGG' }]]));
function order(col, dir) {
  T._setPackets(rows.map(r => Object.assign({}, r)));
  T._sortBy(col, dir);
  return T._getPackets().map(p => p.hash).join('');
}

test('Size sorts by frame bytes', () => { assert.strictEqual(order('size', 'asc'), 'bac'); });
test('HB sorts by path hash size', () => { assert.strictEqual(order('hb', 'desc'), 'cba'); });
test('Rpt sorts by observation count', () => { assert.strictEqual(order('rpt', 'desc'), 'cab'); });
test('Region sorts by the observer IATA shown', () => { assert.strictEqual(order('region', 'asc'), 'abc'); });

test('HB: TRACE and a row without raw_hex sort as 0, like their dash', () => {
  T._setPackets([
    { hash: 't', payload_type: 9, raw_hex: '26' + '41' + 'aaaabbbb' + '01', timestamp: '2026-12-12T10:00:00Z' },
    { hash: 'n', payload_type: 5, raw_hex: null, timestamp: '2026-12-12T10:00:01Z' },
    { hash: 'x', payload_type: 5, raw_hex: '15' + '01' + 'aa' + '01', timestamp: '2026-12-12T10:00:02Z' },
  ]);
  T._sortBy('hb', 'desc');
  assert.strictEqual(T._getPackets()[0].hash, 'x');
  T._sortBy('size', 'desc');
  assert.strictEqual(T._getPackets()[2].hash, 'n');
});
test('Rpt: a flat row and a single observation sort as their blank cell', () => {
  T._setPackets([
    { hash: 'f', _isObservation: true, observation_count: 9, timestamp: '2026-12-12T10:00:00Z' },
    { hash: 's', observation_count: 1, timestamp: '2026-12-12T10:00:01Z' },
    { hash: 'w', count: 1, timestamp: '2026-12-12T10:00:02Z' },
    { hash: 'g', observation_count: 2, timestamp: '2026-12-12T09:00:00Z' },
  ]);
  T._sortBy('rpt', 'desc');
  // g first; the three blanks tie and fall to the time tiebreak.
  assert.strictEqual(T._getPackets()[0].hash, 'g');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
