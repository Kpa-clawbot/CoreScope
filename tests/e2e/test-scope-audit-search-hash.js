/* Scope Audit: the search box round-trips through the URL hash.
 *
 * Runs the real public/app.js and public/scope-audit.js in jsdom, opens
 * #/scope-audit?q=..., and checks three things the deep link needs: the input
 * is prefilled from q=, the table is filtered by it once rows render, and
 * typing writes the new query back into the hash.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const fs = require('fs');
const assert = require('assert');
const vm = require('vm');
const { JSDOM } = require('jsdom');

const SRC = ['deployment.js', 'api-base.js', 'app.js', 'scope-audit.js']
  .map((f) => fs.readFileSync(REPO_ROOT + '/public/' + f, 'utf8'));

let passed = 0, failed = 0;
async function test(name, fn) {
  try { await fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}

function row(pk, name) {
  return {
    publicKey: pk.repeat(32), name: name, role: 'repeater', declaredRegions: ['be'], declaredWildcard: true,
    configState: 'full', declaredAt: '2026-01-01T00:00:00Z', truncated: false, notObserved: [], noEvidence: [],
    undeclaredObserved: [], observedUnscopedPackets: 3, wildcardContradiction: false, attributedPackets: 3,
    ambiguousHops: 0, observedUnmatchedPackets: 0, observedUnmatchedSampled: 0, regionEvidence: {},
  };
}
const AUDIT = { window: '24h', since: '2026-01-01T00:00:00Z', repeaters: [row('aa', 'Alpha'), row('bb', 'Bravo')] };

const tick = (ms) => new Promise((r) => setTimeout(r, ms));

async function open(hash, regionFilter) {
  const dom = new JSDOM('<!doctype html><body><div id="app"></div></body>', { url: 'http://localhost/' + hash, runScripts: 'outside-only', pretendToBeVisual: true });
  const w = dom.window;
  w.fetch = () => new Promise(() => {});
  w.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {}, addListener() {} });
  // Run as classic scripts in the window's own context, as a <script> tag
  // would, so app.js's top-level functions become globals. A strict-mode
  // window.eval would keep them local.
  const ctx = dom.getInternalVMContext();
  let page = null;
  SRC.forEach((src, i) => {
    if (i === 3) w.registerPage = (name, p) => { page = p; };
    new vm.Script(src).runInContext(ctx);
  });
  w.api = async () => AUDIT;
  if (regionFilter) w.RegionFilter = regionFilter;
  page.init(w.document.getElementById('app'));
  await tick(20);
  return w;
}

function visibleNames(w) {
  return Array.from(w.document.querySelectorAll('#saTable tbody tr'))
    .filter((tr) => tr.style.display !== 'none')
    .map((tr) => tr.querySelector('.sa-name a').textContent);
}

(async () => {
  console.log('\n=== scope-audit.js: search query in the URL hash ===');

  await test('q= prefills the search box', async () => {
    const w = await open('#/scope-audit?window=24h&q=bravo');
    assert.strictEqual(w.document.getElementById('saSearch').value, 'bravo');
  });

  await test('q= filters the rendered rows', async () => {
    const w = await open('#/scope-audit?window=24h&q=bravo');
    assert.deepStrictEqual(visibleNames(w), ['Bravo']);
  });

  await test('without q= every row is shown and the hash carries no q', async () => {
    const w = await open('#/scope-audit?window=24h');
    assert.deepStrictEqual(visibleNames(w), ['Alpha', 'Bravo']);
    assert.ok(!/[?&]q=/.test(w.location.hash), w.location.hash);
  });

  await test('typing writes the query back into the hash', async () => {
    const w = await open('#/scope-audit?window=24h');
    const input = w.document.getElementById('saSearch');
    input.value = 'alpha';
    input.dispatchEvent(new w.Event('input', { bubbles: true }));
    await tick(400);
    assert.ok(/[?&]q=alpha(&|$)/.test(w.location.hash), w.location.hash);
    assert.deepStrictEqual(visibleNames(w), ['Alpha']);
  });

  await test('a region filter change writes region= into the hash before the reload answers', async () => {
    let onChange = null;
    let sel = '';
    const rf = { init() {}, onChange(fn) { onChange = fn; return fn; }, offChange() {}, getRegionParam() { return sel; } };
    const w = await open('#/scope-audit?window=24h', rf);
    w.api = () => new Promise(() => {}); // the reload never answers
    sel = 'BRU';
    onChange();
    assert.ok(/[?&]region=BRU(&|$)/.test(w.location.hash), w.location.hash);
  });

  console.log('\n' + passed + ' passed, ' + failed + ' failed');
  process.exit(failed ? 1 : 0);
})();
