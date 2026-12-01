#!/usr/bin/env node
/**
 * E2E (#2508, #2509, #2510): Nodes and Home layout on a touch phone.
 *
 * Measures the real pages in Chromium with touch emulation, so the
 * `(pointer: coarse)` touch-target rules apply as they do on a phone:
 *  - #2508 Nodes filter row: the status buttons stay on one line and the
 *    selects stay inside the viewport.
 *  - #2509 Nodes count pills: the 44px touch pill keeps its text centred.
 *  - #2510 Home health card: each stacked stat box is as tall as its
 *    content, not the 140px flex-basis.
 * A tablet pass (768px, touch) checks the filters stay inside the narrow
 * list pane, and a desktop pass (1280px, mouse) checks the wide layout is
 * unchanged: filters on one row, short pills, stats side by side.
 *
 * Run: BASE_URL=http://localhost:13581 node tests/e2e/test-phone-layout-e2e.js
 */
'use strict';
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';
const TOL = 2; // subpixel rounding

let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }

const PHONES = [
  { name: 'iPhone 390', width: 390, height: 844 },
  { name: 'phone 430', width: 430, height: 932 },
];

async function newPage(browser, opts) {
  const ctx = await browser.newContext(opts);
  // Skip the first-visit chooser on Home.
  await ctx.addInitScript(() => {
    try { localStorage.setItem('meshcore-user-level', 'experienced'); } catch (_) {}
  });
  return { ctx, page: await ctx.newPage() };
}

async function loadNodes(page) {
  await page.goto(BASE + '/#/nodes');
  await page.waitForSelector('#nodeStatusFilter .btn', { timeout: 20000 });
  await page.waitForSelector('#nodeCounts .node-count-pill', { timeout: 20000 });
}

function measureNodes(page) {
  return page.evaluate(() => {
    const r = el => el.getBoundingClientRect();
    const btns = [...document.querySelectorAll('#nodeStatusFilter .btn')].map(b => r(b));
    const selects = [...document.querySelectorAll('.nodes-filters select')]
      .filter(s => !s.hidden)
      .map(s => ({ id: s.id, left: r(s).left, right: r(s).right, top: r(s).top }));
    const bar = document.querySelector('.nodes-tabs-bar');
    const pills = [...document.querySelectorAll('#nodeCounts .node-count-pill')].map(p => {
      const range = document.createRange();
      range.selectNodeContents(p);
      const t = range.getBoundingClientRect();
      const b = r(p);
      return {
        text: p.textContent, height: b.height,
        offset: (t.top + t.height / 2) - (b.top + b.height / 2),
      };
    });
    return {
      coarse: matchMedia('(pointer: coarse)').matches,
      vw: document.documentElement.clientWidth,
      sw: document.documentElement.scrollWidth,
      btnTops: btns.map(b => b.top),
      btnWidths: btns.map(b => b.width),
      barRight: r(bar).right,
      selects, pills,
    };
  });
}

async function loadHealthCard(page) {
  const list = await page.request.get(BASE + '/api/nodes?limit=1');
  assert(list.ok(), 'GET /api/nodes failed: ' + list.status());
  const node = ((await list.json()).nodes || [])[0];
  assert(node && node.name, 'fixture has no named node');
  await page.goto(BASE + '/#/home');
  await page.waitForSelector('#homeSearch', { timeout: 20000 });
  const input = page.locator('#homeSearch'); // Home may re-render the input
  // home.js binds the input listener after its first fetches settle, so
  // retype until the suggestions open.
  for (let i = 0; i < 10; i++) {
    await input.fill('');
    await input.fill(node.name);
    try { await page.waitForSelector('.suggest-item', { timeout: 1500 }); break; } catch (_) {}
  }
  await page.click('.suggest-item .suggest-name');
  await page.waitForSelector('#homeHealth .health-metric', { timeout: 15000 });
}

function measureHealth(page) {
  return page.evaluate(() => [...document.querySelectorAll('#homeHealth .health-metric')].map(m => {
    const cs = getComputedStyle(m);
    const content = [...m.children].reduce((sum, c) => {
      const s = getComputedStyle(c);
      return sum + c.getBoundingClientRect().height + parseFloat(s.marginTop) + parseFloat(s.marginBottom);
    }, 0) + parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom);
    const b = m.getBoundingClientRect();
    return { height: b.height, width: b.width, top: b.top, content };
  }));
}

