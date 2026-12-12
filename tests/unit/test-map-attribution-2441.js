/* test-map-attribution-2441.js — every Leaflet map that draws tiles shows the
 * tile credit (#2441).
 *
 * Guard: a public/*.js that creates an L.map( with attributionControl:false
 * must call MC_addAttribution on that map within the next few lines.
 * No third-party modules: the JS unit gate runs without node_modules. The
 * helper itself is tested in jsdom by tests/e2e/test-map-attribution-2441-dom.js.
 *
 * Runs via: node tests/unit/test-map-attribution-2441.js
 */
'use strict';
const fs = require('fs');
const path = require('path');
const assert = require('assert');

const ROOT = path.resolve(__dirname, '..', '..');
const PUBLIC = path.join(ROOT, 'public');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

// ── Guard ────────────────────────────────────────────────────────────────
// Returns the sites (file:line) of L.map( calls with attributionControl:false
// that are not followed by MC_addAttribution within `window` lines.
function unguardedMaps(files, window) {
  const bad = [];
  files.forEach(function (f) {
    const lines = fs.readFileSync(path.join(PUBLIC, f), 'utf8').split('\n');
    for (let i = 0; i < lines.length; i++) {
      if (/^\s*(\*|\/\/|\/\*)/.test(lines[i])) continue; // comments
      if (!/\bL\.map\(/.test(lines[i])) continue;
      // The options object may span several lines.
      const stmt = lines.slice(i, i + 8).join('\n');
      const end = stmt.indexOf(');');
      if (!/attributionControl\s*:\s*false/.test(end > 0 ? stmt.slice(0, end) : stmt)) continue;
      const after = lines.slice(i, i + window).join('\n');
      if (!/MC_addAttribution\(/.test(after)) bad.push(f + ':' + (i + 1));
    }
  });
  return bad;
}
const jsFiles = fs.readdirSync(PUBLIC).filter(f => f.endsWith('.js'));

test('guard: every attributionControl:false map calls MC_addAttribution', () => {
  const bad = unguardedMaps(jsFiles, 14);
  assert.deepStrictEqual(bad, [], 'no tile credit on: ' + bad.join(', '));
});

test('guard: the check notices a map without the helper', () => {
  const tmp = path.join(PUBLIC, '__guard-probe.js');
  fs.writeFileSync(tmp, "const m = L.map('x', { attributionControl: false });\nm.setView([0,0],1);\n");
  try {
    assert.deepStrictEqual(unguardedMaps(['__guard-probe.js'], 14), ['__guard-probe.js:1']);
  } finally { fs.unlinkSync(tmp); }
});

test('guard: the seven maps of #2441 are covered', () => {
  const sites = { 'live.js': 1, 'nodes.js': 2, 'node-reach-map.js': 1, 'home.js': 1, 'rx-coverage.js': 1, 'analytics.js': 1 };
  Object.keys(sites).forEach(f => {
    const n = (fs.readFileSync(path.join(PUBLIC, f), 'utf8').match(/MC_addAttribution\(/g) || []).length;
    assert.strictEqual(n, sites[f], f + ' calls MC_addAttribution ' + n + 'x');
  });
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
