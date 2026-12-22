/* test-observer-role.js: the role an observer reports in its /status (#2733).
 * Runs observerRoleLabel from the real roles.js; the column and the card are
 * covered in a browser by tests/e2e/test-issue-1639-observers-sort-e2e.js.
 */
'use strict';
const path = require('path');
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

const src = fs.readFileSync(path.resolve(__dirname, '../../public/roles.js'), 'utf8');
const noop = () => {};
const ctx = {
  console, setTimeout: noop, setInterval: noop, clearTimeout: noop, addEventListener: noop, dispatchEvent: noop,
  CSApi: { fetch: () => new Promise(noop) }, fetch: () => new Promise(noop),
  localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  document: { addEventListener: noop, readyState: 'loading', documentElement: {}, getElementById: () => null, querySelector: () => null },
  getComputedStyle: () => ({ getPropertyValue: () => '' }), matchMedia: () => ({ matches: false, addEventListener: noop }),
};
ctx.window = ctx;
vm.createContext(ctx);
vm.runInContext(src, ctx);

let failed = 0;
function test(name, fn) {
  try { fn(); console.log(`  ✓ ${name}`); }
  catch (e) { failed++; console.log(`  ✗ ${name}\n    ${e.message}`); }
}

console.log('── Observer role label (#2733) ──');
test('the three firmware roles have a label', () => {
  assert.strictEqual(ctx.observerRoleLabel('repeater'), 'Repeater');
  assert.strictEqual(ctx.observerRoleLabel('room_server'), 'Room server');
  assert.strictEqual(ctx.observerRoleLabel('companion'), 'Companion');
});
test('no reported role is Unknown', () => {
  for (const v of [null, undefined, '']) assert.strictEqual(ctx.observerRoleLabel(v), 'Unknown');
});
test('any other value is shown as sent', () => {
  assert.strictEqual(ctx.observerRoleLabel('sensor'), 'sensor');
  assert.strictEqual(ctx.observerRoleLabel('constructor'), 'constructor');
});
process.exit(failed === 0 ? 0 : 1);
