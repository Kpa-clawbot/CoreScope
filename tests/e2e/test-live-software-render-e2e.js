/**
 * Live panels drop their backdrop blur on software-rendered browsers.
 *
 * Without a GPU, every backdrop blur over the animated map is recomputed on
 * every frame. app.js probes WebGL once and sets html.cs-software-render for
 * SwiftShader, llvmpipe and friends (or no WebGL at all); live.css then turns
 * the panels' blur off and makes them opaque. A browser with a GPU keeps the
 * blur. WebGL is stubbed per context so the test does not depend on the
 * machine running it.
 *
 * Usage:
 *   BASE_URL=http://localhost:13581 node tests/e2e/test-live-software-render-e2e.js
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

// Every Live panel that blurs the map behind it.
const PANELS = ['.live-header', '.live-feed', '.live-legend', '.vcr-bar'];

async function openLive(browser, renderer, storage) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  if (storage) {
    await context.addInitScript((storage) => {
      for (const [k, v] of Object.entries(storage)) localStorage.setItem(k, v);
    }, storage);
  }
  await context.addInitScript((renderer) => {
    const real = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (type, ...rest) {
      if (type !== 'webgl') return real.call(this, type, ...rest);
      if (renderer === null) return null;
      const ext = { UNMASKED_RENDERER_WEBGL: 0x9246 };
      return {
        RENDERER: 0x1F01,
        getExtension: (n) => (n === 'WEBGL_debug_renderer_info' ? ext : n === 'WEBGL_lose_context' ? { loseContext() {} } : null),
        getParameter: (p) => (p === ext.UNMASKED_RENDERER_WEBGL ? renderer : 'WebKit WebGL'),
      };
    };
  }, renderer);
  const page = await context.newPage();
  await page.goto(`${BASE}/#/live`, { waitUntil: 'networkidle' });
  await page.waitForSelector('.live-feed');
  // The probe runs at idle time (at most 2 s after load) and records its
  // result; wait for it, or a GPU case would pass before the probe ran.
  await page.waitForFunction(() => document.documentElement.hasAttribute('data-render-probe'), null, { timeout: 5000 });
  return { context, page };
}

async function panelStyles(page) {
  return page.evaluate((sels) => {
    const out = {
      cls: document.documentElement.classList.contains('cs-software-render'),
      probe: document.documentElement.getAttribute('data-render-probe'),
      panels: {},
    };
    for (const s of sels) {
      const el = document.querySelector(s);
      if (!el) { out.panels[s] = null; continue; }
      const cs = getComputedStyle(el);
      out.panels[s] = { backdrop: cs.backdropFilter, bg: cs.backgroundColor };
    }
    return out;
  }, PANELS);
}

async function run() {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  console.log(`\nLive software-render fallback E2E against ${BASE}\n`);

  for (const [label, renderer] of [['SwiftShader', 'ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (Subzero)), SwiftShader driver)'], ['no WebGL', null]]) {
    await test(`${label}: panels drop the blur and are opaque`, async () => {
      const { context, page } = await openLive(browser, renderer);
      const r = await panelStyles(page);
      await context.close();
      assert(r.probe === 'software', `the probe should report software, reported ${r.probe}`);
      assert(r.cls, 'html.cs-software-render should be set');
      for (const [sel, st] of Object.entries(r.panels)) {
        assert(st, `${sel} not found`);
        assert(st.backdrop === 'none', `${sel} still has backdrop-filter ${st.backdrop}`);
        const alpha = /rgba?\(([^)]+)\)/.exec(st.bg);
        const parts = alpha ? alpha[1].split(',').map((x) => x.trim()) : [];
        assert(parts.length === 3 || parts[3] === '1', `${sel} background should be opaque, is ${st.bg}`);
      }
    });
  }

  await test('a GPU keeps the blur', async () => {
    const { context, page } = await openLive(browser, 'ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)');
    const r = await panelStyles(page);
    await context.close();
    assert(r.probe === 'gpu', `the probe should report a GPU, reported ${r.probe}`);
    assert(!r.cls, 'html.cs-software-render should not be set');
    for (const [sel, st] of Object.entries(r.panels)) {
      assert(st, `${sel} not found`);
      assert(/blur\(/.test(st.backdrop), `${sel} should keep its blur, has ${st.backdrop}`);
    }
  });

  await test('Matrix mode keeps its own zoom buttons without the blur', async () => {
    const { context, page } = await openLive(browser, null, { 'live-matrix-mode': 'true' });
    await page.waitForSelector('.matrix-theme .leaflet-control-zoom a');
    const r = await page.evaluate(() => {
      const cs = getComputedStyle(document.querySelector('.leaflet-control-zoom a'));
      return { bg: cs.backgroundColor, backdrop: cs.backdropFilter };
    });
    await context.close();
    assert(r.bg === 'rgb(10, 10, 10)', `Matrix zoom buttons should keep their background, have ${r.bg}`);
    assert(r.backdrop === 'none', `zoom buttons should drop the blur, have ${r.backdrop}`);
  });

  await browser.close();
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
}

run().catch((e) => { console.error('Fatal:', e); process.exit(1); });
