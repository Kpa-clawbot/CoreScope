/**
 * Labels that say what a number covers.
 *
 * - Packets: a list the server cut off says so next to the count.
 * - Analytics and observer detail: no time window longer than the packets the
 *   server keeps; "All data" names that period.
 * - Distance: the histogram is in the unit of the page.
 * - Home: the bars of a node are its last packets, and a packet it did not
 *   send does not name it as the sender.
 *
 * Usage:
 *   BASE_URL=http://localhost:13581 node tests/e2e/test-labels-windows-e2e.js
 */
'use strict';
const { chromium } = require('playwright');
const assert = require('assert');

const BASE = process.env.BASE_URL || 'http://localhost:3000';
let passed = 0, failed = 0;

async function test(name, fn) {
  try { await fn(); passed++; console.log(`  ✅ ${name}`); }
  catch (e) { failed++; console.log(`  ❌ ${name}: ${e.message}`); }
}

async function run() {
  console.log(`Labels and windows E2E against ${BASE}\n`);
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));

  // Changes the JSON answer of one endpoint.
  const patch = (path, change) => page.route(u => u.pathname === path, async route => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: change(await res.json()) });
  });
  const open = async hash => { await page.goto('about:blank'); await page.goto(BASE + hash, { waitUntil: 'domcontentloaded' }); };
  const texts = sel => page.$$eval(sel, els => els.map(e => e.textContent.trim()));

  await patch('/api/config/client', c => Object.assign(c, { packetRetentionHours: 336 }));

  await test('a cut-off packet list names its cap, a complete one does not', async () => {
    let total = 0;
    await patch('/api/packets', d => Object.assign(d, total ? { total } : { total: d.packets.length }));
    await open('/#/packets?timeWindow=0');
    await page.waitForSelector('#pktBody tr[data-hash]', { timeout: 20000 });
    assert.strictEqual((await texts('#pktCapNote'))[0], '');
    total = 123456;
    await open('/#/packets?timeWindow=0');
    await page.waitForFunction(() => /^from the newest [\d.,\s]+ of 123.456 packets in this selection$/.test(document.getElementById('pktCapNote')?.textContent || ''), null, { timeout: 20000 });
    assert.ok((await texts('#fTimeWindow option')).includes('Everything loaded'));
  });

  await test('A Roles link defers Overview requests until the selected window is needed (#1778)', async () => {
    const bulk = ['channels', 'hash-collisions', 'hash-sizes', 'relay-airtime-share', 'rf', 'topology'];
    const seen = [];
    const record = req => {
      const url = new URL(req.url());
      const name = url.pathname.split('/').pop();
      if (url.pathname.startsWith('/api/analytics/') && bulk.includes(name)) seen.push({ name, window: url.searchParams.get('window') });
    };
    await page.route('**/api/analytics/roles', route => route.fulfill({ json: {
      totalNodes: 1, roles: [{ role: 'repeater', nodeCount: 1 }],
    } }));
    page.on('request', record);
    try {
      await open('/#/analytics?tab=roles');
      await page.waitForSelector('#rolesTable tbody tr');
      assert.deepStrictEqual(seen, []);
      await page.selectOption('#analyticsTimeWindow', '1h');
      await page.waitForSelector('#rolesTable tbody tr');
      assert.deepStrictEqual(seen, []);
      await page.click('#analyticsTabs [data-tab="overview"]');
      await page.waitForSelector('#analyticsContent .stat-card');
      assert.deepStrictEqual(seen.map(r => r.name).sort(), bulk);
      for (const r of seen) assert.strictEqual(r.window, r.name === 'hash-collisions' ? null : '1h', r.name);
    } finally {
      page.off('request', record);
    }
  });

  await test('Scopes keeps its selected window through theme and timer refreshes (#1778)', async () => {
    const view = await browser.newPage();
    try {
      await view.clock.install();
      await view.goto(BASE + '/#/home');
      await view.waitForFunction(() => window.SITE_CONFIG && _themeRefreshTimer === null);
      const calls = await view.evaluateHandle(() => {
        const get = window.api;
        const windows = [];
        window.api = (path, options) => {
          if (!path.startsWith('/scope-stats?')) return get(path, options);
          const win = new URL(path, location.origin).searchParams.get('window');
          windows.push(win);
          return Promise.resolve({ summary: { scoped: win === '1h' ? 1 : 24, unscoped: 0, unknownScope: 0 } });
        };
        return windows;
      });
      await view.goto(BASE + '/#/analytics?tab=scopes');
      const scoped = view.locator('#scopes-cards .stat-value').nth(1);
      await scoped.waitFor();
      assert.strictEqual(await scoped.textContent(), '24');
      await view.evaluate(() => window.dispatchEvent(new CustomEvent('theme-refresh')));
      await view.locator('#analyticsContent [data-win="1h"]').click();
      assert.strictEqual(await scoped.textContent(), '1');
      await view.clock.fastForward(60000);
      assert.strictEqual(await view.locator('#analyticsContent [data-win].active').getAttribute('data-win'), '1h');
      assert.strictEqual(await scoped.textContent(), '1', 'timer showed a different window from the active button');
      assert.deepStrictEqual(await calls.jsonValue(), ['24h', '1h', '1h']);
    } finally {
      await view.close();
    }
  });

  await test('Analytics offers no window beyond the retention', async () => {
    await open('/#/analytics');
    await page.waitForFunction(() => document.querySelector('#analyticsTimeWindow option')?.textContent === 'All data (up to 14 days)', null, { timeout: 20000 });
    assert.deepStrictEqual(await texts('#analyticsTimeWindow option'), ['All data (up to 14 days)', 'Last 1 hour', 'Last 24 hours', 'Last 7 days']);
  });

  await test('a shared link with a longer window keeps its selection', async () => {
    await open('/#/analytics?window=30d');
    await page.waitForFunction(() => document.querySelector('#analyticsTimeWindow option')?.textContent === 'All data (up to 14 days)', null, { timeout: 20000 });
    assert.strictEqual(await page.inputValue('#analyticsTimeWindow'), '30d');
  });

  await test('observer detail keeps one entry for everything the server has', async () => {
    const id = (await (await page.request.get(BASE + '/api/observers')).json()).observers[0].id;
    await open('/#/observers/' + encodeURIComponent(id));
    await page.waitForFunction(() => document.querySelector('#obsDaysSelect option:last-child')?.textContent === 'All data (up to 14 days)', null, { timeout: 20000 });
    assert.deepStrictEqual(await texts('#obsDaysSelect option'), ['24 Hours', '3 Days', '7 Days', 'All data (up to 14 days)']);
    assert.strictEqual(await page.inputValue('#obsDaysSelect'), '7');
  });

  await test('the Distance histogram follows the unit of the page', async () => {
    await patch('/api/analytics/distance', d => Object.assign(d, {
      distHistogram: { min: 16.0934, max: 48.2802, bins: [{ x: 16.0934, w: 16.0934, count: 3 }, { x: 32.1868, w: 16.0934, count: 1 }] },
    }));
    await page.addInitScript(() => { if (location.host) localStorage.setItem('meshcore-distance-unit', 'mi'); });
    await open('/#/analytics?tab=distance');
    const section = page.locator('.analytics-section', { hasText: 'Hop Distance Distribution (mi)' });
    await section.waitFor({ timeout: 20000 });
    const svg = await section.textContent();
    assert.ok(svg.includes('10.0') && svg.includes('20.0') && !svg.includes('16.1'), svg);
  });

  await test('Home distinguishes 24-hour reports from loaded packets (#2622)', async () => {
    await patch('/api/stats', s => ({ ...s, totalTransmissions: 1, packetsLast24h: 3 }));
    await page.addInitScript(() => {
      if (location.host) localStorage.setItem('meshcore-user-level', 'experienced');
    });
    await open('/#/home');
    await page.waitForSelector('#homeStats .home-stat');
    const stats = await page.locator('#homeStats').innerText();
    assert.match(stats, /1\s+Packets/);
    assert.match(stats, /3\s+Reports, 24h/);
    assert.ok(stats.includes('TX') && stats.includes('RX') && /firmware/i.test(stats));
  });

  await test('Home: last packets per hour, and who sent them', async () => {
    const pk = 'ab'.repeat(32);
    const now = new Date().toISOString();
    const packet = (hash, pubKey) => ({ hash, payload_type: 4, timestamp: now, observer_name: 'Obs', decoded_json: JSON.stringify({ pubKey }) });
    await page.route(u => u.pathname === '/api/nodes/' + pk + '/health', route => route.fulfill({ json: {
      node: { public_key: pk, name: 'Mine', role: 'repeater', last_seen: now }, observers: [],
      stats: { lastHeard: now, packetsToday: 2, avgHops: 7 },
      recentPackets: [packet('h1', pk), packet('h2', 'cd'.repeat(32))],
    } }));
    await page.addInitScript(k => {
      if (!location.host) return; // about:blank has no storage
      localStorage.setItem('meshcore-user-level', 'experienced');
      localStorage.setItem('meshcore-my-nodes', JSON.stringify([{ pubkey: k, name: 'Mine' }]));
    }, pk);
    await open('/#/home');
    await page.waitForSelector('.my-node-card .home-spark-label', { timeout: 20000 });
    assert.deepStrictEqual(await texts('.home-spark-label'), ['Last 2 packets, by hour (24h)']);
    await page.click('.my-node-card .mnc-name');
    await page.waitForSelector('.timeline-item');
    const first = async i => { await page.locator('.timeline-item').nth(i).click(); return (await texts('.journey-node .node-meta'))[0]; };
    assert.strictEqual(await first(0), 'Sender');
    assert.strictEqual(await first(1), 'Sender, relay or recipient');
  });

  await test('Analytics distinguishes observer reports from packet hashes and firmware counters', async () => {
    await patch('/api/analytics/rf', d => Object.assign(d, { totalTransmissions: 0, totalAllPackets: 4, totalPackets: 3 }));
    await open('/#/analytics?tab=overview');
    await page.waitForSelector('#analyticsContent .stat-card');
    assert.deepStrictEqual((await texts('#analyticsContent .stat-value')).slice(0, 2), ['0', '3']);
    assert.deepStrictEqual((await texts('#analyticsContent .stat-label')).slice(0, 2), ['Distinct packet hashes', 'Reports with SNR']);
    const overview = await page.innerText('#analyticsContent');
    assert.match(overview, /observer reports/i);
    assert.match(overview, /firmware counters/i);
  });

  await test('no page errors', async () => assert.deepStrictEqual(errors, []));
  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
}

run().catch(e => { console.error(e); process.exit(1); });
