/**
 * E2E regression for #1180 review must-fix:
 *   MediaQueryList 'change' listener leak in wireLiveCollapseToggles().
 *
 * SPA navigates to /#/live, then bounces /#/explore ↔ /#/live N times.
 * Each /#/live mount re-runs the wiring IIFE; without a guard, every
 * mount calls narrowMql.addEventListener('change', applyForViewport)
 * against a process-global MediaQueryList instance, so listeners
 * accumulate without bound.
 *
 * live.js exposes a debug seam: window.__liveMQLBindCount is incremented
 * exactly when the MQL listener is registered. After 5 round-trips it
 * MUST be ≤ 1.
 *
 * Run: BASE_URL=http://localhost:13581 node test-live-mql-leak-1180-e2e.js
 */
'use strict';
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';

let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }

async function gotoHash(page, hash) {
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  // Allow router to run
  await page.waitForTimeout(150);
}

(async () => {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });

  console.log(`\n=== #1180 MQL listener leak E2E against ${BASE} ===`);

  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(8000);
  page.on('pageerror', (e) => console.error('[pageerror]', e.message));

  await step('initial /#/live load registers MQL listener at most once', async () => {
    await page.goto(BASE + '/#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveHeader, .live-header', { timeout: 8000 });
    await page.waitForTimeout(300);
    const count = await page.evaluate(() => window.__liveMQLBindCount);
    assert(typeof count === 'number',
      'window.__liveMQLBindCount missing — debug seam not exposed by live.js');
    assert(count <= 1, `expected MQL bind count ≤ 1 after first mount, got ${count}`);
  });

  await step('5 SPA round-trips do NOT accumulate MQL listeners', async () => {
    for (let i = 0; i < 5; i++) {
      await gotoHash(page, '#/packets');
      await page.waitForTimeout(80);
      await gotoHash(page, '#/live');
      await page.waitForSelector('#liveHeader, .live-header', { timeout: 8000 });
      await page.waitForTimeout(120);
    }
    const count = await page.evaluate(() => window.__liveMQLBindCount);
    assert(typeof count === 'number',
      'window.__liveMQLBindCount missing after navigations');
    assert(count <= 1,
      `MQL listener leak: bind count after 5 round-trips = ${count}, expected ≤ 1`);
  });

  await ctx.close();

  await step('#2767 only the mounted Live drag manager handles viewport changes', async () => {
    const panel = await browser.newPage({ viewport: { width: 1200, height: 800 } });
    panel.setDefaultTimeout(8000);
    await panel.goto(BASE + '/#/tools', { waitUntil: 'domcontentloaded' });
    await panel.waitForSelector('.tools-landing');
    await panel.evaluate(() => {
      window.dragCalls = [];
      for (const method of ['handleResize', 'disable', 'enable']) {
        const original = DragManager.prototype[method];
        DragManager.prototype[method] = function (...args) {
          window.dragCalls.push(this === window._liveDragMgr ? method : 'stale ' + method);
          return original.apply(this, args);
        };
      }
    });

    for (let i = 0; i < 3; i++) {
      if (i > 0) {
        await panel.evaluate(() => { location.hash = '#/tools'; });
        await panel.waitForSelector('.tools-landing');
      }
      await panel.evaluate(() => {
        window.previousDragMgr = window._liveDragMgr;
        location.hash = '#/live';
      });
      await panel.waitForFunction(() => document.querySelector('#liveFeed') &&
        window._liveDragMgr && window._liveDragMgr !== window.previousDragMgr);
    }

    // Cross the drag breakpoint and wait for the active manager's debounced clamp.
    await panel.evaluate(() => { window.dragCalls.length = 0; });
    await panel.setViewportSize({ width: 640, height: 800 });
    await panel.waitForFunction(() => window.dragCalls.includes('disable') &&
      window.dragCalls.includes('handleResize'));
    const active = await panel.evaluate(() => {
      const calls = window.dragCalls.splice(0);
      // Leave in the same task that queues another 200 ms resize debounce.
      window.dispatchEvent(new Event('resize'));
      location.hash = '#/tools';
      return calls;
    });
    await panel.waitForSelector('.tools-landing');
    await panel.waitForTimeout(350);
    const queued = await panel.evaluate(() => window.dragCalls.splice(0));
    await panel.setViewportSize({ width: 1200, height: 800 });
    await panel.waitForTimeout(350);
    const away = await panel.evaluate(() => window.dragCalls);
    await panel.close();

    assert(active.sort().join() === 'disable,handleResize',
      `expected one breakpoint change and one clamp on the current manager, got ${active}`);
    assert(!queued.some(call => call.includes('handleResize')), `queued clamp ran after leaving Live: ${queued}`);
    assert(away.length === 0, `viewport change on Tools reached Live managers: ${away}`);
  });

  await step('#2767 a single corner click moves the feed once after a narrow viewport', async () => {
    const panel = await browser.newPage({ viewport: { width: 1200, height: 800 } });
    try {
      await panel.goto(BASE + '/#/live', { waitUntil: 'domcontentloaded' });
      const feed = panel.locator('#liveFeed');
      await panel.waitForSelector('#liveFeed[data-position="bl"]');
      await panel.setViewportSize({ width: 640, height: 800 });
      await panel.waitForFunction(() => !window._liveDragMgr.enabled);
      await panel.setViewportSize({ width: 1200, height: 800 });
      await panel.waitForFunction(() => window._liveDragMgr.enabled);
      await feed.locator('.panel-corner-btn').click();
      const corner = await feed.getAttribute('data-position');
      assert(corner === 'tl', 'one click should move the feed from bl to tl, got ' + corner);
    } finally {
      await panel.close();
    }
  });

  await browser.close();
  console.log(`\n=== Results: passed ${passed} failed ${failed} ===`);
  process.exit(failed > 0 ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
