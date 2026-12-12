/**
 * Clock Health filter buttons count every severity (No Clock and Bimodal
 * included), and the worst-first sort ranks no_clock first: its order is 0,
 * so `SKEW_SEVERITY_ORDER[s] || 9` sent it last. Helpers in public/roles.js.
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const { loadApiBase } = require('./api-base-sandbox');

const noop = () => {};
const fakeEl = { addEventListener: noop, querySelector: () => null, classList: { add: noop, remove: noop, toggle: noop, contains: () => false }, appendChild: noop, setAttribute: noop, getAttribute: () => null, style: {}, dataset: {} };
const win = { addEventListener: noop };
const ctx = {
  window: win, console, Date, Math, JSON, Set, Map, Array, Object, Promise, Error,
  setTimeout, clearTimeout, setInterval, clearInterval,
  document: { readyState: 'complete', createElement: () => ({ ...fakeEl }), head: fakeEl, body: fakeEl, documentElement: fakeEl, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener: noop },
  location: { hash: '', href: '', pathname: '/' },
  navigator: { userAgent: 'node' },
  localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  getComputedStyle: () => ({ getPropertyValue: () => '' }),
  fetch: () => new Promise(noop),
};
vm.createContext(ctx);
loadApiBase(ctx);
vm.runInContext(fs.readFileSync(path.join(__dirname, '..', '..', 'public', 'roles.js'), 'utf8'), ctx);
const w = ctx.window;

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✓ ' + name); } catch (e) { failed++; console.log('  ✗ ' + name + ': ' + e.message); }
}

test('every severity is counted, no_clock and bimodal_clock included', () => {
  const nodes = ['ok', 'ok', 'warning', 'critical', 'absurd', 'bimodal_clock', 'no_clock', 'no_clock', 'no_clock', 'mystery']
    .map((severity) => ({ severity }));
  assert.deepStrictEqual(JSON.parse(JSON.stringify(w.countSkewSeverities(nodes))),
    { no_clock: 3, bimodal_clock: 1, absurd: 1, critical: 1, warning: 1, ok: 2 });
  assert.deepStrictEqual(JSON.parse(JSON.stringify(w.countSkewSeverities([]))),
    { no_clock: 0, bimodal_clock: 0, absurd: 0, critical: 0, warning: 0, ok: 0 });
});

test('worst-first sort puts no_clock first and unknown severities last', () => {
  const sorted = ['ok', 'mystery', 'no_clock', 'warning', 'bimodal_clock', 'absurd', 'critical']
    .sort((a, b) => w.skewSeverityRank(a) - w.skewSeverityRank(b));
  assert.deepStrictEqual(sorted, ['no_clock', 'bimodal_clock', 'absurd', 'critical', 'warning', 'ok', 'mystery']);
});

test('the Clock Health tab uses both helpers and offers a Bimodal filter', () => {
  const src = fs.readFileSync(path.join(__dirname, '..', '..', 'public', 'analytics.js'), 'utf8');
  const tab = src.slice(src.indexOf('async function renderClockHealthTab'));
  assert.ok(/window\.countSkewSeverities\(data\)/.test(tab), 'counts via countSkewSeverities');
  assert.ok(/window\.skewSeverityRank\(a\.severity\) - window\.skewSeverityRank\(b\.severity\)/.test(tab), 'sorts via skewSeverityRank');
  assert.ok(/var filters = \['all', 'ok', 'warning', 'critical', 'absurd', 'bimodal_clock', 'no_clock'\]/.test(tab), 'bimodal_clock filter');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