(async () => {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu'],
  });

  for (const ph of PHONES) {
    console.log(`\n${ph.name} (touch):`);
    const { ctx, page } = await newPage(browser, {
      viewport: { width: ph.width, height: ph.height },
      isMobile: true, hasTouch: true, deviceScaleFactor: 3,
    });
    await loadNodes(page);
    const m = await measureNodes(page);

    await step('touch emulation matches (pointer: coarse)', async () => {
      assert(m.coarse, 'pointer: coarse did not match');
    });

    await step('#2508 status buttons sit on one line', async () => {
      const spread = Math.max(...m.btnTops) - Math.min(...m.btnTops);
      assert(spread <= TOL, `button tops differ by ${spread.toFixed(1)}px: ${m.btnTops.map(t => t.toFixed(0)).join(',')}`);
    });

    await step('#2508 filter selects stay inside the viewport', async () => {
      assert(m.selects.length >= 2, 'expected the Last Heard and Silent for selects');
      for (const s of m.selects) {
        assert(s.left >= -TOL && s.right <= m.vw + TOL,
          `#${s.id} spans ${s.left.toFixed(0)}..${s.right.toFixed(0)} in a ${m.vw}px viewport`);
      }
    });

    await step('#2508 Nodes page has no horizontal scroll', async () => {
      assert(m.sw <= m.vw, `scrollWidth ${m.sw} > ${m.vw}`);
    });

    await step('#2508 selects share the line below the buttons', async () => {
      const tops = m.selects.map(s => s.top);
      assert(Math.max(...tops) - Math.min(...tops) <= TOL, 'selects are on different lines: ' + tops.join(','));
      assert(tops[0] > Math.max(...m.btnTops), 'selects are not below the status buttons');
    });

    await step('#2509 count pills keep the 44px target with centred text', async () => {
      assert(m.pills.length === 4, 'expected 4 count pills, got ' + m.pills.length);
      for (const p of m.pills) {
        assert(p.height >= 44 - TOL, `"${p.text}" is ${p.height}px tall`);
        assert(Math.abs(p.offset) <= TOL, `"${p.text}" text is ${p.offset.toFixed(1)}px off centre`);
      }
    });

    await loadHealthCard(page);
    const hm = await measureHealth(page);

    await step('#2510 health stats are as tall as their content', async () => {
      assert(hm.length === 5, 'expected 5 health metrics, got ' + hm.length);
      for (const h of hm) {
        assert(h.height <= h.content + TOL,
          `box is ${h.height.toFixed(0)}px for ${h.content.toFixed(0)}px of content`);
      }
    });

    await step('#2510 Home page has no horizontal scroll', async () => {
      const sw = await page.evaluate(() => document.documentElement.scrollWidth);
      assert(sw <= ph.width, `scrollWidth ${sw} > ${ph.width}`);
    });
    await ctx.close();
  }

  console.log('\ntablet 768 (touch):');
  {
    const { ctx, page } = await newPage(browser, {
      viewport: { width: 768, height: 1024 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2,
    });
    await loadNodes(page);
    const m = await measureNodes(page);
    // The list pane is about 420px wide here, beside the detail pane.
    await step('#2508 filter selects stay inside the list pane', async () => {
      for (const s of m.selects) {
        assert(s.right <= m.barRight + TOL,
          `#${s.id} ends at ${s.right.toFixed(0)}, past the pane edge at ${m.barRight.toFixed(0)}`);
      }
    });
    await step('#2508 status buttons sit on one line', async () => {
      const spread = Math.max(...m.btnTops) - Math.min(...m.btnTops);
      assert(spread <= TOL, `button tops differ by ${spread.toFixed(1)}px`);
    });
    await ctx.close();
  }

  console.log('\ndesktop 1280 (mouse):');
  {
    const { ctx, page } = await newPage(browser, { viewport: { width: 1280, height: 900 } });
    await loadNodes(page);
    const m = await measureNodes(page);

    await step('pointer is fine', async () => { assert(!m.coarse, 'pointer: coarse matched on desktop'); });

    await step('status buttons and selects share one row', async () => {
      const centreRow = await page.evaluate(() => [...document.querySelectorAll('.nodes-filters > *')]
        .filter(e => !e.hidden).map(e => { const b = e.getBoundingClientRect(); return b.top + b.height / 2; }));
      const spread = Math.max(...centreRow) - Math.min(...centreRow);
      assert(spread <= TOL, `filter children are not on one row (centres differ by ${spread.toFixed(1)}px)`);
    });

    await step('count pills stay compact with centred text', async () => {
      for (const p of m.pills) {
        assert(p.height < 30, `"${p.text}" is ${p.height}px tall on desktop`);
        assert(Math.abs(p.offset) <= TOL, `"${p.text}" text is ${p.offset.toFixed(1)}px off centre`);
      }
    });

    await loadHealthCard(page);
    const hm = await measureHealth(page);
    await step('health stats sit side by side', async () => {
      assert(hm.length === 5, 'expected 5 health metrics, got ' + hm.length);
      const rows = new Set(hm.map(h => Math.round(h.top)));
      assert(rows.size < hm.length, 'every stat is on its own row on desktop');
      for (const h of hm) assert(h.width >= 120, `stat is ${h.width.toFixed(0)}px wide`);
    });
    await ctx.close();
  }

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
