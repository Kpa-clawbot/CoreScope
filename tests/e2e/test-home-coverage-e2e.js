#!/usr/bin/env node
/* Coverage E2E for public/home.js (#1297 B5).
 *
 * Exercises the My Mesh home page surface that previously had ~1 E2E hit.
 * Walks the user through:
 *   - first-time "chooser" flow (clears the level pref, asserts both
 *     onboarding buttons render, picks "experienced")
 *   - rendered home: hero, footer links, home-stats block
 *   - node search → suggestion list → claim flow → My Mesh card render
 *   - health detail (loadHealth) via card click + Full health button
 *   - level toggle back to "new" → checklist accordion expand
 *   - remove-from-mesh ✕ button clears card
 *
 * The goal is statement coverage of public/home.js init/renderHome/
 * setupSearch/loadMyNodes/loadStats/loadHealth/checklist/showJourney,
 * not exhaustive assertions — but each step has at least one assertion
 * so a regression breaks the test.
 *
 * Usage: BASE_URL=http://localhost:13581 node test-home-coverage-e2e.js
 */
'use strict';
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';

let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  \u2713 ' + name); }
  catch (e) { failed++; console.error('  \u2717 ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }

async function pickAnyPubkey(page) {
  // Use the live /api/nodes list — fixture has 200 nodes.
  const res = await page.request.get(BASE + '/api/nodes?limit=5');
  if (!res.ok()) return null;
  const body = await res.json();
  return body.nodes && body.nodes.length ? body.nodes[0] : null;
}

(async () => {
  const requireChromium = process.env.CHROMIUM_REQUIRE === '1';
  let browser;
  try {
    browser = await chromium.launch({
      headless: true,
      executablePath: process.env.CHROMIUM_PATH || undefined,
      args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
    });
  } catch (err) {
    if (requireChromium) {
      console.error('test-home-coverage-e2e.js: FAIL — Chromium required but unavailable: ' + err.message);
      process.exit(1);
    }
    console.log('test-home-coverage-e2e.js: SKIP (Chromium unavailable: ' + err.message.split('\n')[0] + ')');
    process.exit(0);
  }

  const ctx = await browser.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(15000);
  page.on('pageerror', (e) => console.error('[pageerror]', e.message));

  // Home replaces its input and cards on the initial theme refresh (#2677).
  await page.addInitScript(() => {
    window.addEventListener('theme-refresh', () => {
      if (window._customizerV2?.initDone) window.__homeThemeReady = true;
    });
  });

  console.log('\n=== home.js coverage E2E against ' + BASE + ' ===');

  // ── 1. First-time chooser flow ──
  await step('first-time visit shows chooser (both buttons present)', async () => {
    await page.goto(BASE + '/#/home', { waitUntil: 'domcontentloaded' });
    await page.evaluate(() => {
      localStorage.removeItem('meshcore-user-level');
      localStorage.removeItem('meshcore-my-nodes');
    });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => window.__homeThemeReady === true);
    await page.waitForSelector('.home-chooser', { timeout: 8000 });
    const newBtn = await page.$('#chooseNew');
    const expBtn = await page.$('#chooseExp');
    assert(newBtn, 'chooser missing #chooseNew');
    assert(expBtn, 'chooser missing #chooseExp');
  });

  await step('clicking "experienced" sets pref and renders home hero', async () => {
    await page.click('#chooseExp');
    await page.waitForSelector('.home-hero', { timeout: 5000 });
    const level = await page.evaluate(() => localStorage.getItem('meshcore-user-level'));
    assert(level === 'experienced', 'expected pref="experienced", got ' + level);
  });

  await step('home stats block populates from /api/stats', async () => {
    await page.waitForFunction(() => {
      const el = document.getElementById('homeStats');
      return el && el.children.length >= 3;
    }, { timeout: 8000 });
    const txt = await page.textContent('#homeStats');
    assert(/Nodes/i.test(txt), 'expected "Nodes" stat label, got: ' + txt);
  });

  await step('footer links render (at least one anchor present)', async () => {
    const count = await page.$$eval('.home-footer-link', els => els.length);
    assert(count >= 1, 'expected >=1 footer link, got ' + count);
  });

  // ── 2. Search flow ──
  // Mock /api/nodes/search so the suggestion dropdown render is exercised
  // against a deterministic response (issue #1313 — the live fetch path
  // flakes intermittently on cold CI; home.js's try/catch swallows the
  // error and the dropdown never opens, hanging the test).
  // Use a REAL fixture pubkey (so downstream /api/nodes/<pk>/health calls
  // succeed) but pin a sentinel display name we can assert on.
  const _fixtureNode = await pickAnyPubkey(page);
  assert(_fixtureNode && _fixtureNode.public_key,
    'fixture must expose at least one node with a public_key (got ' + JSON.stringify(_fixtureNode) + ')');
  const FIXTURE_PUBKEY = _fixtureNode.public_key;
  const FIXTURE_NAME = 'HomeFlakeFix-1313';
  // Register the route BEFORE the typing step (and BEFORE we even reach
  // the step body, so there is zero chance the keyup→debounce→fetch
  // beats the route handler being attached). PR #1584 originally
  // registered this inside the step; under cold-CI load the
  // page.route() promise occasionally lost the race with the input
  // event, leaving the fetch to hit the real /api/nodes/search and
  // depending on whether the fixture had a match for 'h' the dropdown
  // could end up empty or never open — see #1313.
  await page.route('**/api/nodes/search**', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({
      nodes: [{ public_key: FIXTURE_PUBKEY, name: FIXTURE_NAME, role: 'companion' }],
    }),
  }));
  await step('search input renders suggestions for a 1-char query', async () => {
    // setupSearch binds the input before loadStats. Other requests may stay active.
    await page.locator('#homeSearch').press('h');
    await page.waitForSelector('.home-suggest.open', { timeout: 5000 });
    const items = await page.$$('.suggest-item');
    assert(items.length >= 1, 'expected >=1 .suggest-item, got ' + items.length);
    const names = await page.$$eval('.suggest-item .suggest-name', els => els.map(e => e.textContent));
    assert(names.includes(FIXTURE_NAME),
      'expected suggestion list to include mocked name "' + FIXTURE_NAME + '", got ' + JSON.stringify(names));
  });

  await step('claim button adds a node to My Mesh (localStorage)', async () => {
    await page.locator(`.suggest-item[data-key="${FIXTURE_PUBKEY}"] .suggest-claim`).click();
    const stored = await page.evaluate(() => JSON.parse(localStorage.getItem('meshcore-my-nodes') || '[]'));
    assert(stored.some(n => n.pubkey === FIXTURE_PUBKEY && n.name === FIXTURE_NAME),
      'expected the selected node in My Mesh');
  });

  // ── 3. My Mesh card render + interactions ──
  const card = page.locator(`#myNodesGrid .my-node-card[data-key="${FIXTURE_PUBKEY}"]`);
  const banner = page.locator('#homeHealth .health-banner');
  async function checkHealth() {
    await banner.waitFor({ state: 'visible' });
    const title = await banner.locator('strong').textContent();
    const expected = _fixtureNode.name || await page.evaluate(pk => truncate(pk, 16), FIXTURE_PUBKEY);
    assert(title === expected, 'health banner should identify the selected node');
  }

  await step('My Mesh grid renders the claimed card', async () => {
    await page.fill('#homeSearch', '');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => window.__homeThemeReady === true);
    await card.waitFor({ state: 'visible' });
  });

  await step('clicking a My Mesh card loads health detail panel', async () => {
    await card.locator('.mnc-name').click();
    await checkHealth();
  });

  await step('"Full health" button triggers loadHealth again without error', async () => {
    // A cached response can replace the banner without another network request.
    const previous = await banner.elementHandle();
    await card.locator('.mnc-btn[data-action="health"]').click();
    await page.waitForFunction(old => !old.isConnected, previous);
    await checkHealth();
  });

  await step('Remove (✕) button removes the card and clears localStorage', async () => {
    await card.locator('.mnc-remove').click();
    await card.waitFor({ state: 'detached' });
    const stored = await page.evaluate(() => JSON.parse(localStorage.getItem('meshcore-my-nodes') || '[]'));
    assert(stored.length === 0, 'expected localStorage cleared after remove');
  });

  // ── 4. Level toggle + checklist ──
  await step('toggling level → "new" re-renders with checklist accordion', async () => {
    const toggle = await page.$('#toggleLevel');
    assert(toggle, '#toggleLevel link missing');
    await toggle.click();
    await page.waitForSelector('.home-checklist', { timeout: 5000 });
    const items = await page.$$eval('.checklist-item', els => els.length);
    assert(items >= 3, 'expected checklist items, got ' + items);
  });

  await step('checklist accordion: click first question → item gains "open" class', async () => {
    const q = await page.$('.checklist-q');
    assert(q, 'no .checklist-q present');
    await q.click();
    const opened = await page.$eval('.checklist-item.open', el => !!el).catch(() => false);
    assert(opened, 'expected first checklist item to be open');
  });

  await browser.close();
  console.log('\n--- ' + passed + ' passed, ' + failed + ' failed ---\n');
  process.exit(failed > 0 ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
