/**
 * E2E for #2441: every Leaflet map that draws provider tiles shows the credit
 * of the layer it draws (Live, node detail full page and side pane, node
 * reach, RX coverage, home mini map, analytics subpath map).
 *
 * Per map, in light and dark theme: the control exists, the credit is visible
 * (large maps) or opens from the info button (small maps: aria-expanded,
 * keyboard operable, Escape closes), and it names the layer actually drawn.
 * A saved pick (mc-tile-pinned, #2434) changes the credit on a map without
 * a picker, and a pick on Live's picker changes Live's. Every tile request
 * is answered by tests/e2e/lib/map-harness.js; nothing reaches a tile host.
 *
 * Usage: BASE_URL=http://localhost:13581 node tests/e2e/test-map-attribution-2441-e2e.js
 */
'use strict';
const { chromium } = require('playwright');
const MH = require('./lib/map-harness');
const { MAPS } = require('./lib/map-attribution-nav');

const BASE = process.env.BASE_URL || 'http://localhost:13581';

let passed = 0, failed = 0;
async function test(name, fn) {
  try { await fn(); passed++; console.log(`  ✅ ${name}`); }
  catch (e) { failed++; console.log(`  ❌ ${name}: ${e.message}`); }
}
function assert(cond, msg) { if (!cond) throw new Error(msg || 'Assertion failed'); }

// map.tiles.providers that turns the opt-in #2428 groups on.
const OPT_IN_ON = { eox: { enabled: true }, osmfr: { enabled: true }, openfreemap: { enabled: true } };

async function newPage(browser, { theme, extra, width, pin, optIn }) {
  const context = await browser.newContext({ viewport: { width: width || 1280, height: 800 }, serviceWorkers: 'block' });
  const page = await context.newPage();
  page.setDefaultTimeout(20000);
  await MH.installTileStub(page, { mode: 'stub', baseUrl: BASE });
  await MH.presetStorage(page, { theme, provider: 'auto', extra });
  if (optIn) {
    await page.route('**/api/config/client', async (route) => {
      const res = await route.fetch();
      const json = await res.json();
      json.map = json.map || {};
      json.map.tiles = Object.assign({}, json.map.tiles || {}, { providers: OPT_IN_ON });
      await route.fulfill({ response: res, json });
    });
  }
  if (pin) await page.addInitScript((id) => { try { localStorage.setItem('mc-tile-pinned', id); } catch (_) {} }, pin);
  return { context, page };
}

// The credit text of the map in `sel`, reaching it as a user would.
async function creditOf(page, m) {
  const ctl = page.locator(`${m.sel} .leaflet-control-attribution`);
  assert(await ctl.count() === 1, `${m.name}: expected one attribution control, got ${await ctl.count()}`);
  if (m.small) {
    const btn = ctl.locator('button.mc-attr-toggle');
    assert(await btn.getAttribute('aria-expanded') === 'false', `${m.name}: starts collapsed`);
    await btn.click();
    assert(await btn.getAttribute('aria-expanded') === 'true', `${m.name}: opens on click`);
    const text = ctl.locator('.mc-attr-text');
    assert(await text.isVisible(), `${m.name}: credit visible once opened`);
    return (await text.innerText()).trim();
  }
  assert(await ctl.isVisible(), `${m.name}: credit visible`);
  return (await ctl.innerText()).trim();
}

