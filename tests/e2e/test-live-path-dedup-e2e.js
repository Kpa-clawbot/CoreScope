/**
 * Live map: each hop segment of a packet is animated once, however many
 * observers report it.
 *
 * A busy packet reaches the live page as dozens of WS messages (one per
 * observation) over several seconds, and most of their paths share their first
 * hops. Animating every observation's whole path replayed the same segments
 * over and over and filled the MAX_CONCURRENT_ANIMS slots, so later paths were
 * dropped. This test sends 60 observations of one packet over 40 distinct
 * 3-hop paths through real fixture repeaters, 300 ms apart (18 s in all, about
 * the spread of a busy packet on a live instance), and checks that the map
 * animates each distinct segment once and drops nothing. It also prints frame
 * timings for the PR's perf evidence.
 *
 * Animation progress is capped at 32 ms per frame, so a slow headless browser
 * (CI renders this map at about 8 fps) stretches every segment. At 300 ms
 * spacing the deduplicated paths stay well under MAX_CONCURRENT_ANIMS even
 * there; undeduplicated ones do not.
 *
 * Usage:
 *   BASE_URL=http://localhost:13581 node tests/e2e/test-live-path-dedup-e2e.js
 */
'use strict';
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:3000';
let passed = 0, failed = 0;

async function test(name, fn) {
  try { await fn(); passed++; console.log(`  ✅ ${name}`); }
  catch (e) { failed++; console.log(`  ❌ ${name}: ${e.message}`); }
}
function assert(cond, msg) { if (!cond) throw new Error(msg || 'Assertion failed'); }

