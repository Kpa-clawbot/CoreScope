/**
 * E2E: the packet detail pane names the certain hops of an observation and
 * ranks the candidates of the others, and the map route view draws the same
 * hops.
 *
 * Fixture: packet 57224a4a01c9c682, observation 147 — a 22-hop flood with
 * 1-byte prefixes, "10" three times and "D6" twice. Its stored resolved_path
 * names shared prefixes: rows like it must not show those names.
 *
 * Usage: BASE_URL=http://localhost:13581 node tests/e2e/test-hop-path-inference-e2e.js
 */
'use strict';
const fs = require('fs');
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';
const HASH = '57224a4a01c9c682';
const OBS_ID = '147';

let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }

(async () => {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const ctx = await browser.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(10000);
  const pageErrors = [];
  page.on('pageerror', (e) => { pageErrors.push(e.message); console.error('[pageerror]', e.message); });

  console.log(`\n=== Hop path inference E2E against ${BASE} ===`);

  await step('hop-display.js has no inline event attributes', () => {
    const source = fs.readFileSync(require.resolve('../../public/hop-display.js'), 'utf8');
    const handlers = source.match(/\son[a-z]+\s*=/gi) || [];
    assert(!handlers.length, 'inline event attributes: ' + handlers.join(', '));
  });

  let detailHops = [];
  await step('the detail pane renders the observation\'s 22 hops', async () => {
    await page.goto(`${BASE}/#/packets/${HASH}?obs=${OBS_ID}`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => {
      const dt = [...document.querySelectorAll('.detail-meta dt')].find(d => d.textContent === 'Path');
      return dt && dt.nextElementSibling.querySelectorAll('.hop').length > 0;
    }, null, { timeout: 15000 });
    detailHops = await page.evaluate(() => {
      const dt = [...document.querySelectorAll('.detail-meta dt')].find(d => d.textContent === 'Path');
      return [...dt.nextElementSibling.querySelectorAll('.hop')].map(h => ({
        text: h.textContent.trim(), title: h.title, cls: h.className,
      }));
    });
    assert(detailHops.length === 22, 'expected 22 hops, got ' + detailHops.length);
  });

  await step('a hop is a name with a link, or a prefix that says why it has none', async () => {
    const bad = detailHops.filter(h => /hop-link/.test(h.cls) ? /^[0-9A-F]{2}$/i.test(h.text)
      : h.text !== h.title.slice(0, 2) || !/ — (\d+ known nodes share|one known node has|no known node has) this prefix/.test(h.title));
    assert(!bad.length, 'unexpected hops: ' + JSON.stringify(bad.slice(0, 3)));
    assert(detailHops.some(h => /hop-link/.test(h.cls)) && detailHops.some(h => /hop-unlisted/.test(h.cls)),
      'the fixture path should have both kinds');
  });

  await step('a node is named once', async () => {
    const named = detailHops.filter(h => /hop-link/.test(h.cls)).map(h => h.text);
    assert(new Set(named).size === named.length, 'a node appears twice: ' + named.join(', '));
  });

  await step('a candidate badge opens the ranked popover without inline handlers', async () => {
    await page.evaluate(() => {
      const policy = document.createElement('meta');
      policy.httpEquiv = 'Content-Security-Policy';
      policy.content = "script-src-attr 'none'";
      document.head.appendChild(policy);
    });
    const btn = page.locator('.detail-meta .hop-conflict-btn').first();
    const popover = page.locator('.hop-conflict-popover');
    await btn.locator('svg').click();
    assert(await popover.isVisible(), 'clicking the badge icon did not open the candidates');
    const fits = await popover.locator('.hop-conflict-dist').allTextContents();
    const pct = fits.filter(t => /^\d+%$/.test(t)).map(t => parseInt(t, 10));
    assert(pct.length > 0 && pct.every((v, i) => !i || v <= pct[i - 1]), 'not ranked: ' + fits.join(', '));
    await page.locator('.detail-meta dt').first().click();
    assert(!await popover.isVisible(), 'an outside click did not dismiss the candidates');
    await btn.press('Enter');
    assert(await popover.isVisible(), 'Enter did not reopen the candidates');
  });

  await step('the map route view shows the same hops', async () => {
    await page.goto(`${BASE}/#/map?packet=${HASH}&obs=${OBS_ID}`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => document.querySelectorAll('.mc-rt-row').length >= 22, null, { timeout: 15000 });
    const rows = await page.evaluate(() => [...document.querySelectorAll('.mc-rt-row')].map(r => r.innerText));
    for (let i = 0; i < detailHops.length; i++) {
      const row = (rows[i] || '').replace(/\s+/g, ' ');
      assert(row.includes(detailHops[i].text), `hop ${i}: detail "${detailHops[i].text}" vs map "${row}"`);
    }
  });

  await step('no page errors', async () => {
    assert(!pageErrors.length, pageErrors.join(' | '));
  });

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
