#!/usr/bin/env node
/* #2582 — Live legend must stay between the chrome above it and the VCR bar.
 *
 * The legend had no height cap and grew upward to fit its content. On a
 * short window (about 700px tall or less) that put its header — the move
 * button and the drag handle — under the top nav, and its body over the
 * Leaflet top-right controls, so neither the controls nor the legend could
 * be reached. The palette button that hides it sat under the legend at
 * every size. In the top-left corner it covered the MESH LIVE header.
 *
 * Asserts, per viewport (1400x600, 1900x732, 1920x1080):
 *   (a) the legend's header is wholly below the top nav, and a real click
 *       on its ✕ lands (and the palette button then reopens it);
 *   (b) a bottom-right legend starts below the Leaflet top-right controls,
 *       and the zoom-in button hit-tests to itself;
 *   (c) the legend ends at or above the VCR bar;
 *   (d) when the list is cut off, the wheel scrolls it.
 * At 1400x600 also:
 *   (e) moved to the top-left with its corner button (a real click), the
 *       legend starts below the MESH LIVE header and fits above the bar;
 *   (f) in the top-right it starts below the map controls.
 *
 * CI gating: when CHROMIUM_REQUIRE=1 a missing/broken Chromium is a HARD FAIL.
 */
'use strict';

const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';
const NAME = 'test-live-legend-viewport-fit-e2e.js';
const TOL = 1; // sub-pixel rounding

async function gotoLive(page, storage) {
  // Start from defaults (bottom-right corner, shown, never dragged), plus
  // whatever this step needs.
  await page.goto(`${BASE}/#/home`, { waitUntil: 'domcontentloaded' });
  await page.evaluate((extra) => {
    for (const k of Object.keys(localStorage)) {
      if (k.startsWith('panel-corner-') || k.startsWith('panel-drag-') || k === 'live-legend-hidden') {
        localStorage.removeItem(k);
      }
    }
    for (const [k, v] of Object.entries(extra || {})) localStorage.setItem(k, v);
  }, storage);
  await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#liveLegend');
  await page.waitForSelector('.leaflet-top.leaflet-right .leaflet-control-zoom');
  // Both offsets are published by observers; wait for their first pass. The
  // clearance wait is soft so a build without it fails on the geometry
  // below, which says what is wrong, rather than on a timeout.
  const published = (name) =>
    parseFloat(getComputedStyle(document.querySelector('.live-page')).getPropertyValue(name)) > 0;
  await page.waitForFunction(published, '--vcr-bar-height', { timeout: 8000 });
  await page.waitForFunction(published, '--live-clear-right', { timeout: 3000 }).catch(() => {});
  await page.waitForTimeout(400); // legend slide transition
}

// All geometry in one evaluate so nothing reflows between measurements.
function measure(page) {
  return page.evaluate(() => {
    const box = (el) => { if (!el) return null; const r = el.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, height: r.height }; };
    const hits = (el) => {
      if (!el) return null;
      const r = el.getBoundingClientRect();
      const h = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return h ? (h === el || el.contains(h) ? 'self' : (h.id ? '#' + h.id : h.className || h.tagName)) : null;
    };
    const nav = document.querySelector('.top-nav');
    const navBox = box(nav);
    const legend = document.getElementById('liveLegend');
    const list = legend.querySelector('.panel-content');
    const zoomIn = document.querySelector('.leaflet-control-zoom-in');
    return {
      position: legend.getAttribute('data-position'),
      legend: box(legend),
      legendHeader: box(legend.querySelector('.panel-header')),
      navBottom: navBox && navBox.height > 0 ? navBox.bottom : 0,
      controls: box(document.querySelector('.leaflet-top.leaflet-right')),
      header: box(document.getElementById('liveHeader')),
      bar: box(document.getElementById('vcrBar')),
      closeHit: hits(document.getElementById('legendCloseBtn')),
      zoomHit: hits(zoomIn),
      headerHit: hits(document.querySelector('#liveHeader .live-header-critical') || document.getElementById('liveHeader')),
      listOverflows: list.scrollHeight > list.clientHeight + 1,
    };
  });
}

const overlapsX = (a, b) => a.left < b.right && b.left < a.right;

