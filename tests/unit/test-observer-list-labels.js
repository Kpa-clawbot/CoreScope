/* Observer list and detail labels say what they show: the first-seen age is
 * not "Uptime", last_seen (any message) is not "Last Status", and the
 * per-hour count of observation reports is not "Packets/Hour". */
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

test('last_seen is labelled "Last Message" (any message advances it)', () => {
  assert.ok(/data-sort-key="last_seen"[^>]*>Last Message<\/th>/.test(list), 'column header');
  assert.ok(list.includes("'<dt>Last message</dt><dd>' + timeAgo(o.last_seen)"), 'side pane');
  assert.ok(/>Last Message<\/div>/.test(detail) && !detail.includes('Last Status Update'), 'detail card');
  assert.ok(!/>Last Status</.test(list) && !list.includes('<dt>Last status</dt>'), 'no Last Status left');
});

test('the per-hour count is labelled "Reports/Hour" (observation rows)', () => {
  assert.ok(/data-sort-key="packets_hour"[^>]*>Reports\/Hour<\/th>/.test(list), 'column header');
  assert.ok(list.includes("'<dt>Reports/hr</dt><dd>' + pkts"), 'side pane');
  assert.ok(/>Reports\/Hour<\/div>/.test(detail), 'detail card');
  assert.ok(!/>Packets\/Hour</.test(list + detail) && !list.includes('<dt>Packets/hr</dt>'), 'no Packets/Hour left');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed === 0 ? 0 : 1);
