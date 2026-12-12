/**
 * Channel message sender -> node link (pickSenderNode in public/channels.js):
 * a channel sender is a name in the message text, not verified by the
 * firmware, so it links only to the one node with exactly that name.
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const assert = require('assert');

// channels.js is large and references many DOM/globals it expects only at
// call time. The merge helper itself touches none of them. We load the
// file inside a tolerant sandbox; if any IIFE init fails on missing DOM,
// we still grab the helper if it was exported before the failure.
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
  api: () => Promise.resolve({ messages: [] }),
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
try {
  vm.runInContext(fs.readFileSync('public/channels.js', 'utf8'), ctx);
} catch (e) {
  // Some downstream code may throw — that's fine as long as the merge
  // helper was exported before the throw.
}

const pick = ctx.window._channelsPickSenderNodeForTest;
if (typeof pick !== 'function') {
  console.error('FATAL: _channelsPickSenderNodeForTest not exported by channels.js');
  process.exit(2);
}

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

const n = (name, pk) => ({ name: name, public_key: pk });

console.log('\n=== channel sender -> node: exact and unique only ===');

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

test('empty and missing input', () => {
  assert.strictEqual(pick([], 'Bob').node, null);
  assert.strictEqual(pick(undefined, 'Bob').node, null);
  assert.strictEqual(pick([null, n(null, 'x')], 'Bob').node, null);
});

test('lookup asks the server for exact names', () => {
  const src = fs.readFileSync('public/channels.js', 'utf8');
  assert.ok(src.includes("api('/nodes/search?exact=1&q=' + encodeURIComponent(name)"), 'exact=1 in the lookup');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed === 0 ? 0 : 1);