async function main() {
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
      console.error(`${NAME}: FAIL — Chromium required (CHROMIUM_REQUIRE=1) but unavailable: ${err.message}`);
      process.exit(1);
    }
    console.log(`${NAME}: SKIP (Chromium unavailable: ${err.message.split('\n')[0]})`);
    process.exit(0);
  }

  let failures = 0, passes = 0;
  const fail = (msg) => { failures += 1; console.error(`  FAIL: ${msg}`); };
  const pass = (msg) => { passes += 1; console.log(`  PASS: ${msg}`); };
  const check = (ok, msg, why) => (ok ? pass(msg) : fail(`${msg} — ${why}`));

  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  page.setDefaultTimeout(15000);

  for (const [w, h] of [[1400, 600], [1900, 732], [1920, 1080]]) {
    const tag = `${w}x${h}`;
    await page.setViewportSize({ width: w, height: h });
    await gotoLive(page);
    const m = await measure(page);

    check(m.position === 'br', `${tag} (setup) legend starts bottom-right`, `data-position=${m.position}`);

    // (a)
    check(m.legendHeader.top >= m.navBottom - TOL,
      `${tag} (a) legend header is below the top nav`,
      `header.top=${m.legendHeader.top} < nav.bottom=${m.navBottom}`);
    check(m.closeHit === 'self', `${tag} (a) legend ✕ is not covered`, `elementFromPoint hit ${m.closeHit}`);

    // (b)
    if (overlapsX(m.legend, m.controls)) {
      check(m.legend.top >= m.controls.bottom - TOL,
        `${tag} (b) legend starts below the map controls`,
        `legend.top=${m.legend.top} < controls.bottom=${m.controls.bottom}`);
    } else {
      pass(`${tag} (b) legend is clear of the map controls horizontally`);
    }
    check(m.zoomHit === 'self', `${tag} (b) zoom-in control is not covered`, `elementFromPoint hit ${m.zoomHit}`);

    // (c)
    check(m.legend.bottom <= m.bar.top + TOL,
      `${tag} (c) legend ends above the VCR bar`,
      `legend.bottom=${m.legend.bottom} > bar.top=${m.bar.top}`);

    // (d)
    if (m.listOverflows) {
      const listBox = await page.$eval('#liveLegend .panel-content', (el) => { const r = el.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; });
      await page.mouse.move(listBox.x, listBox.y);
      await page.mouse.wheel(0, 200);
      await page.waitForTimeout(250);
      const scrolled = await page.$eval('#liveLegend .panel-content', (el) => el.scrollTop);
      check(scrolled > 0, `${tag} (d) the cut-off legend list scrolls with the wheel`, `scrollTop=${scrolled}`);
    } else {
      pass(`${tag} (d) legend list fits without scrolling`);
    }

    // (a) real clicks: ✕ hides it, palette button brings it back.
    await page.click('#legendCloseBtn', { timeout: 4000 });
    const closed = await page.evaluate(() => ({
      hidden: document.getElementById('liveLegend').classList.contains('hidden'),
      toggle: !document.getElementById('legendToggleBtn').hidden,
    }));
    check(closed.hidden && closed.toggle, `${tag} (a) ✕ hides the legend and shows the palette button`, JSON.stringify(closed));
    await page.click('#legendToggleBtn', { timeout: 4000 });
    const reopened = await page.evaluate(() => ({
      hidden: document.getElementById('liveLegend').classList.contains('hidden'),
      toggle: !document.getElementById('legendToggleBtn').hidden,
    }));
    check(!reopened.hidden && !reopened.toggle, `${tag} (a) palette button reopens the legend and hides itself`, JSON.stringify(reopened));
  }

  // (e) top-left, reached with a real click on the corner button.
  await page.setViewportSize({ width: 1400, height: 600 });
  await gotoLive(page);
  await page.click('#liveLegend .panel-corner-btn', { timeout: 4000 });
  await page.waitForTimeout(400);
  let m = await measure(page);
  if (m.position !== 'tl') {
    fail(`(e) corner button moved the legend to ${m.position}, expected tl (bl is the feed's)`);
  } else {
    check(m.legend.top >= m.header.bottom - TOL,
      '(e) top-left legend starts below the MESH LIVE header',
      `legend.top=${m.legend.top} < header.bottom=${m.header.bottom}`);
    check(m.headerHit === 'self', '(e) MESH LIVE header is not covered', `elementFromPoint hit ${m.headerHit}`);
    check(m.legend.bottom <= m.bar.top + TOL,
      '(e) top-left legend ends above the VCR bar',
      `legend.bottom=${m.legend.bottom} > bar.top=${m.bar.top}`);
    check(m.closeHit === 'self', '(e) legend ✕ is reachable in the top-left', `elementFromPoint hit ${m.closeHit}`);
  }

  // (f) top-right (stored corner; the cycle skips it while node detail owns it).
  await gotoLive(page, { 'panel-corner-liveLegend': 'tr', 'panel-corner-liveNodeDetail': 'tl' });
  m = await measure(page);
  if (m.position !== 'tr') {
    fail(`(f) setup: legend at ${m.position}, expected tr`);
  } else {
    check(m.legend.top >= m.controls.bottom - TOL,
      '(f) top-right legend starts below the map controls',
      `legend.top=${m.legend.top} < controls.bottom=${m.controls.bottom}`);
    check(m.zoomHit === 'self', '(f) zoom-in control is not covered', `elementFromPoint hit ${m.zoomHit}`);
    check(m.legend.bottom <= m.bar.top + TOL,
      '(f) top-right legend ends above the VCR bar',
      `legend.bottom=${m.legend.bottom} > bar.top=${m.bar.top}`);
  }

  await browser.close();
  console.log(`\n${NAME}: ${passes} passed, ${failures} failed`);
  process.exit(failures > 0 ? 1 : 0);
}

main().catch((err) => {
  console.error(`${NAME}: FAIL —`, err);
  process.exit(1);
});
