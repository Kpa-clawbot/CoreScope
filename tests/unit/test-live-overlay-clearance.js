/* #2582 — Live legend must fit between the chrome above it and the VCR bar.
 *
 * Before this fix the legend had no height cap and grew upward to fit its
 * content. On a short window (about 700px tall or less) its header slid
 * under the top nav — taking the move button and drag handle with it — and
 * its body hid the Leaflet top-right controls (zoom, layers, fullscreen,
 * settings). In the top-left corner it covered the MESH LIVE header.
 *
 * Covers:
 *   1. computeOverlayClearance() in live.js (pure; extracted via vm):
 *      where each column of corner panels may begin.
 *   2. live.css: the legend's max-height uses that line and the VCR bar,
 *      top-corner legends start on it, and the list takes pointer events
 *      so it can scroll.
 *
 * Run: node tests/unit/test-live-overlay-clearance.js
 */
'use strict';
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const REPO_ROOT = path.resolve(__dirname, '..', '..');

const liveSrc = fs.readFileSync(path.join(REPO_ROOT, 'public', 'live.js'), 'utf8');
// Comments stripped: they hold commas and braces that confuse the rule scan.
const css = fs.readFileSync(path.join(REPO_ROOT, 'public', 'live.css'), 'utf8')
  .replace(/\/\*[\s\S]*?\*\//g, '');

let passed = 0, failed = 0;
function step(name, fn) {
  try { fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }
function eq(a, b, m) { if (a !== b) throw new Error((m || 'not equal') + ': got ' + JSON.stringify(a) + ', want ' + JSON.stringify(b)); }

// live.js has module-level side effects (router, websocket); pull out just
// the helper by brace-counting, as test-live-legend-helper.js does.
function extractFunction(src, name) {
  const idx = src.indexOf('function ' + name + '(');
  if (idx === -1) return null;
  let i = src.indexOf('{', idx), depth = 0;
  for (; i < src.length; i++) {
    if (src[i] === '{') depth++;
    else if (src[i] === '}' && --depth === 0) return src.slice(idx, i + 1);
  }
  return null;
}

console.log('Live overlay clearance (legend vs nav, MESH LIVE header, map controls)');

const helperSrc = extractFunction(liveSrc, 'computeOverlayClearance');
step('computeOverlayClearance exists in live.js', () => assert(helperSrc, 'not found'));
if (!helperSrc) { console.log(`\n${passed} passed, ${failed} failed`); process.exit(1); }

const ctx = vm.createContext({ Math });
vm.runInContext(helperSrc + '; this.computeOverlayClearance = computeOverlayClearance;', ctx);
const clear = ctx.computeOverlayClearance;

// Measured on the deployed site at 1400x600: .live-page fills the window
// (the nav overlays its top 52px), header 64..90 on the left, Leaflet
// top-right stack 64..344.
const PAGE = { top: 0, bottom: 600, left: 0, right: 1400, height: 600 };
const rect = (top, bottom, left, right) => ({ top, bottom, left, right, height: bottom - top });
const HEADER = rect(64, 90, 12, 410);
const CONTROLS = rect(64, 344, 1338, 1400);
const COL = 272; // legend 260px wide + 12px inset

step('left column clears the MESH LIVE header', () => {
  eq(clear(PAGE, HEADER, CONTROLS, COL, 10).left, 100);
});

step('right column clears the map controls', () => {
  eq(clear(PAGE, HEADER, CONTROLS, COL, 10).right, 354);
});

step('right column also clears a header wide enough to reach it', () => {
  // Header wraps to two rows and spans almost the full width.
  const wide = rect(64, 420, 12, 1388);
  eq(clear(PAGE, wide, CONTROLS, COL, 10).right, 430);
});

step('a header that stops short of the right column is ignored there', () => {
  const tallNarrow = rect(64, 420, 12, 1000);
  eq(clear(PAGE, tallNarrow, CONTROLS, COL, 10).right, 354);
});

step('result is relative to the top of .live-page', () => {
  const page = { top: 52, bottom: 600, left: 0, right: 1400, height: 548 };
  const c = clear(page, rect(116, 142, 12, 410), rect(116, 396, 1338, 1400), COL, 10);
  eq(c.left, 100);
  eq(c.right, 354);
});

step('hidden (zero-height) or missing chrome clears nothing', () => {
  const hidden = rect(0, 0, 0, 0);
  const c = clear(PAGE, hidden, null, COL, 10);
  eq(c.left, null);
  eq(c.right, null);
});

step('only the header present: right column clears it only if it reaches', () => {
  eq(clear(PAGE, HEADER, null, COL, 10).right, null);
  eq(clear(PAGE, rect(64, 90, 12, 1300), null, COL, 10).right, 100);
});

step('fractional edges round up so the gap is never short', () => {
  eq(clear(PAGE, rect(64, 90.2, 12, 410), null, COL, 10).left, 101);
});

// ── CSS ────────────────────────────────────────────────────────────────
// Bodies of every rule whose selector list contains `selector` exactly.
function ruleBodies(selector) {
  const out = [];
  const re = /([^{}]+)\{([^{}]*)\}/g;
  let m;
  while ((m = re.exec(css))) {
    const sels = m[1].split(',').map(s => s.trim());
    if (sels.includes(selector)) out.push(m[2]);
  }
  return out;
}
function declared(selector, prop) {
  const re = new RegExp('(?:^|[;\\s])' + prop.replace(/[-]/g, '\\-') + '\\s*:\\s*([^;]+);');
  for (const body of ruleBodies(selector)) {
    const m = body.match(re);
    if (m) return m[1].trim();
  }
  return null;
}

step('.live-legend max-height subtracts --legend-top and the VCR bar', () => {
  const v = declared('.live-legend', 'max-height');
  assert(v, '.live-legend declares no max-height — it grows under the top nav on short windows');
  assert(/var\(--legend-top\)/.test(v), 'max-height ignores --legend-top: ' + v);
  assert(/var\(--vcr-bar-height/.test(v), 'max-height ignores --vcr-bar-height: ' + v);
});

step('--legend-top defaults to 64px (below the top nav)', () => {
  eq(declared('.live-legend', '--legend-top'), '64px');
});

for (const [corner, v] of [['tl', 'left'], ['bl', 'left'], ['tr', 'right'], ['br', 'right']]) {
  step(`legend in ${corner} clears --live-clear-${v}`, () => {
    const val = declared(`.live-legend[data-position="${corner}"]`, '--legend-top');
    assert(val, `no --legend-top for ${corner}`);
    assert(val.includes(`var(--live-clear-${v}`), `${corner} uses ${val}`);
    assert(/^max\(\s*64px/.test(val), `${corner} must never go above 64px: ${val}`);
  });
}

step('top-corner legends start on --legend-top, after the generic corner rules', () => {
  for (const c of ['tl', 'tr']) {
    eq(declared(`.live-legend[data-position="${c}"]`, 'top'), 'var(--legend-top)', c + ' top');
  }
  const generic = css.indexOf('.live-overlay[data-position="tr"]');
  const legendTop = css.search(/\.live-legend\[data-position="tr"\][^{]*\{\s*top:/);
  assert(generic !== -1 && legendTop > generic,
    'the legend top rule must come after .live-overlay[data-position="tr"] (same specificity)');
});

step('legend list takes pointer events so it can scroll', () => {
  eq(declared('.live-legend .panel-content', 'pointer-events'), 'auto');
});

step('live.js renders a hide button in the legend header', () => {
  assert(/id="liveLegend"[\s\S]{0,400}id="legendCloseBtn"/.test(liveSrc),
    '#legendCloseBtn missing from the #liveLegend panel header');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