async function insideMap(page, m) {
  return page.evaluate((sel) => {
    const map = document.querySelector(sel).getBoundingClientRect();
    const c = document.querySelector(sel + ' .leaflet-control-attribution').getBoundingClientRect();
    return c.left >= map.left - 1 && c.right <= map.right + 1 && c.top >= map.top - 1 && c.bottom <= map.bottom + 1;
  }, m.sel);
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined, headless: true });
  console.log(`\n=== map attribution (#2441) against ${BASE} ===`);

  for (const theme of ['light', 'dark']) {
    for (const m of MAPS) {
      await test(`${m.name} (${theme}): the credit of the drawn layer`, async () => {
        const { context, page } = await newPage(browser, { theme, extra: m.storage });
        try {
          await m.open(page, BASE);
          const credit = await creditOf(page, m);
          // Auto picks Carto in both themes on a default config.
          assert(/OpenStreetMap/.test(credit) && /CartoDB/.test(credit), `${m.name}: credit names the Carto/OSM layer, got "${credit}"`);
          assert(await insideMap(page, m), `${m.name}: credit sits inside the map`);
          const color = await page.evaluate((sel) => {
            const el = document.querySelector(sel + ' .leaflet-control-attribution');
            return getComputedStyle(el).color;
          }, m.sel);
          assert(color && color !== 'rgba(0, 0, 0, 0)', `${m.name}: credit has a text colour`);
        } finally { await context.close(); }
      });
    }
  }

  await test('small maps: info button is keyboard operable and Escape closes', async () => {
    const m = MAPS.find(x => x.name === 'node-pane');
    const { context, page } = await newPage(browser, { theme: 'light' });
    try {
      await m.open(page, BASE);
      const btn = page.locator(`${m.sel} button.mc-attr-toggle`);
      assert((await btn.getAttribute('aria-label')) === 'Map credits', 'accessible name');
      await btn.focus();
      await page.keyboard.press('Enter');
      assert(await btn.getAttribute('aria-expanded') === 'true', 'Enter opens');
      await page.keyboard.press('Escape');
      assert(await btn.getAttribute('aria-expanded') === 'false', 'Escape closes');
      assert(await page.locator('#nodeMap').count() === 1, 'Escape closed the credit only, not the node panel');
      assert(await btn.evaluate(el => el === document.activeElement), 'focus stays on the button');
      const outline = await btn.evaluate(el => { el.focus(); return getComputedStyle(el).outlineStyle; });
      assert(outline !== 'none', 'visible focus ring');
    } finally { await context.close(); }
  });

  await test('phone width: small maps keep the opened credit inside the map', async () => {
    for (const name of ['home-mini', 'subpath']) {
      const m = MAPS.find(x => x.name === name);
      const { context, page } = await newPage(browser, { theme: 'dark', extra: m.storage, width: 390 });
      try {
        await m.open(page, BASE);
        await page.waitForTimeout(800); // the card scrolls into view and the map resizes
        await creditOf(page, m);
        assert(await insideMap(page, m), `${name}: opened credit inside the map at 390px`);
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth);
        assert(!overflow, `${name}: no horizontal page scroll`);
      } finally { await context.close(); }
    }
  });

  await test('a saved pick (#2434) changes the credit on a map without a picker', async () => {
    const m = MAPS.find(x => x.name === 'node-full');
    const { context, page } = await newPage(browser, { theme: 'light', pin: 'osmfr-hot', optIn: true });
    try {
      await m.open(page, BASE);
      const credit = await creditOf(page, m);
      assert(/OpenStreetMap France/.test(credit) && !/CartoDB/.test(credit), `pinned OSM France credit, got "${credit}"`);
    } finally { await context.close(); }
  });

  await test('Live: a pick on the picker changes the credit', async () => {
    const m = MAPS.find(x => x.name === 'live');
    const { context, page } = await newPage(browser, { theme: 'light', optIn: true });
    try {
      await m.open(page, BASE);
      assert(/CartoDB/.test(await creditOf(page, m)), 'starts on Carto');
      await page.locator('#liveMap .leaflet-control-layers').first().hover();
      await page.locator('#liveMap label[data-tile-id="osmfr-cyclosm"] input').click();
      await page.waitForFunction(() => /CyclOSM/.test(document.querySelector('#liveMap .leaflet-control-attribution').innerText), null, { timeout: 8000 });
      assert(!/CartoDB/.test(await creditOf(page, m)), 'Carto credit gone after the pick');
    } finally { await context.close(); }
  });

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
