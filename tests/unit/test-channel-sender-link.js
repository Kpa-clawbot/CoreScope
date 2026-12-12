/**
 * A name in packet text (a channel sender) names a node only when exactly one
 * node has that name: window.pickNodeByName / nodeByNamePath (public/roles.js),
 * used by the Channels page (lookupNode) and the packet detail (packets.js).
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const assert = require('assert');

let apiCalls = [];
let apiReply = { nodes: [] };

// channels.js references many DOM globals only at call time; load it in a
// tolerant sandbox after roles.js, which defines the shared helpers.
const noop = () => {};
const fakeEl = { addEventListener: noop, querySelector: () => fakeEl, classList: { add: noop, remove: noop, toggle: noop, contains: () => false }, appendChild: noop, removeChild: noop, setAttribute: noop, getAttribute: () => null, textContent: '', innerHTML: '', style: {}, dataset: {} };
const doc = {
  readyState: 'complete', createElement: () => ({ ...fakeEl }), head: fakeEl, body: fakeEl,
  getElementById: () => null, querySelector: () => null, querySelectorAll: () => [],
  addEventListener: noop,
};
const win = { addEventListener: noop };
const ctx = {
  window: win, document: doc, console, Date, Math, JSON, Set, Map, Array, Object, Promise, Response: function () {}, Error,
  setTimeout, clearTimeout, setInterval, clearInterval,
  history: { replaceState: noop, pushState: noop },
  location: { hash: '', href: '', pathname: '/' },
  navigator: { userAgent: 'node' },
  // Stub out helpers channels.js references at top-level eval (none, but
  // belt-and-braces against globals referenced inside the IIFE body).
  RegionFilter: { getRegionParam: () => '' },
  api: (url) => { apiCalls.push(url); return Promise.resolve(apiReply); },
  CLIENT_TTL: {},
  ChannelDecrypt: undefined,
  truncate: (s) => s,
  formatHashHex: (h) => String(h),
  channelDisplayName: (c) => c && c.name,
  escapeHtml: (s) => String(s),
  getSenderColor: () => '#000',
  fetch: () => Promise.resolve({ json: () => Promise.resolve({}) }),
};
vm.createContext(ctx);
ctx.window.window = ctx.window;
ctx.window.document = doc;
try { vm.runInContext(fs.readFileSync('public/roles.js', 'utf8'), ctx); } catch (e) { /* DOM-only setup */ }
const pick = ctx.window.pickNodeByName;
const pathOf = ctx.window.nodeByNamePath;
ctx.pickNodeByName = pick;
ctx.nodeByNamePath = pathOf;
try { vm.runInContext(fs.readFileSync('public/channels.js', 'utf8'), ctx); } catch (e) { /* DOM-only setup */ }
const lookup = ctx.window._channelsLookupNodeForTest;
const sameName = ctx.window._channelsSameNameForTest;
if (typeof pick !== 'function' || typeof pathOf !== 'function' || typeof lookup !== 'function') {
  console.error('FATAL: pickNodeByName / nodeByNamePath / _channelsLookupNodeForTest not exported');
  process.exit(2);
}

let passed = 0, failed = 0;
const pending = [];
function test(name, fn) {
  const run = Promise.resolve().then(fn).then(
    () => { passed++; console.log('  \u2705 ' + name); },
    (e) => { failed++; console.log('  \u274c ' + name + ': ' + e.message); });
  pending.push(run);
}

const n = (name, pk) => ({ name: name, public_key: pk });

console.log('\n=== name in packet text -> node: exact and unique only ===');

test('one node with the exact name is linked', () => {
  const r = pick([n('Bob', 'b1'), n('Bobby', 'b2')], 'Bob');
  assert.strictEqual(r.node && r.node.public_key, 'b1');
  assert.strictEqual(r.same, 1);
});

test('two nodes with the exact name: no link, count kept', () => {
  const r = pick([n('Bob', 'b1'), n('Bob', 'b2')], 'Bob');
  assert.strictEqual(r.node, null);
  assert.strictEqual(r.same, 2);
});

test('a partial name never links', () => {
  const r = pick([n('Bobby', 'b2'), n('Bob the Builder', 'b3')], 'Bob');
  assert.strictEqual(r.node, null);
  assert.strictEqual(r.same, 0);
});

test('never the first search hit', () => {
  assert.strictEqual(pick([n('Alice', 'a1')], 'Bob').node, null);
});

test('case-sensitive match first, then one ignoring case', () => {
  assert.strictEqual(pick([n('bob', 'b4'), n('Bob', 'b1')], 'Bob').node.public_key, 'b1');
  assert.strictEqual(pick([n('BOB', 'b5')], 'Bob').node.public_key, 'b5');
  assert.strictEqual(pick([n('BOB', 'b5'), n('bob', 'b4')], 'Bob').node, null);
});

test('surrounding spaces in the text name are ignored, as the server trims q', () => {
  assert.strictEqual(pick([n('Bob', 'b1')], ' Bob ').node.public_key, 'b1');
  assert.strictEqual(pathOf(' Bob & co '), '/nodes/search?exact=1&q=Bob%20%26%20co');
});

test('empty and missing input', () => {
  assert.strictEqual(pick([], 'Bob').node, null);
  assert.strictEqual(pick(undefined, 'Bob').node, null);
  assert.strictEqual(pick([null, n(null, 'x')], 'Bob').node, null);
});

test('Channels lookup asks for exact names and keeps the shared-name count', async () => {
  apiCalls = [];
  apiReply = { nodes: [n('Carol', 'c1'), n('Carol', 'c2')] };
  assert.strictEqual(await lookup('Carol'), null);
  assert.deepStrictEqual(apiCalls, ['/nodes/search?exact=1&q=Carol']);
  assert.strictEqual(sameName('Carol'), 2);
  apiReply = { nodes: [n('Dave', 'd1')] };
  assert.strictEqual((await lookup('Dave')).public_key, 'd1');
  assert.strictEqual(sameName('Dave'), 1);
});

test('packet detail uses the same helper at both sender lookups', () => {
  const src = fs.readFileSync('public/packets.js', 'utf8');
  assert.strictEqual((src.match(/api\(nodeByNamePath\(senderName\)/g) || []).length, 2);
  assert.strictEqual((src.match(/pickNodeByName\(/g) || []).length, 2);
  assert.ok(!/nodes\/search\?q=\$\{encodeURIComponent\(senderName\)\}/.test(src), 'no loose sender search left');
});

Promise.all(pending).then(() => {
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed === 0 ? 0 : 1);
});
