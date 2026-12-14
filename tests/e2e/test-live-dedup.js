/**
 * Tests for Live page hash-based packet deduplication in the feed.
 * Injects packets by intercepting WebSocket before page loads.
 *
 * Usage:
 *   CHROMIUM_PATH=/usr/bin/chromium-browser BASE_URL=http://localhost:13581 node test-live-dedup.js
 */
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:3000';
const results = [];

async function test(name, fn) {
  try {
    await fn();
    results.push({ name, pass: true });
    console.log(`  ✅ ${name}`);
  } catch (err) {
    results.push({ name, pass: false, error: err.message });
    console.log(`  ❌ ${name}: ${err.message}`);
  }
}

function assert(condition, msg) {
  if (!condition) throw new Error(msg || 'Assertion failed');
}

async function run() {
  console.log('Launching Chromium for Live dedup tests...');
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage']
  });
  const context = await browser.newContext();

  // Patch WebSocket BEFORE any page script runs
  await context.addInitScript(() => {
    const OrigWS = window.WebSocket;
    window.__capturedWS = [];
    window.WebSocket = function(...args) {
      const ws = new OrigWS(...args);
      window.__capturedWS.push(ws);
      return ws;
    };
    window.WebSocket.prototype = OrigWS.prototype;
    window.WebSocket.CONNECTING = OrigWS.CONNECTING;
    window.WebSocket.OPEN = OrigWS.OPEN;
    window.WebSocket.CLOSING = OrigWS.CLOSING;
    window.WebSocket.CLOSED = OrigWS.CLOSED;
  });

  const page = await context.newPage();
  page.setDefaultTimeout(15000);

  console.log(`\nRunning Live dedup tests against ${BASE}\n`);

  // Helper: navigate to live page, wait for feed, clear initial items
  async function setupLivePage() {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'networkidle' });
    await page.waitForSelector('#liveFeed', { timeout: 10000 });
    await page.waitForTimeout(3000); // let WS connect + initial replay
    // Clear feed
    await page.evaluate(() => {
      document.getElementById('liveFeed').querySelectorAll('.live-feed-item').forEach(el => el.remove());
    });
  }

  // Helper: inject a packet via captured WS
  function injectPkt(hash, observer, type, text, id) {
    return page.evaluate(({hash, observer, type, text, id}) => {
      // Find the last active WebSocket with an onmessage handler
      const wsList = window.__capturedWS || [];
      let ws = null;
      for (let i = wsList.length - 1; i >= 0; i--) {
        if (wsList[i].onmessage && wsList[i].readyState === 1) { ws = wsList[i]; break; }
      }
      if (!ws) throw new Error('No active WebSocket found (count: ' + wsList.length + ')');
      ws.onmessage({ data: JSON.stringify({ type: 'packet', data: {
        id: id || 'test-' + Math.random().toString(36).slice(2),
        hash: hash || undefined,
        raw: 'AABB' + (hash || '0000').slice(0, 4),
        decoded: {
          header: { payloadTypeName: type || 'GRP_TXT' },
          payload: { text: text || 'test msg' },
          path: { hops: ['ab', 'cd'] }
        },
        snr: 10, rssi: -85, observer_name: observer || 'obs1'
      }})});
    }, {hash, observer, type, text, id});
  }

  await setupLivePage();

  await test('Duplicate hash packets produce single feed entry', async () => {
    const HASH = 'aabbccdd11223344';
    await injectPkt(HASH, 'observer-A', 'GRP_TXT', 'hello');
    await injectPkt(HASH, 'observer-B', 'GRP_TXT', 'hello');
    await page.waitForTimeout(300);

    const items = await page.$$eval(`.live-feed-item[data-hash="${HASH}"]`, els => els.length);
    assert(items === 1, `Expected 1 feed item for hash, got ${items}`);

    // Check observation badge shows 2
    const badgeText = await page.$eval(`.live-feed-item[data-hash="${HASH}"] .badge-obs`, el => el.textContent);
    assert(badgeText.includes('2'), `Badge should show 2, got "${badgeText}"`);
  });

  // Clear feed between tests
  await page.evaluate(() => {
    document.getElementById('liveFeed').querySelectorAll('.live-feed-item').forEach(el => el.remove());
  });

  await test('Different hash packets produce separate feed entries', async () => {
    await injectPkt('bbbb111122223333', 'obs1', 'ADVERT', '', 'b1');
    await injectPkt('cccc444455556666', 'obs1', 'TXT_MSG', 'direct', 'c1');
    await page.waitForTimeout(300);

    const count = await page.$$eval('.live-feed-item', els => els.length);
    assert(count === 2, `Expected 2 items, got ${count}`);
  });

  await page.evaluate(() => {
    document.getElementById('liveFeed').querySelectorAll('.live-feed-item').forEach(el => el.remove());
  });

  await test('Rapid sequential duplicates (5 observers) aggregate correctly', async () => {
    const HASH = 'dddddddd33333333';
    for (let i = 0; i < 5; i++) {
      await injectPkt(HASH, 'obs-' + i, 'GRP_TXT', 'flood', 'td-' + i);
    }
    await page.waitForTimeout(300);

    const items = await page.$$eval(`.live-feed-item[data-hash="${HASH}"]`, els => els.length);
    assert(items === 1, `Expected 1 feed item for 5 observations, got ${items}`);

    const badgeText = await page.$eval(`.live-feed-item[data-hash="${HASH}"] .badge-obs`, el => el.textContent);
    assert(badgeText.includes('5'), `Badge should show 5, got "${badgeText}"`);
  });

  await page.evaluate(() => {
    document.getElementById('liveFeed').querySelectorAll('.live-feed-item').forEach(el => el.remove());
  });

  await test('Same hash same observer still deduplicates', async () => {
    const HASH = 'eeeeeeee44444444';
    await injectPkt(HASH, 'same-obs', 'GRP_TXT', 'dup', 'e1');
    await injectPkt(HASH, 'same-obs', 'GRP_TXT', 'dup', 'e2');
    await page.waitForTimeout(300);

    const count = await page.$$eval(`.live-feed-item[data-hash="${HASH}"]`, els => els.length);
    assert(count === 1, `Expected 1 feed item, got ${count}`);
  });

  await page.evaluate(() => {
    document.getElementById('liveFeed').querySelectorAll('.live-feed-item').forEach(el => el.remove());
  });

  await test('Packets without hash are not deduplicated', async () => {
    await injectPkt(null, 'obs1', 'ACK', '', 'nh1');
    await injectPkt(null, 'obs2', 'ACK', '', 'nh2');
    await page.waitForTimeout(300);

    const count = await page.$$eval('.live-feed-item', els => els.length);
    assert(count === 2, `Expected 2 items for no-hash packets, got ${count}`);
  });

  // A busy packet is heard by dozens of observers over several seconds, and
  // each observation arrives as its own WS message. Repeat observations must
  // update the existing row where it is: hiding it again (live-feed-enter is
  // opacity 0) and moving it to the top made the feed flicker.
  //
  // burst() delivers n observations of one hash synchronously in the page,
  // the way a WS backlog does, and returns the time the page spent on them.
  function burst(hash, n, startTs) {
    return page.evaluate(({hash, n, startTs}) => {
      const wsList = window.__capturedWS || [];
      let ws = null;
      for (let i = wsList.length - 1; i >= 0; i--) {
        if (wsList[i].onmessage && wsList[i].readyState === 1) { ws = wsList[i]; break; }
      }
      if (!ws) throw new Error('No active WebSocket found');
      const t0 = performance.now();
      for (let i = 0; i < n; i++) {
        ws.onmessage({ data: JSON.stringify({ type: 'packet', data: {
          id: hash + '-burst-' + i,
          hash: hash,
          raw: 'AABB' + hash.slice(0, 4),
          timestamp: new Date(startTs + i * 100).toISOString(),
          decoded: {
            header: { payloadTypeName: 'GRP_TXT' },
            payload: { text: 'burst' },
            path: { hops: ['ab', 'cd'] }
          },
          snr: 10, rssi: -85, observer_name: 'burst-obs-' + i
        }})});
      }
      return performance.now() - t0;
    }, {hash, n, startTs});
  }

  function clearFeed() {
    return page.evaluate(() => {
      document.getElementById('liveFeed').querySelectorAll('.live-feed-item').forEach(el => el.remove());
    });
  }

  await clearFeed();

  await test('Repeat observations update the row in place: no fade, no move', async () => {
    const BUSY = 'f1f1f1f1aaaa0001';
    const NEWER = 'f2f2f2f2bbbb0002';
    const t0 = Date.now();
    await burst(BUSY, 1, t0);
    await burst(NEWER, 1, t0 + 50);
    await page.waitForTimeout(300); // let the entry animation of both rows finish

    // Watch the busy row from here on: it must never be re-inserted and must
    // never get live-feed-enter (opacity 0) back.
    await page.evaluate((hash) => {
      const feed = document.querySelector('#liveFeed .panel-content');
      const row = feed.querySelector(`.live-feed-item[data-hash="${hash}"]`);
      window.__rowWatch = { reinserted: 0, hidden: 0 };
      window.__rowObs = new MutationObserver((ms) => {
        for (const m of ms) {
          if (m.type === 'childList') {
            for (const n of m.addedNodes) if (n === row) window.__rowWatch.reinserted++;
          } else if (m.target === row && row.classList.contains('live-feed-enter')) {
            window.__rowWatch.hidden++;
          }
        }
      });
      window.__rowObs.observe(feed, { childList: true });
      window.__rowObs.observe(row, { attributes: true, attributeFilter: ['class'] });
    }, BUSY);

    const ms = await burst(BUSY, 50, t0 + 1000);
    await page.waitForTimeout(300);
    console.log(`     (50 repeat observations took ${ms.toFixed(1)} ms in the page)`);

    const watch = await page.evaluate(() => { window.__rowObs.disconnect(); return window.__rowWatch; });
    assert(watch.reinserted === 0, `Row was re-inserted ${watch.reinserted} times`);
    assert(watch.hidden === 0, `Row got live-feed-enter (opacity 0) ${watch.hidden} times`);

    const rows = await page.$$eval('#liveFeed .live-feed-item', els => els.map(e => e.dataset.hash));
    assert(rows.filter(h => h === BUSY).length === 1, `Expected 1 row for ${BUSY}, got ${rows.join(',')}`);
    assert(rows[0] === NEWER && rows[1] === BUSY,
      `Busy row should stay below the newer packet, order was ${rows.slice(0, 2).join(',')}`);

    const badgeText = await page.$eval(`.live-feed-item[data-hash="${BUSY}"] .badge-obs`, el => el.textContent);
    assert(badgeText.includes('51'), `Badge should show 51, got "${badgeText}"`);
    const ts = await page.$eval(`.live-feed-item[data-hash="${BUSY}"] .feed-time`, el => Number(el.dataset.ts));
    const lastTs = new Date(new Date(t0 + 1000 + 49 * 100).toISOString()).getTime();
    assert(ts === lastTs, `Row time should be the latest observation (${lastTs}), got ${ts}`);
  });

  await clearFeed();

  await test('Repeat observation of a trimmed row brings it back at the top, feed stays at 25', async () => {
    const OLD = 'f3f3f3f3cccc0003';
    const t0 = Date.now();
    await burst(OLD, 1, t0);
    for (let i = 0; i < 25; i++) {
      await burst('f4f4f4f4dddd' + String(i).padStart(4, '0'), 1, t0 + 10 + i);
    }
    let present = await page.$$eval(`.live-feed-item[data-hash="${OLD}"]`, els => els.length);
    assert(present === 0, `Row should have been trimmed after 25 newer packets, found ${present}`);

    await burst(OLD, 1, t0 + 500);
    await page.waitForTimeout(300);
    const rows = await page.$$eval('#liveFeed .live-feed-item', els => els.map(e => e.dataset.hash));
    assert(rows[0] === OLD, `Trimmed row should come back at the top, first was ${rows[0]}`);
    assert(rows.length === 25, `Feed should stay at 25 rows, has ${rows.length}`);
    const badgeText = await page.$eval(`.live-feed-item[data-hash="${OLD}"] .badge-obs`, el => el.textContent);
    assert(badgeText.includes('2'), `Badge should show 2, got "${badgeText}"`);
  });

  await browser.close();

  const passed = results.filter(r => r.pass).length;
  const failed = results.filter(r => !r.pass).length;
  console.log(`\n${passed}/${results.length} tests passed${failed ? `, ${failed} failed` : ''}`);
  process.exit(failed > 0 ? 1 : 0);
}

run().catch(err => {
  console.error('Fatal error:', err);
  process.exit(1);
});
