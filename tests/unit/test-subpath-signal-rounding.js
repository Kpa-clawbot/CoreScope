'use strict';
// The observer signal line of a Route Patterns detail rounds the averages the
// server sends unrounded: SNR to 0.1 dB, RSSI to whole dBm.
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const REPO_ROOT = path.resolve(__dirname, '..', '..');

global.window = global;
global.document = {
  documentElement: {}, createElement: () => ({ style: {}, addEventListener() {} }),
  addEventListener() {}, removeEventListener() {}, querySelector: () => null,
  querySelectorAll: () => [], getElementById: () => null,
};
global.localStorage = { getItem: () => null, setItem() {}, removeItem() {} };
global.getComputedStyle = () => ({ getPropertyValue: () => '' });
global.registerPage = () => {};
global.api = async () => ({});
global.CLIENT_TTL = {};
global.RegionFilter = { getRegionParam: () => '' };
// eslint-disable-next-line no-eval
eval(fs.readFileSync(path.join(REPO_ROOT, 'public/analytics.js'), 'utf8'));

const html = global._analyticsSubpathSignalHtml;
let passed = 0;
function test(name, fn) { fn(); passed++; console.log('  ✓ ' + name); }

test('SNR to 0.1 dB, RSSI to whole dBm', () => {
  const out = html({ avgSnr: 7.333333333333333, avgRssi: -97.66666666666667, samples: 3 });
  assert.ok(out.includes('Avg SNR: <strong>7.3 dB</strong>'), out);
  assert.ok(out.includes('Avg RSSI: <strong>-98 dBm</strong>'), out);
  assert.ok(out.includes('7.3 dB</strong> (3 samples)'), out);
});
test('no RSSI samples gives a dash, not "null dBm"', () => {
  const out = html({ avgSnr: -2.26, avgRssi: null, samples: 4 });
  assert.ok(out.includes('Avg SNR: <strong>-2.3 dB</strong>'), out);
  assert.ok(out.includes('Avg RSSI: <strong>—</strong>') && !out.includes('null'), out);
});
test('no SNR samples says so', () => {
  assert.ok(html({ avgSnr: null, samples: 0 }).includes('No signal data'));
  assert.ok(html(undefined).includes('No signal data'));
});
console.log(passed + ' passed, 0 failed');
