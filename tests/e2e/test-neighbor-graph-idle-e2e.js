#!/usr/bin/env node
/**
 * Neighbor Graph: once the force layout has settled, the canvas is painted only
 * when something changes. It used to be painted 60 times a second for as long as
 * the tab was open.
 *
 * Playwright's clock drives requestAnimationFrame, so settling (about 1,400
 * frames) takes no real time.
 *
 * Usage: BASE_URL=http://localhost:13581 node tests/e2e/test-neighbor-graph-idle-e2e.js
 */
'use strict';
const { chromium } = require('playwright');
const assert = require('node:assert');

const BASE = process.env.BASE_URL || 'http://localhost:13581';

function graph() {
  const pk = i => ('a' + i.toString(16)).padEnd(64, '0');
  const nodes = [], edges = [];
  for (let i = 0; i < 12; i++) {
    nodes.push({ pubkey: pk(i), name: 'n' + i, role: 'repeater', neighbor_count: 2 });
    edges.push({ source: pk(i), target: pk((i + 1) % 12), score: 0.9, ambiguous: false });
  }
  return { nodes, edges, stats: {} };
}

(async () => {
  const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH || undefined, args: ['--no-sandbox', '--disable-gpu'] });
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  await page.clock.install();
  await page.addInitScript(() => {
    // One clearRect of the graph canvas is one painted frame.
    window.__frames = 0;
    const clear = CanvasRenderingContext2D.prototype.clearRect;
    CanvasRenderingContext2D.prototype.clearRect = function (...args) {
      if (this.canvas.id === 'ngCanvas') window.__frames++;
      return clear.apply(this, args);
    };
  });
  await page.route('**/api/analytics/neighbor-graph*', route => route.fulfill({ contentType: 'application/json', body: JSON.stringify(graph()) }));
  await page.goto(BASE + '/#/analytics?tab=neighbor-graph', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#ngCanvas');
  // Frames painted by an action and the ms after it. The installed clock also
  // runs by itself, so the count starts before the action.
  const frames = async (ms, action) => {
    const before = await page.evaluate(() => window.__frames);
    if (action) await action();
    await page.clock.runFor(ms);
    return await page.evaluate(() => window.__frames) - before;
  };

  const settling = await frames(1000);
  assert.ok(settling > 20, `the layout animates while it settles (${settling} frames in 1 s)`);
  await page.clock.runFor(40000);
  assert.strictEqual(await frames(5000), 0, 'a settled graph is not painted again');
  console.log('  ✅ a settled graph is not painted again');

  const canvas = page.locator('#ngCanvas');
  const zoom = await frames(200, () => canvas.dispatchEvent('wheel', { deltaY: -200, clientX: 400, clientY: 400 }));
  assert.ok(zoom >= 1 && zoom < 10, `zooming paints the new view and stops (${zoom} frames)`);
  const pan = await frames(200, () => canvas.press('ArrowLeft'));
  assert.ok(pan >= 1 && pan < 10, `panning by key paints the new view and stops (${pan} frames)`);
  console.log('  ✅ zoom and pan paint the changed view');

  const themed = await frames(200, () => page.evaluate(() => window.dispatchEvent(new CustomEvent('theme-refresh'))));
  assert.ok(themed >= 1, 'a theme change paints the new colours');
  console.log('  ✅ a theme change paints the new colours');

  assert.ok(await frames(1000, () => page.locator('#ngMinScore').fill('10')) > 20, 'a filter change settles the graph again');
  console.log('  ✅ a filter change settles the graph again');

  assert.deepStrictEqual(errors, []);
  await browser.close();
})().catch(e => { console.error('  ❌', e.message); process.exit(1); });
