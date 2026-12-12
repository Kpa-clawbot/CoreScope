/* Observer analytics timeline labels: local time from the bucket start, a
 * date on labels that would repeat, the server label only as fallback. Runs
 * the real public/observer-detail.js in a vm context. */
'use strict';
process.env.TZ = 'Europe/Brussels';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

const ctx = {
  window: { addEventListener: () => {}, dispatchEvent: () => {} },
  document: { readyState: 'complete', getElementById: () => null, addEventListener: () => {},
    querySelectorAll: () => [], querySelector: () => null, createElement: () => ({}), head: { appendChild: () => {} } },
  console, Date, Math, Array, Object, String, Number, Boolean, JSON, isNaN,
  setInterval: () => 0, clearInterval: () => {}, setTimeout: () => 0,
  encodeURIComponent, decodeURIComponent,
  registerPage: () => {}, Chart: { defaults: {}, register: () => {} },
  getComputedStyle: () => ({ getPropertyValue: () => '' }),
};
ctx.window.window = ctx.window;
vm.createContext(ctx);
vm.runInContext(fs.readFileSync('public/observer-detail.js', 'utf8'), ctx);
const L = ctx.window.ObserverDetailBucketLabels;

const b = (iso, label) => ({ bucket: iso, label: label, count: 1 });

test('helper is exported', () => assert.ok(L && typeof L.labels === 'function'));

test('24 h: local hour, not UTC (Brussels is UTC+1 in March)', () => {
  assert.deepStrictEqual(Array.from(L.labels([b('2026-03-04T10:00:00Z', '10:00'), b('2026-03-04T11:00:00Z', '11:00')], 1)), ['11:00', '12:00']);
});

test('24 h: the partial first bucket and the current one get their dates', () => {
  const got = Array.from(L.labels([b('2026-03-04T10:00:00Z'), b('2026-03-04T11:00:00Z'), b('2026-03-05T10:00:00Z')], 1));
  assert.deepStrictEqual(got, ['Mar 04 11:00', '12:00', 'Mar 05 11:00']);
});

test('7 days: weekday and local hour; a repeat gets its date', () => {
  const got = Array.from(L.labels([b('2026-03-04T08:00:00Z'), b('2026-03-11T08:00:00Z')], 7));
  assert.deepStrictEqual(got, ['Mar 04 09:00', 'Mar 11 09:00']);
  assert.deepStrictEqual(Array.from(L.labels([b('2026-03-04T08:00:00Z')], 7)), ['Wed 09:00']);
});

test('30 days: local date', () => {
  assert.deepStrictEqual(Array.from(L.labels([b('2026-03-04T00:00:00Z')], 30)), ['Mar 04']);
});

test('without a bucket start: the server label', () => {
  assert.deepStrictEqual(Array.from(L.labels([{ label: '10:00', count: 1 }], 1)), ['10:00']);
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed === 0 ? 0 : 1);
