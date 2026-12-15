/**
 * Live page: what it counts, what its node filter finds and how far back its
 * rewind reaches.
 *
 * - A packet heard by several observers is one packet in "pkts" and "/min".
 * - The node filter reads the path each observer reported (path_json; a
 *   broadcast has no decoded path) and needs a hop that can only be that node.
 * - Rewind starts at the beginning of the chosen span and reads on page after
 *   page, instead of the newest 2,000 packets and then live.
 *
 * Usage:
 *   BASE_URL=http://localhost:13581 node tests/e2e/test-live-counts-filter-e2e.js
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
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  await context.addInitScript(() => {
    const OrigWS = window.WebSocket;
    window.__capturedWS = [];
    window.WebSocket = function (...args) { const ws = new OrigWS(...args); window.__capturedWS.push(ws); return ws; };
    window.WebSocket.prototype = OrigWS.prototype;
    Object.assign(window.WebSocket, { CONNECTING: 0, OPEN: 1, CLOSING: 2, CLOSED: 3 });
  });
  const page = await context.newPage();
  page.setDefaultTimeout(20000);
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));

  console.log(`\nLive counts, filter and rewind E2E against ${BASE}\n`);
  await page.goto(`${BASE}/#/live`, { waitUntil: 'networkidle' });
  await page.waitForFunction(() =>
    window._liveNodeData && Object.keys(window._liveNodeData()).length > 20 &&
    window.HopResolver && window.HopResolver.ready() &&
    (window.__capturedWS || []).some((ws) => ws.onmessage && ws.readyState === 1));
  // As a broadcast: the path is in path_json only.
  await page.evaluate(() => {
    window.__send = (hash, hops, i) => {
      const ws = window.__capturedWS.filter((w) => w.onmessage && w.readyState === 1).pop();
      ws.onmessage({ data: JSON.stringify({ type: 'packet', data: {
        id: hash + i, hash, raw: '15', timestamp: new Date().toISOString(), path_json: JSON.stringify(hops),
        decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { text: 'counts' } }, observer_name: 'obs-' + i,
      } }) });
    };
  });
  const count = () => page.evaluate(() => Number(document.getElementById('livePktCount').textContent));
  const rows = () => page.evaluate(() => [...document.querySelectorAll('.live-feed-item')].map((e) => e.dataset.hash));

  // One repeater with a prefix of its own, and one prefix that two share.
  const n = await page.evaluate(() => {
    const own = window.HopResolver;
    const nodes = Object.values(window._liveNodeData()).filter((x) => x.role === 'repeater');
    const unique = nodes.find((x) => own.certainNode(x.public_key.slice(0, 2)));
    const shared = nodes.find((x) => !own.certainNode(x.public_key.slice(0, 2)));
    return { unique: unique && unique.public_key, shared: shared && shared.public_key };
  });
  assert.ok(n.unique && n.shared, 'fixture needs a unique and a shared 1-byte prefix');

  await test('a packet heard by five observers counts once', async () => {
    const before = await count();
    await page.evaluate((hop) => { for (let i = 0; i < 5; i++) window.__send('e2ecount00000001', [hop], i); }, n.unique.slice(0, 2));
    await page.evaluate((hop) => window.__send('e2ecount00000002', [hop], 0), n.unique.slice(0, 2));
    assert.strictEqual((await count()) - before, 2);
  });

  await test('the node filter finds a relay, and not a prefix two repeaters share', async () => {
    const shown = async (key, hash) => {
      await page.evaluate((k) => window._liveSetNodeFilter([k]), key);
      await page.evaluate(([hop, h]) => window.__send(h, [hop], 0), [key.slice(0, 2), hash]);
      return (await rows()).includes(hash);
    };
    assert.strictEqual(await shown(n.unique, 'e2efilter0000001'), true, 'the certain relay is in the feed');
    assert.strictEqual(await shown(n.shared, 'e2efilter0000002'), false, 'the shared prefix is not');
    assert.ok(!(await rows()).includes('e2efilter0000001'), 'the feed is rebuilt for the new filter');
    await page.evaluate(() => window._liveSetNodeFilter([]));
  });

  await test('Favorites only rebuilds the feed with what a favorite relayed', async () => {
    await page.evaluate((k) => {
      localStorage.setItem('meshcore-favorites', JSON.stringify([k]));
      const t = document.getElementById('liveFavoritesToggle');
      t.checked = true; t.dispatchEvent(new Event('change'));
    }, n.unique);
    const shown = await rows();
    assert.ok(shown.includes('e2efilter0000001'), 'relayed by the favorite');
    assert.ok(!shown.includes('e2efilter0000002'), 'only a prefix the favorite does not have');
    await page.evaluate(() => {
      localStorage.removeItem('meshcore-favorites');
      const t = document.getElementById('liveFavoritesToggle');
      t.checked = false; t.dispatchEvent(new Event('change'));
    });
  });

  await test('rewind reads the span from its start, page after page, then goes live', async () => {
    const calls = [];
    const total = 2003; // one full page and three packets
    const now = Date.now();
    await page.route('**/api/packets?*', (route) => {
      const q = new URL(route.request().url()).searchParams;
      if (!q.get('since')) return route.continue();
      const offset = Number(q.get('offset')), limit = Number(q.get('limit'));
      calls.push({ order: q.get('order'), offset, spanH: (now - Date.parse(q.get('since'))) / 36e5 });
      const packets = [];
      for (let i = offset; i < Math.min(total, offset + limit); i++) {
        const at = new Date(now - 6 * 36e5 + i * 10).toISOString();
        packets.push({ id: i, hash: 'rw' + i, first_seen: at, timestamp: at, path_json: '[]', decoded_json: '{"type":"GRP_TXT"}' });
      }
      return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ packets, total }) });
    });
    await page.evaluate(() => document.querySelector('.vcr-scope-btn[data-scope="21600000"]').click());
    await page.click('#vcrRewindBtn');
    await page.waitForFunction(() => window._liveVCR().mode === 'REPLAY' && window._liveVCR().buffer.length === 2000);
    assert.strictEqual(await page.evaluate(() => window._liveVCR().buffer[0].pkt.hash), 'rw0');
    await page.evaluate(() => { window._liveVCR().speed = 1e6; });
    await page.waitForFunction(() => window._liveVCR().mode === 'LIVE', null, { timeout: 120000 });
    assert.deepStrictEqual(calls.map((c) => c.offset), [0, 2000, 2003]);
    assert.ok(calls.every((c) => c.order === 'asc' && Math.abs(c.spanH - 6) < 0.1), JSON.stringify(calls));
  });

  await test('no page errors', async () => assert.deepStrictEqual(errors, []));

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
}

run().catch((e) => { console.error('Fatal:', e); process.exit(1); });
