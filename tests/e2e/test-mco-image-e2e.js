/**
 * MCOimg chat images (public/mco-image.js) in the Channels view.
 *
 * Needs the fixture server with test-fixtures/mcoimg/e2e-seed.sql applied:
 * #mcoimg-e2e holds a plain message, a 48x22 im3 image, a 16x12 legacy im:
 * image, a damaged im3 that reads "Damaged image", a 128x128 im4 drawing
 * with the text "Привет, mesh", and a 4x4 im3 picture sent as channel data
 * (a GRP_DATA row, as cmd/ingestor/mcoimg.go stores it). Live packets add an
 * unsupported revision (im7:) and an im4 reply drawing. Also checks the
 * Packets detail pane, which draws pictures and summarises them as
 * "Sender: [Image]".
 *
 * Usage: BASE_URL=http://localhost:13581 node tests/e2e/test-mco-image-e2e.js
 */
'use strict';
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

// An im4 drawing that replies to "Bob" (MeshMonitor's v4 reference fixtures).
const V4_REPLY = JSON.parse(fs.readFileSync(path.join(__dirname, '..', '..', 'test-fixtures', 'mcoimg', 'v4-reference-fixtures.json'), 'utf8'))
  .entries.find((e) => (e.result || 'ok') === 'ok' && e.dump && e.dump.targetName === 'Bob');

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
  page.on('pageerror', (e) => pageErrors.push(e.stack || e.message));

  console.log('\n=== MCOimg chat images E2E against ' + BASE + ' ===');

  await step('a channel without images never loads the codecs', async () => {
    await page.goto(BASE + '/#/channels/' + encodeURIComponent('#wardriving'), { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.ch-msg', { timeout: 10000 });
    const state = await page.evaluate(() => ({
      helper: typeof window.CSMcoImage,
      codec: typeof window.MCOImg,
      v4: typeof window.MCOImgMeshMonitor,
      scripts: document.querySelectorAll('script[src*="mcoimg"]').length,
    }));
    assert(state.helper === 'object', 'mco-image.js not loaded');
    assert(state.codec === 'undefined' && state.v4 === 'undefined' && state.scripts === 0, 'codec loaded without images: ' + JSON.stringify(state));
  });

  await page.goto(CHANNEL_URL, { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(
    () => document.querySelectorAll('.mco-image[data-mco-state="drawn"]').length === 4 &&
      document.querySelectorAll('.mco-image[data-mco-state="damaged"]').length === 1,
    null, { timeout: 15000 });

  const images = await page.evaluate(() => Array.from(document.querySelectorAll('.ch-msg')).map((m) => {
    const holder = m.querySelector('.mco-image');
    const canvas = m.querySelector('canvas.mco-image-canvas');
    let opaque = 0;
    const colors = new Set();
    if (canvas) {
      const d = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height).data;
      for (let i = 3; i < d.length; i += 4) {
        if (d[i] > 0) { opaque++; colors.add((d[i - 3] << 16) | (d[i - 2] << 8) | d[i - 1]); }
      }
    }
    const box = canvas ? canvas.getBoundingClientRect() : null;
    return {
      sender: (m.querySelector('.ch-msg-sender') || {}).textContent,
      state: holder ? holder.getAttribute('data-mco-state') : null,
      text: (m.querySelector('.ch-msg-bubble') || {}).textContent,
      note: (m.querySelector('.mco-image-note') || {}).textContent,
      raw: (m.querySelector('.mco-image-raw') || {}).textContent,
      w: canvas && canvas.width, h: canvas && canvas.height,
      cssW: box && Math.round(box.width), cssH: box && Math.round(box.height),
      opaque, colors: colors.size, vector: !!canvas && canvas.classList.contains('mco-image-vector'),
      role: canvas && canvas.getAttribute('role'), label: canvas && canvas.getAttribute('aria-label'),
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

  await step('picture sent as channel data (GRP_DATA) is drawn (4x4)', async () => {
    const f = by('Frank');
    assert(f.state === 'drawn' && f.w === 4 && f.h === 4, JSON.stringify(f));
    assert(f.opaque === 16, 'opaque pixels ' + f.opaque);
  });

  await step('im4 drawing is painted as vectors at 256 px (it has text), with its text as label', async () => {
    const h = by('Heidi');
    assert(h.state === 'drawn' && h.vector, JSON.stringify(h));
    const dpr = await page.evaluate(() => Math.min(Math.max(window.devicePixelRatio || 1, 1), 3));
    assert(h.cssW === 256 && h.cssH === 256 && h.w === Math.round(256 * dpr), 'size ' + h.cssW + 'x' + h.cssH + ' backing ' + h.w);
    assert(h.opaque > 0 && h.colors >= 3, 'painted pixels ' + h.opaque + ', colours ' + h.colors);
    assert(h.label === 'Drawing, 128 by 128, text: Привет, mesh', 'label ' + h.label);
  });

  await step('drawn images are labelled for screen readers', async () => {
    const a = by('Alice');
    assert(a.role === 'img' && /48 by 22/.test(a.label || ''), a.role + ' / ' + a.label);
  });

  await step('a damaged image reads "Damaged image", its original text kept', async () => {
    const c = by('Carol');
    assert(c.state === 'damaged' && c.w == null && c.note === 'Damaged image', JSON.stringify(c));
    assert(c.raw === 'im3:g/5Wzzzzzzzz', 'raw ' + JSON.stringify(c.raw));
  });

  await step('the Text button shows and hides a drawn image\'s original text', async () => {
    const msg = page.locator('.ch-msg', { has: page.locator('.ch-msg-sender', { hasText: 'Alice' }) });
    const button = msg.locator('.mco-image-text-toggle');
    const raw = msg.locator('.mco-image-raw');
    assert(await raw.isHidden(), 'raw text visible before the click');
    await button.click();
    assert(await raw.isVisible() && (await button.getAttribute('aria-expanded')) === 'true', 'not shown after click');
    assert(/^im3:/.test(await raw.textContent()), 'raw text ' + await raw.textContent());
    await button.click();
    assert(await raw.isHidden(), 'not hidden after second click');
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
    assert(preview && preview.includes('[Image]') && !/im[34]?:/.test(preview), 'preview ' + JSON.stringify(preview));
  });

  await step('codecs were loaded once each, from the vendor folder', async () => {
    const srcs = await page.evaluate(() =>
      Array.from(document.querySelectorAll('script[src*="mcoimg"]')).map((s) => s.getAttribute('src')));
    assert(srcs.length === 2 && srcs.every((s) => /^vendor\/mcoimg-(meshmonitor-)?[0-9a-f]+\//.test(s)), srcs.join(', '));
  });

  await step('re-rendering keeps images drawn (cache hit, no extra loads)', async () => {
    await page.evaluate(() => window._channelsRefreshMessagesForTest && window._channelsRefreshMessagesForTest());
    await page.waitForFunction(() => document.querySelectorAll('.mco-image[data-mco-state="drawn"]').length === 4);
    const n = await page.evaluate(() => document.querySelectorAll('script[src*="mcoimg"]').length);
    assert(n === 2, 'scripts after re-render: ' + n);
  });

  // The live feed sends every packet as a 'packet' frame; a GRP_DATA picture
  // carries the same payload.text a GRP_TXT image does.
  const livePacket = (hash, payload) => ({
    type: 'packet',
    data: { hash, id: 'pkt-' + hash, decoded: { header: { payloadTypeName: 'GRP_DATA' }, payload } },
  });

  let picText = null;
  await step('the channel messages API lists the GRP_DATA picture as sender + im3 text', async () => {
    const res = await page.request.get(BASE + '/api/channels/' + encodeURIComponent('#mcoimg-e2e') + '/messages');
    assert(res.ok(), 'HTTP ' + res.status());
    const frank = ((await res.json()).messages || []).find((m) => m.sender === 'Frank');
    assert(frank && /^im3:/.test(frank.text), JSON.stringify(frank));
    picText = frank.text;
  });

  await step('a live GRP_DATA picture joins the open conversation and is drawn', async () => {
    assert(picText, 'no picture text from the API');
    await page.evaluate(([pkt]) => window._channelsProcessWSBatchForTest([pkt], []),
      [livePacket('mcoimg-live-1', {
        type: 'GRP_DATA', channel: '#mcoimg-e2e', decryptionStatus: 'decrypted',
        dataType: 288, sender: 'Grace', text: 'Grace: ' + picText,
      })]);
    await page.waitForFunction(() => {
      const el = Array.from(document.querySelectorAll('.ch-msg')).find((m) =>
        (m.querySelector('.ch-msg-sender') || {}).textContent === 'Grace');
      return el && el.querySelector('.mco-image[data-mco-state="drawn"] canvas');
    });
  });

  const liveMessage = async (hash, sender, text) => {
    await page.evaluate(([pkt]) => window._channelsProcessWSBatchForTest([pkt], []),
      [livePacket(hash, {
        type: 'GRP_DATA', channel: '#mcoimg-e2e', decryptionStatus: 'decrypted',
        dataType: 288, sender, text: sender + ': ' + text,
      })]);
    await page.waitForFunction((s) => {
      const el = Array.from(document.querySelectorAll('.ch-msg')).find((m) =>
        (m.querySelector('.ch-msg-sender') || {}).textContent === s);
      const holder = el && el.querySelector('.mco-image');
      return holder && holder.getAttribute('data-mco-state') !== 'pending';
    }, sender);
    return page.evaluate((s) => {
      const el = Array.from(document.querySelectorAll('.ch-msg')).find((m) =>
        (m.querySelector('.ch-msg-sender') || {}).textContent === s);
      const holder = el.querySelector('.mco-image');
      const reply = holder.querySelector('.mco-image-reply');
      const canvas = holder.querySelector('canvas');
      return {
        state: holder.getAttribute('data-mco-state'),
        note: (holder.querySelector('.mco-image-note') || {}).textContent,
        raw: (holder.querySelector('.mco-image-raw') || {}).textContent,
        reply: reply ? reply.textContent : null,
        replyColor: reply ? reply.style.color : null,
        label: canvas && canvas.getAttribute('aria-label'),
      };
    }, sender);
  };

  await step('a picture of an MCOimg revision without a decoder reads "Unsupported image format (im7)"', async () => {
    const r = await liveMessage('mcoimg-live-4', 'Ivan', 'im7:F/ABCDEFGH');
    assert(r.state === 'unsupported' && r.note === 'Unsupported image format (im7)' && r.raw === 'im7:F/ABCDEFGH', JSON.stringify(r));
  });

  await step('an im4 reply drawing shows "@name" before it', async () => {
    const r = await liveMessage('mcoimg-live-5', 'Judy', V4_REPLY.text);
    assert(r.state === 'drawn' && r.reply === '@Bob' && r.replyColor && /reply to Bob/.test(r.label || ''), JSON.stringify(r));
  });

  await step('live channel data that is not a picture stays out of the conversation', async () => {
    const before = await page.evaluate(() => document.querySelectorAll('.ch-msg').length);
    await page.evaluate(([a, b]) => window._channelsProcessWSBatchForTest([a, b], []), [
      livePacket('mcoimg-live-2', { type: 'GRP_DATA', channel: '#mcoimg-e2e', decryptionStatus: 'decrypted', dataType: 4660, decryptedBlob: '0102' }),
      livePacket('mcoimg-live-3', { type: 'GRP_DATA', channelHashHex: 'AB', decryptionStatus: 'no_key', text: 'Mallory: im3:g/5WjAL`NA' }),
    ]);
    const after = await page.evaluate(() => document.querySelectorAll('.ch-msg').length);
    assert(after === before, 'messages ' + before + ' -> ' + after);
  });

  // Packets view: the detail pane draws the picture; its one-line summary
  // reads "Sender: [Image]" (seed hashes from test-fixtures/mcoimg/e2e-seed.sql).
  async function packetDetail(hash) {
    await page.goto(BASE + '/#/packets/' + hash, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.detail-message .mco-image:not([data-mco-state="pending"])', { timeout: 15000 });
    return page.evaluate(() => {
      const holder = document.querySelector('.detail-message .mco-image');
      const canvas = holder && holder.querySelector('canvas');
      const summary = document.querySelector('.detail-summary');
      return {
        state: holder && holder.getAttribute('data-mco-state'),
        w: canvas && canvas.width, h: canvas && canvas.height,
        // innerText: what is shown (the original text stays hidden behind "Text").
        message: (document.querySelector('.detail-message') || {}).innerText || '',
        raw: (document.querySelector('.detail-message .mco-image-raw') || {}).textContent || null,
        summary: summary ? summary.textContent : null,
      };
    });
  }

  await step('packet detail draws a GRP_TXT picture and summarises it as [Image]', async () => {
    const d = await packetDetail('177931f8e8a9d2f1'); // Alice, im3 48x22
    assert(d.state === 'drawn' && d.w === 48 && d.h === 22, JSON.stringify(d));
    assert(/Alice:/.test(d.message) && !/im3:/.test(d.message), 'message ' + d.message);
    assert(d.summary && d.summary.includes('Alice: [Image]') && !d.summary.includes('im3:'), 'summary ' + d.summary);
  });

  await step('packet detail draws a GRP_DATA picture, summary shows its label not hex', async () => {
    const d = await packetDetail('dae53f4b69aab527'); // Frank, GRP_DATA im3 4x4
    assert(d.state === 'drawn' && d.w === 4 && d.h === 4, JSON.stringify(d));
    assert(d.summary && d.summary.includes('Frank: [Image]') && d.summary.includes('type=0x0120'), 'summary ' + d.summary);
  });

  await step('packet detail draws an im4 drawing', async () => {
    const d = await packetDetail('4ce1bccfc88bf7f3'); // Heidi, im4 128x128
    assert(d.state === 'drawn' && d.w >= 256, JSON.stringify(d));
    assert(d.summary && d.summary.includes('Heidi: [Image]'), 'summary ' + d.summary);
  });

  await step('packet detail shows a damaged picture as "Damaged image", its text kept', async () => {
    const d = await packetDetail('09a93fdeede3be70'); // Carol, damaged im3
    assert(d.state === 'damaged' && d.w == null, JSON.stringify(d));
    assert(d.message.includes('Damaged image') && !d.message.includes('im3:'), 'message ' + d.message);
    assert(d.raw === 'im3:g/5Wzzzzzzzz', 'raw ' + d.raw);
  });

  await step('no page errors', async () => {
    assert(pageErrors.length === 0, pageErrors.join(' | '));
  });

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
