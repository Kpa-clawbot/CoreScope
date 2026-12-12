/* Observer uptime labels: the list's first-seen age is not called "Uptime",
 * and the detail page's device uptime shows a dash when it is unknown
 * instead of 0. */
'use strict';
const fs = require('fs');
const assert = require('assert');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

const detail = fs.readFileSync('public/observer-detail.js', 'utf8');
const m = detail.match(/>Uptime<\/div>\s*<div class="stat-value">\$\{([\s\S]*?)\}<\/div>/);

test('detail Uptime card expression found', () => assert.ok(m, 'uptime stat-value not found'));

if (m) {
  const render = new Function('obs', 'formatDuration', 'return ' + m[1] + ';');
  const fmt = s => s + 's';
  test('unknown uptime shows a dash, not 0', () => {
    assert.strictEqual(render({}, fmt), '—');
    assert.strictEqual(render({ uptime_secs: null }, fmt), '—');
  });
  test('non-numeric uptime shows a dash', () => assert.strictEqual(render({ uptime_secs: 'x' }, fmt), '—'));
  test('known uptime is formatted, including 0', () => {
    assert.strictEqual(render({ uptime_secs: 3600 }, fmt), '3600s');
    assert.strictEqual(render({ uptime_secs: 0 }, fmt), '0s');
  });
}

const list = fs.readFileSync('public/observers.js', 'utf8');
test('list column for the first-seen age is "Known for", not "Uptime"', () => {
  assert.ok(/data-sort-key="uptime"[^>]*>Known for<\/th>/.test(list), 'column header');
  assert.ok(list.includes("'<dt>Known for</dt><dd>' + uptimeStr(o.first_seen)"), 'side pane');
  assert.ok(!/>Uptime<\/th>/.test(list) && !list.includes('<dt>Uptime</dt>'), 'no Uptime label left in the list');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed === 0 ? 0 : 1);
