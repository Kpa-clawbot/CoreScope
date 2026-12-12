/* Observer uptime labels: the list's first-seen age is not called "Uptime"
 * (the detail page uses that name for the device uptime from its status). */
'use strict';
const fs = require('fs');
const assert = require('assert');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

const list = fs.readFileSync('public/observers.js', 'utf8');
const detail = fs.readFileSync('public/observer-detail.js', 'utf8');

test('list column for the first-seen age is "Known for", not "Uptime"', () => {
  assert.ok(/data-sort-key="uptime"[^>]*>Known for<\/th>/.test(list), 'column header');
  assert.ok(!/>Uptime<\/th>/.test(list), 'no Uptime column left in the list');
});

test('list side pane says "Known for" for the first-seen age', () => {
  assert.ok(list.includes("'<dt>Known for</dt><dd>' + uptimeStr(o.first_seen)"), 'side pane');
  assert.ok(!list.includes('<dt>Uptime</dt>'), 'no Uptime line left in the side pane');
});

test('detail Uptime card says it is the device uptime from its status', () => {
  assert.ok(/title="Device uptime from its last status message">Uptime</.test(detail));
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed === 0 ? 0 : 1);
