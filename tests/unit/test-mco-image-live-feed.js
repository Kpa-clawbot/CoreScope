/**
 * Live feed labels for MCOimg chat pictures (public/live.js feedText).
 *
 * The feed shows "Alice: [Image]" instead of a picture's Base91 text. live.js
 * is too DOM-heavy to load whole, so feedText is extracted and run against the
 * real public/mco-image.js, and every feed render site is checked to use it.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

let passed = 0, failed = 0;
function assert(cond, msg) {
  if (cond) { passed++; console.log('  ✅ ' + msg); }
  else { failed++; console.error('  ❌ ' + msg); }
}

const src = fs.readFileSync(path.join(REPO_ROOT, 'public/live.js'), 'utf8');
const IMG = 'im3:g/5WjAL`NA'; // 4x2 v3 fixture (test-fixtures/mcoimg)

const m = src.match(/function feedText\(text\) \{[\s\S]*?\n {2}\}/);
assert(m != null, 'live.js defines feedText(text)');

const ctx = { console };
ctx.window = ctx;
vm.createContext(ctx);
vm.runInContext(fs.readFileSync(path.join(REPO_ROOT, 'public/mco-image.js'), 'utf8'), ctx);
if (m) vm.runInContext(m[0] + '\nwindow.feedText = feedText;', ctx);
const feedText = ctx.feedText || (() => null);

assert(feedText('Alice: ' + IMG) === 'Alice: [Image]', 'a picture with a sender reads "Alice: [Image]"');
assert(feedText(IMG) === '[Image]', 'a bare picture reads "[Image]"');
assert(feedText('Alice: hello') === 'Alice: hello', 'plain text is unchanged');
assert(feedText('NodeName') === 'NodeName', 'advert names are unchanged');

// Without mco-image.js loaded the feed still shows the original text.
const bare = { window: {} };
vm.createContext(bare);
if (m) vm.runInContext(m[0] + '\nwindow.feedText = feedText;', bare);
assert(bare.window.feedText && bare.window.feedText('Alice: ' + IMG) === 'Alice: ' + IMG,
  'without CSMcoImage the text passes through');

// Every feed item and the feed detail card label the text before truncating it.
const rawSites = src.match(/const text = payload\.text \|\|/g) || [];
const labelledSites = src.match(/const text = feedText\(payload\.text \|\|/g) || [];
assert(rawSites.length === 0, 'no feed site reads payload.text without feedText (found ' + rawSites.length + ')');
assert(labelledSites.length >= 4, 'rebuildFeedList, addFeedItemDOM, addFeedItem and the detail card use feedText (' + labelledSites.length + ')');

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