async function run() {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  // Capture the shared WebSocket so the test can deliver packets through the
  // page's real handler.
  await context.addInitScript(() => {
    const OrigWS = window.WebSocket;
    window.__capturedWS = [];
    window.WebSocket = function (...args) { const ws = new OrigWS(...args); window.__capturedWS.push(ws); return ws; };
    window.WebSocket.prototype = OrigWS.prototype;
    Object.assign(window.WebSocket, { CONNECTING: 0, OPEN: 1, CLOSING: 2, CLOSED: 3 });
    // Realistic mode buffers by hash; this test covers the default per-observation path.
    localStorage.setItem('live-realistic-propagation', 'false');
  });
  const page = await context.newPage();
  page.setDefaultTimeout(20000);

  console.log(`\nLive path dedup E2E against ${BASE}\n`);
  await page.goto(`${BASE}/#/live`, { waitUntil: 'networkidle' });
  await page.waitForFunction(() =>
    window._liveNodeData && Object.keys(window._liveNodeData()).length > 20 &&
    window.HopResolver && window.HopResolver.ready() &&
    (window.__capturedWS || []).some((ws) => ws.onmessage && ws.readyState === 1));
  await page.waitForTimeout(2000); // let the initial replay settle

  // Ten repeaters with GPS and a 1-byte prefix no other loaded repeater shares.
  const nodes = await page.evaluate(() => {
    const all = Object.values(window._liveNodeData())
      .filter((n) => n.role === 'repeater' && n.lat && n.lon && n.public_key);
    const count = {};
    for (const n of all) { const p = n.public_key.slice(0, 2).toLowerCase(); count[p] = (count[p] || 0) + 1; }
    return all.filter((n) => count[n.public_key.slice(0, 2).toLowerCase()] === 1)
      .slice(0, 10).map((n) => n.public_key.toLowerCase());
  });
  if (nodes.length < 10) throw new Error(`fixture needs 10 uniquely-prefixed repeaters with GPS, found ${nodes.length}`);

  // 40 distinct paths R0 > Ra > Rb > Rc, then 20 repeats of some of them.
  const paths = [];
  for (let a = 1; a < 10 && paths.length < 40; a++) {
    for (let b = 1; b < 10 && paths.length < 40; b++) {
      if (b === a) continue;
      const c = ((a + b) % 9) + 1;
      if (c === a || c === b) continue;
      paths.push([0, a, b, c].map((i) => nodes[i]));
    }
  }
  const observations = paths.concat(paths.slice(0, 20));
  const segments = new Set();
  for (const p of paths) for (let i = 0; i < p.length - 1; i++) segments.add(p[i] + '>' + p[i + 1]);
  console.log(`     ${observations.length} observations, ${paths.length} distinct paths, ${segments.size} distinct segments`);

  await test('observations of one packet animate each segment once and drop no path', async () => {
    const stats0 = await page.evaluate(() => window._liveTestSeams.getAnimStats());
    const result = await page.evaluate(async (observations) => {
      const ws = window.__capturedWS.filter((w) => w.onmessage && w.readyState === 1).pop();
      const frames = [];
      let last = performance.now(), running = true;
      (function f(t) { frames.push(t - last); last = t; if (running) requestAnimationFrame(f); })(last);
      for (let i = 0; i < observations.length; i++) {
        const full = observations[i];
        const hops = full.map((k) => k.slice(0, 2));
        ws.onmessage({ data: JSON.stringify({ type: 'packet', data: {
          id: 'dedup-e2e-' + i,
          hash: 'e2e0dedup0000001',
          raw: '1500' + hops.join(''),
          timestamp: new Date().toISOString(),
          path_json: JSON.stringify(hops),
          resolved_path: JSON.stringify(full),
          decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { text: 'dedup e2e' }, path: { hops } },
          observer_name: 'obs-' + i,
        } }) });
        await new Promise((r) => setTimeout(r, 300));
      }
      await new Promise((r) => setTimeout(r, 4000)); // let the last animations finish
      running = false;
      frames.shift();
      frames.sort((x, y) => x - y);
      return {
        frames: frames.length,
        p95: frames[Math.floor(frames.length * 0.95)],
        worst: frames[frames.length - 1],
        over50: frames.filter((d) => d > 50).length,
      };
    }, observations);
    const stats = await page.evaluate(() => window._liveTestSeams.getAnimStats());
    const started = stats.segmentsStarted - stats0.segmentsStarted;
    const dropped = stats.pathsDropped - stats0.pathsDropped;
    console.log(`     segments animated: ${started}, paths dropped at the cap: ${dropped}`);
    console.log(`     frames: ${result.frames}, p95 ${result.p95.toFixed(1)} ms, worst ${result.worst.toFixed(1)} ms, over 50 ms: ${result.over50}`);
    assert(started <= segments.size,
      `${started} segment animations for ${segments.size} distinct segments: some were animated more than once`);
    assert(dropped === 0, `${dropped} paths were dropped at MAX_CONCURRENT_ANIMS`);
    assert(started === segments.size, `expected ${segments.size} segment animations, got ${started}`);
  });

  await test('a shared first hop is not redrawn but still delays the new segment after it', async () => {
    // Two observations, 0 > 1 > 2 and 0 > 1 > 3, delivered together as
    // Realistic mode and replay do. The second must not draw 0 > 1 again, and
    // must not draw 1 > 3 before the first path's dot has reached node 1.
    const r = await page.evaluate(async (n) => {
      const ws = window.__capturedWS.filter((w) => w.onmessage && w.readyState === 1).pop();
      const send = (i, full) => {
        const hops = full.map((k) => k.slice(0, 2));
        ws.onmessage({ data: JSON.stringify({ type: 'packet', data: {
          id: 'dedup-timing-' + i, hash: 'e2e0dedup0000002', raw: '1500' + hops.join(''),
          timestamp: new Date().toISOString(), path_json: JSON.stringify(hops), resolved_path: JSON.stringify(full),
          decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { text: 'timing' }, path: { hops } },
          observer_name: 'timing-' + i,
        } }) });
      };
      const count = () => window._liveTestSeams.getAnimStats().segmentsStarted;
      const s0 = count();
      send(0, [n[0], n[1], n[2]]);
      send(1, [n[0], n[1], n[3]]);
      const atOnce = count() - s0; // only 0 > 1 should be drawing now
      await new Promise((res) => setTimeout(res, 6000));
      return { atOnce, total: count() - s0 };
    }, nodes);
    console.log(`     segments drawing at once: ${r.atOnce}, after both paths finished: ${r.total}`);
    assert(r.atOnce === 1, `expected only the shared first segment to start at once, got ${r.atOnce}`);
    assert(r.total === 3, `expected 3 distinct segments drawn (0>1, 1>2, 1>3), got ${r.total}`);
  });

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
}

run().catch((e) => { console.error('Fatal:', e); process.exit(1); });
