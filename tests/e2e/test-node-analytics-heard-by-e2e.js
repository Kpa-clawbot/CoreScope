/**
 * E2E test: the node analytics "Heard by observers" card replaces the SNR
 * Trend and Observer Coverage charts. The 12-row case stubs the analytics
 * response; the stat check uses the real one.
 *
 * Usage: BASE_URL=http://localhost:13581 node test-node-analytics-heard-by-e2e.js
 */
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:3000';

async function test(name, fn) {
  try {
    await fn();
    console.log(`  ✅ ${name}`);
  } catch (err) {
    console.log(`  ❌ ${name}: ${err.message}`);
    process.exit(1);
  }
}

function assert(cond, msg) {
  if (!cond) throw new Error(msg || 'Assertion failed');
}

async function checkSnr(page, trend) {
  const card = page.getByRole('region', { name: 'Direct SNR distribution' });
  assert(await card.count() === 1, 'missing direct SNR distribution');
  const readings = trend.map(sample => sample.snr).filter(Number.isFinite);
  const text = await card.innerText();
  assert(text.includes('500') && /retained/i.test(text), 'identify the bounded sample');
  const table = card.getByRole('table', { name: 'Direct SNR distribution' });
  if (!readings.length) {
    assert(text.includes('No direct SNR samples in this window') && !await table.count(), 'empty sample');
    return;
  }
  assert(text.includes(readings.length + (readings.length === 1 ? ' sample' : ' samples') + ' in this window'),
    'sample count must match the response');
  const edges = [-Infinity, -30, -25, -20, -15, -10, -5, 0, 5, 10, 15, 20, 25, 30, Infinity];
  const counts = await table.locator('tbody tr').evaluateAll(rows => rows.map(r => Number(r.cells[1].textContent.trim())));
  assert(counts.length === edges.length - 1, 'expected fourteen fixed SNR intervals');
  for (let i = 0; i < counts.length; i++) {
    const expected = readings.filter(v => v >= edges[i] && v < edges[i + 1]).length;
    assert(counts[i] === expected, 'interval ' + edges[i] + ' to ' + edges[i + 1] + ': expected ' + expected + ', got ' + counts[i]);
  }
  assert(await table.getByRole('rowheader', { name: '-5 to under 0', exact: true }).count() === 1,
    'interval limits are exposed as row headers');
}

async function run() {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage']
  });
  const page = await (await browser.newContext({ viewport: { width: 1400, height: 900 } })).newPage();
  page.setDefaultTimeout(15000);

  console.log(`\nRunning node analytics heard-by E2E tests against ${BASE}\n`);

  const nodes = (await (await page.request.get(`${BASE}/api/nodes?limit=50`)).json()).nodes || [];
  assert(nodes.length > 0, 'fixture has no nodes');
  const pk = nodes[0].public_key;
  const path = '/api/nodes/' + pk + '/';
  const nodeRequests = [];
  page.on('request', req => {
    const url = new URL(req.url());
    if (url.pathname.startsWith(path)) nodeRequests.push(url.pathname.slice(path.length) + url.search);
  });
  let real;

  await test('the Observers stat counts the heardBy rows; no SNR Trend or Observer Coverage chart', async () => {
    const response = page.waitForResponse(r => new URL(r.url()).pathname === path + 'analytics');
    await page.goto(`${BASE}/#/nodes/${encodeURIComponent(pk)}/analytics`, { waitUntil: 'domcontentloaded' });
    real = await (await response).json();
    assert(Array.isArray(real.heardBy), 'analytics response has no heardBy array');
    await page.waitForSelector('#heardByCard');
    assert(!(await page.$('#snrChart')), '#snrChart still on the page');
    assert(!(await page.$('#observerChart')), '#observerChart still on the page');
    const stat = await page.$$eval('.analytics-stat-card', (cards) => {
      const c = cards.find((el) => el.querySelector('.analytics-stat-label').textContent.trim() === 'Observers');
      return c && c.querySelector('.analytics-stat-value').textContent.trim();
    });
    assert(stat === String(real.heardBy.length), `Observers stat ${stat}, heardBy rows ${real.heardBy.length}`);
  });

  await test('direct SNR intervals match the unmodified analytics response', async () => {
    await checkSnr(page, real.snrTrend);
    if (process.env.SCREENSHOT_DIR) {
      const file = require('path').join(process.env.SCREENSHOT_DIR, 'direct-snr-distribution.png');
      await page.getByRole('region', { name: 'Direct SNR distribution' }).screenshot({ path: file });
    }
  });

  const changedTrend = [-31, -25, -0.25, 0, 0, 30, null].map(snr => ({ snr }));
  await test('12 observers: 10 rows, then "Show all 12" shows all', async () => {
    const stub = JSON.parse(JSON.stringify(real));
    stub.heardBy = Array.from({ length: 12 }, (_, i) => ({
      observer_id: 'e2eobs' + i, observer_name: 'E2E observer ' + i, count: 20 - i,
      medianSnr: 8 - i, p10Snr: 5 - i, p90Snr: 10 - i, recentMedianSnr: null, earlierMedianSnr: null,
    }));
    stub.computedStats.uniqueObservers = 12;
    stub.snrTrend = changedTrend;
    await page.route('**/api/nodes/*/analytics?days=30', (route) => route.fulfill({ contentType: 'application/json', body: JSON.stringify(stub) }));
    await page.click('#timeRangeBtns button[data-days="30"]');
    await page.waitForSelector('[data-action="heard-show-all"]');
    assert((await page.$$('[data-testid="heard-by-row"]:not([hidden])')).length === 10, 'expected 10 visible rows before Show all');
    const label = await page.$eval('[data-action="heard-show-all"]', (el) => el.textContent.trim());
    assert(label === 'Show all 12', `button label: ${label}`);
    await page.click('[data-action="heard-show-all"]');
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="heard-by-row"]:not([hidden])').length === 12);
    assert(!(await page.$('[data-action="heard-show-all"]')), 'Show all still present after expanding');
    const first = await page.$eval('[data-testid="heard-by-row"] a', (a) => a.getAttribute('href'));
    assert(first === '#/observers/e2eobs0', `first row link: ${first}`);
  });

  await test('a saved window keeps its SNR counts and reuses the analytics request', async () => {
    const saved = new URL(page.url()).hash;
    assert(new URLSearchParams(saved.split('?')[1]).get('days') === '30', 'time window missing from the link');
    await checkSnr(page, changedTrend);
    const table = page.getByRole('table', { name: 'Direct SNR distribution' });
    await table.focus();
    await page.keyboard.press('Shift+Tab');
    await page.keyboard.press('Tab');
    assert(await table.evaluate(el => el === document.activeElement), 'keyboard can reach the interval counts');

    await page.goto(BASE + '/#/home');
    await page.goBack();
    await page.waitForSelector('#timeRangeBtns button.active[data-days="30"]');
    await checkSnr(page, changedTrend);
    assert(nodeRequests.filter(r => r.startsWith('analytics?')).join(',') === 'analytics?days=7,analytics?days=30',
      'only one analytics request per window');
    assert(nodeRequests.every(r => /^(analytics|battery|hop_analytics)\?/.test(r)), 'unexpected per-node request');
  });

  await browser.close();
  console.log('\nAll node analytics heard-by E2E tests passed.');
}

run().catch((e) => { console.error(e); process.exit(1); });
