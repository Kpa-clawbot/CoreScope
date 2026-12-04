/**
 * MCOimg chat images (public/mco-image.js) in the Channels view.
 *
 * Needs the fixture server with test-fixtures/mcoimg/e2e-seed.sql applied:
 * #mcoimg-e2e holds a plain message, a 48x22 im3 image, a 16x12 legacy im:
 * image and a damaged im3 that must stay text.
 *
 * Usage: BASE_URL=http://localhost:13581 node tests/e2e/test-mco-image-e2e.js
 */
'use strict';
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';
const CHANNEL_URL = BASE + '/#/channels/' + encodeURIComponent('#mcoimg-e2e');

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
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  page.setDefaultTimeout(10000);
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(e.message));

  console.log('\n=== MCOimg chat images E2E against ' + BASE + ' ===');

  await step('a channel without images never loads the codecs', async () => {
    await page.goto(BASE + '/#/channels/' + encodeURIComponent('#wardriving'), { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.ch-msg', { timeout: 10000 });
    const state = await page.evaluate(() => ({
      helper: typeof window.CSMcoImage,
      codec: typeof window.MCOImgV3,
      scripts: document.querySelectorAll('script[src*="mcoimg"]').length,
    }));
    assert(state.helper === 'object', 'mco-image.js not loaded');
    assert(state.codec === 'undefined' && state.scripts === 0, 'codec loaded without images: ' + JSON.stringify(state));
  });

  await page.goto(CHANNEL_URL, { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(
    () => document.querySelectorAll('.mco-image[data-mco-state="drawn"]').length === 2 &&
      document.querySelectorAll('.mco-image[data-mco-state="failed"]').length === 1,
    null, { timeout: 15000 });

  const images = await page.evaluate(() => Array.from(document.querySelectorAll('.ch-msg')).map((m) => {
    const holder = m.querySelector('.mco-image');
    const canvas = m.querySelector('canvas.mco-image-canvas');
    let opaque = 0;
    if (canvas) {
      const d = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height).data;
      for (let i = 3; i < d.length; i += 4) if (d[i] > 0) opaque++;
    }
    const box = canvas ? canvas.getBoundingClientRect() : null;
    return {
      sender: (m.querySelector('.ch-msg-sender') || {}).textContent,
      state: holder ? holder.getAttribute('data-mco-state') : null,
      text: (m.querySelector('.ch-msg-bubble') || {}).textContent,
      w: canvas && canvas.width, h: canvas && canvas.height,
      cssW: box && Math.round(box.width), cssH: box && Math.round(box.height),
      opaque, role: canvas && canvas.getAttribute('role'), label: canvas && canvas.getAttribute('aria-label'),
    };
  }));
  const by = (s) => images.find((i) => i.sender === s) || {};

  await step('im3 message is drawn at its decoded size (48x22), scaled to 192 px wide', async () => {
    const a = by('Alice');
    assert(a.state === 'drawn', 'state ' + a.state);
    assert(a.w === 48 && a.h === 22, 'canvas ' + a.w + 'x' + a.h);
    assert(a.cssW === 192 && a.cssH === 88, 'shown at ' + a.cssW + 'x' + a.cssH);
    assert(a.opaque === 48 * 22, 'opaque pixels ' + a.opaque);
  });

  await step('legacy im: message is drawn (16x12)', async () => {
    const b = by('Bob');
    assert(b.state === 'drawn' && b.w === 16 && b.h === 12, JSON.stringify(b));
    assert(b.cssW === 192 && b.cssH === 144, 'shown at ' + b.cssW + 'x' + b.cssH);
  });

  await step('drawn images are labelled for screen readers', async () => {
    const a = by('Alice');
    assert(a.role === 'img' && /48 by 22/.test(a.label || ''), a.role + ' / ' + a.label);
  });

  await step('a damaged image stays as its original text', async () => {
    const c = by('Carol');
    assert(c.state === 'failed' && c.w == null, JSON.stringify(c));
    assert(c.text.trim() === 'im3:g/5Wzzzzzzzz', 'text ' + JSON.stringify(c.text));
  });

  await step('plain messages are untouched', async () => {
    const d = by('Dave');
    assert(d.state === null && d.text.trim() === 'plain text next to the images', JSON.stringify(d));
  });

  await step('channel list preview shows [Image] instead of Base91', async () => {
    const preview = await page.evaluate(() => {
      const row = document.querySelector('[data-hash="#mcoimg-e2e"]');
      const p = row && row.querySelector('.ch-item-preview, .ch-row-preview');
      return p ? p.textContent : null;
    });
    assert(preview && preview.includes('[Image]') && !preview.includes('im3:'), 'preview ' + JSON.stringify(preview));
  });

  await step('codecs were loaded once each, from the vendor folder', async () => {
    const srcs = await page.evaluate(() =>
      Array.from(document.querySelectorAll('script[src*="mcoimg"]')).map((s) => s.getAttribute('src')));
    assert(srcs.length === 2 && srcs.every((s) => /^vendor\/mcoimg-[0-9a-f]+\//.test(s)), srcs.join(', '));
  });

  await step('re-rendering keeps images drawn (cache hit, no extra loads)', async () => {
    await page.evaluate(() => window._channelsRefreshMessagesForTest && window._channelsRefreshMessagesForTest());
    await page.waitForFunction(() => document.querySelectorAll('.mco-image[data-mco-state="drawn"]').length === 2);
    const n = await page.evaluate(() => document.querySelectorAll('script[src*="mcoimg"]').length);
    assert(n === 2, 'scripts after re-render: ' + n);
  });

  await step('no page errors', async () => {
    assert(pageErrors.length === 0, pageErrors.join(' | '));
  });

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
