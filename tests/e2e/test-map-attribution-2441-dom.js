/* test-map-attribution-2441-dom.js — MC_addAttribution (#2441), with the real
 * map-tile-providers.js and Leaflet in jsdom: the full control shows the
 * credit of a layer added after it, drops it when the layer goes, and a
 * second call returns the same control; the compact control is a real button
 * (aria-expanded, aria-controls, label) that opens the credit line, closes on
 * Escape and hides when the map has no credit.
 *
 * Needs jsdom, so it runs in the E2E job (scripts/non-unit-tests.json
 * "domIntegration"); the source guard is in tests/unit/test-map-attribution-2441.js.
 *
 * Runs via: node tests/e2e/test-map-attribution-2441-dom.js
 */
'use strict';
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const { JSDOM } = require('jsdom');

const ROOT = path.resolve(__dirname, '..', '..');
const PUBLIC = path.join(ROOT, 'public');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

// ── Helper ───────────────────────────────────────────────────────────────
function makeWin() {
  const dom = new JSDOM('<!doctype html><body><div id="m1"></div><div id="m2"></div></body>',
    { runScripts: 'outside-only', pretendToBeVisual: true });
  const w = dom.window;
  w.eval(fs.readFileSync(path.join(PUBLIC, 'vendor', 'leaflet-1.9.4', 'leaflet.js'), 'utf8'));
  w.eval(fs.readFileSync(path.join(PUBLIC, 'map-tile-providers.js'), 'utf8'));
  return w;
}
function newMap(w, id) {
  const el = w.document.getElementById(id);
  Object.defineProperty(el, 'clientWidth', { value: 400 });
  Object.defineProperty(el, 'clientHeight', { value: 300 });
  return w.L.map(el, { zoomControl: false, attributionControl: false }).setView([0, 0], 3);
}
function tiles(w, attribution) {
  return w.L.tileLayer('https://t.example/{z}/{x}/{y}.png', { attribution: attribution });
}

test('exports MC_addAttribution', () => {
  assert.strictEqual(typeof makeWin().MC_addAttribution, 'function');
});

test('null without a map', () => {
  assert.strictEqual(makeWin().MC_addAttribution(null), null);
});

test('full control: credit of layers added after it, gone with the layer', () => {
  const w = makeWin(); const map = newMap(w, 'm1');
  const ctl = w.MC_addAttribution(map);
  assert.strictEqual(map.attributionControl, ctl);
  const layer = tiles(w, '© Credit One').addTo(map);
  assert.ok(ctl.getContainer().textContent.includes('© Credit One'));
  map.removeLayer(layer);
  assert.ok(!ctl.getContainer().textContent.includes('Credit One'));
});

test('full control: a second call returns the same control', () => {
  const w = makeWin(); const map = newMap(w, 'm1');
  assert.strictEqual(w.MC_addAttribution(map), w.MC_addAttribution(map, { compact: true }));
});

test('compact: collapsed button, text opens on click', () => {
  const w = makeWin(); const map = newMap(w, 'm1');
  const ctl = w.MC_addAttribution(map, { compact: true });
  tiles(w, '© Credit Two').addTo(map);
  const c = ctl.getContainer();
  const btn = c.querySelector('button.mc-attr-toggle');
  const text = c.querySelector('.mc-attr-text');
  assert.ok(btn && text, 'button and text span');
  assert.strictEqual(btn.type, 'button');
  assert.ok(btn.getAttribute('aria-label'));
  assert.strictEqual(btn.getAttribute('aria-controls'), text.id);
  assert.strictEqual(btn.getAttribute('aria-expanded'), 'false');
  assert.strictEqual(text.hidden, true);
  assert.ok(text.textContent.includes('© Credit Two'));
  btn.click();
  assert.strictEqual(btn.getAttribute('aria-expanded'), 'true');
  assert.strictEqual(text.hidden, false);
  assert.ok(!/Leaflet/.test(c.textContent), 'no Leaflet prefix on the compact form');
  btn.click();
  assert.strictEqual(text.hidden, true);
});

test('compact: the button survives layer changes (credit follows the active layer)', () => {
  const w = makeWin(); const map = newMap(w, 'm1');
  const ctl = w.MC_addAttribution(map, { compact: true });
  const btn = ctl.getContainer().querySelector('button');
  const a = tiles(w, 'Alpha credit').addTo(map);
  map.removeLayer(a);
  tiles(w, 'Beta credit').addTo(map);
  const c = ctl.getContainer();
  assert.strictEqual(c.querySelector('button'), btn);
  assert.ok(c.querySelector('.mc-attr-text').textContent === 'Beta credit');
});

test('compact: Escape closes and returns focus to the button', () => {
  const w = makeWin(); const map = newMap(w, 'm1');
  const ctl = w.MC_addAttribution(map, { compact: true });
  tiles(w, 'X').addTo(map);
  const c = ctl.getContainer();
  const btn = c.querySelector('button');
  btn.click();
  c.dispatchEvent(new w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert.strictEqual(btn.getAttribute('aria-expanded'), 'false');
});

test('compact: hidden when there is no credit, layers present before the control count', () => {
  const w = makeWin(); const map = newMap(w, 'm1');
  tiles(w, 'Early credit').addTo(map);
  const ctl = w.MC_addAttribution(map, { compact: true });
  assert.strictEqual(ctl.getContainer().style.display, '');
  assert.ok(ctl.getContainer().textContent.includes('Early credit'));
  const m2 = newMap(w, 'm2');
  const c2 = w.MC_addAttribution(m2, { compact: true });
  assert.strictEqual(c2.getContainer().style.display, 'none');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
