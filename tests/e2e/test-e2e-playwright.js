const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
/**
 * Playwright E2E tests — proof of concept
 * Runs against prod (analyzer.00id.net), read-only.
 * Usage: node test-e2e-playwright.js
 */
const { chromium } = require('playwright');
const { doesNotReject } = require('node:assert/strict');

const BASE = process.env.BASE_URL || 'http://localhost:3000';
const GO_BASE = process.env.GO_BASE_URL || '';  // e.g. https://analyzer.00id.net:82
const results = [];

async function test(name, fn) {
  try {
    await fn();
    results.push({ name, pass: true });
    console.log(`  \u2705 ${name}`);
  } catch (err) {
    if (err.skip) {
      results.push({ name, pass: true, skipped: true });
      console.log(`  ⏭ ${name}: ${err.message}`);
      return;
    }
    results.push({ name, pass: false, error: err.message });
    console.log(`  \u274c ${name}: ${err.message}`);
    console.log(`\nFail-fast: stopping after first failure.`);
    process.exit(1);
  }
}

function assert(condition, msg) {
  if (!condition) throw new Error(msg || 'Assertion failed');
}

// Use this instead of page.goto(BASE + '#/packets') for any test that waits on packet rows.
// A bare hash-change goto keeps the prior test's open detail pane in the DOM (hidden rows),
// which causes waitForSelector('table tbody tr:not([id^=vscroll])') to time out in CI.
// This helper always does a full reload so SPA state is clean before the test body runs.
async function gotoPackets(page) {
  await page.evaluate(() => {
    localStorage.removeItem('meshcore-groupbyhash');
    localStorage.setItem('meshcore-time-window', '525600');
  });
  await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
  await page.reload({ waitUntil: 'load' });
  await page.waitForSelector('table tbody tr[data-hash]', { timeout: 15000 });
}

async function openPacketCountView(fixturePage, full, stats, recentAdverts = []) {
  await fixturePage.addInitScript(() => {
    window.addEventListener('theme-refresh', () => { window.__packetCountThemeReady = true; }, { once: true });
  });
  const pubkey = 'b'.repeat(64);
  const node = { public_key: pubkey, name: 'Packet count fixture', role: 'repeater',
    last_seen: new Date().toISOString(), advert_count: 900,
    traffic_share_score: 0.25, bridge_score: 0.2 };
  await fixturePage.route('**/api/nodes**', async route => {
    const path = new URL(route.request().url()).pathname;
    let body;
    if (path === '/api/nodes') body = { nodes: [node], total: 1 };
    else if (path === '/api/nodes/' + pubkey) body = { node, recentAdverts };
    else if (path === '/api/nodes/' + pubkey + '/health') body = { stats };
    else return route.continue();
    await route.fulfill({ json: body });
  });
  // Initial theme refresh rebuilds node details; finish it before testing focus.
  await fixturePage.goto(`${BASE}/#/home`, { waitUntil: 'domcontentloaded' });
  await fixturePage.waitForFunction(() => window.__packetCountThemeReady);
  await fixturePage.goto(`${BASE}/#/nodes${full ? '/' + pubkey : ''}`, { waitUntil: 'domcontentloaded' });
  if (!full) await fixturePage.locator(`tr[data-key="${pubkey}"]`).click();
  const label = fixturePage.locator(full ? '#nodeFullBody td:first-child' : '#nodesRight dt')
    .filter({ hasText: 'Total Packets' });
  await label.waitFor();
  const count = await label.evaluate(el => el.nextElementSibling.innerText.trim());
  return { label, count };
}

async function run() {
  console.log('Launching Chromium...');
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage']
  });
  const context = await browser.newContext();
  // #1532 — `.live-controls` defaults collapsed; pre-seed the user's pin
  // preference so toggle children (#liveHeatToggle, etc.) are visible in
  // tests that pre-date the change.
  await context.addInitScript(() => {
    try { localStorage.setItem('live-controls-expanded', 'true'); } catch (_) {}
  });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);

  console.log(`\nRunning E2E tests against ${BASE}\n`);

  await test('#1554 shell reports a missing script once with inline handlers disabled', async () => {
    const fixturePage = await browser.newPage();
    try {
      const diagnostics = [];
      fixturePage.on('console', msg => {
        if (msg.type() === 'error' && msg.text().startsWith('Failed to load:')) diagnostics.push(msg.text());
      });
      const policy = "script-src-attr 'none'";
      await fixturePage.route(`${BASE}/`, async route => {
        const response = await route.fetch();
        await route.fulfill({ response, headers: { ...response.headers(), 'content-security-policy': policy } });
      });
      // The first script with a load diagnostic runs before app.js.
      let missing;
      await fixturePage.route('**/customize-v2.js*', route => {
        missing = route.request().url();
        return route.fulfill({ status: 404, body: '' });
      });
      const shell = await fixturePage.goto(`${BASE}/`);
      assert(shell.headers()['content-security-policy'] === policy, 'Expected inline handlers to be disabled');
      assert(missing, 'Expected the shell to request customize-v2.js');
      await fixturePage.route('**/missing-unmarked.js', route => route.fulfill({ status: 404, body: '' }));
      await fixturePage.evaluate(() => new Promise((resolve, reject) => {
        const script = document.createElement('script');
        script.addEventListener('error', () => resolve());
        script.addEventListener('load', () => reject(new Error('Expected the unmarked script to fail')));
        script.src = 'missing-unmarked.js';
        document.body.appendChild(script);
      }));
      await fixturePage.evaluate(() => new Promise(resolve => {
        const image = document.body.appendChild(new Image());
        image.addEventListener('error', () => resolve());
        image.src = 'data:image/png,broken';
      }));
      assert(diagnostics.length === 1 && diagnostics[0] === `Failed to load: ${missing}`,
        `Expected only the marked script diagnostic for ${missing}, got ${JSON.stringify(diagnostics)}`);
      assert(await fixturePage.locator('script[onerror]').count() === 0, 'Inline script onerror remains');
    } finally {
      await fixturePage.close();
    }
  });

  const zeroCounts = { totalTransmissions: 0, totalPackets: 0, totalObservations: 0 };
  for (const [scenario, full, stats, expected] of [
    ['preview keeps zero despite historical adverts', false, zeroCounts, '0'],
    ['full view keeps zero despite historical adverts', true, zeroCounts, '0'],
    ['full view compares numeric strings by value', true, { totalTransmissions: '7', totalObservations: 7 }, '7'],
    ['full view compares observations with the advert fallback', true, { totalObservations: '900' }, '900'],
    ['full view shows distinct zero observations', true, { totalPackets: 7, totalObservations: 0 }, '7 (seen 0×)'],
  ]) {
    await test(`#2688 Total Packets ${scenario}`, async () => {
      const fixturePage = await browser.newPage({ locale: 'en-US' });
      try {
        const { count } = await openPacketCountView(fixturePage, full, stats);
        assert(count === expected, `Expected ${expected}, got ${count}`);
      } finally {
        await fixturePage.close();
      }
    });
  }

  for (const [view, width, full, interaction] of [
    ['desktop side pane', 1280, false],
    ['desktop full view', 1280, true],
    ['mobile full view', 375, true],
  ].flatMap(([view, width, full]) =>
    ['', 'Escape', 'scroll edges', ...(width < 640 ? [] : ['hover Escape', 'hover transfer'])]
      .map(interaction => [view, width, full, interaction]))) {
    await test(`#2131 packet count help${interaction ? ' ' + interaction : ''} in ${view}`, async () => {
      const height = interaction === 'scroll edges' ? 600 : (width < 640 ? 667 : 900);
      const fixtureContext = await browser.newContext({
        viewport: { width, height }, hasTouch: width < 640, locale: 'en-US',
      });
      const fixturePage = await fixtureContext.newPage();
      const stats = { totalTransmissions: 233, totalPackets: 500, totalObservations: 12278 };
      // Score rows above Total Packets and adverts below it make both scroll
      // edges reachable without depending on relay wording or platform fonts.
      const recentAdverts = Array.from({ length: 12 }, (_, i) => ({ hash: i.toString(16).padStart(64, '0'),
        timestamp: new Date(Date.now() - i * 60000).toISOString(), payload_type: 4, route_type: 1 }));
      try {
        const { label, count } = await openPacketCountView(fixturePage, full, stats, recentAdverts);
        assert(count === (full ? '233 (seen 12,278×)' : '233'), `Packet counts changed: ${count}`);

        const help = label.getByRole('button', { name: 'Total Packets help', exact: true });
        assert(await help.count() === 1, `Total Packets help is missing in ${view}`);
        const descriptionId = await help.getAttribute('aria-describedby');
        assert(descriptionId, 'Packet count help must have an accessible description');
        const tooltip = fixturePage.locator('#' + descriptionId);
        assert(await tooltip.count() === 1, 'Packet count description must reference one tooltip');
        await fixturePage.mouse.move(0, 0);
        assert(!await tooltip.isVisible(), 'Packet count tooltip should start closed');
        if (width < 640) {
          await help.tap();
        } else {
          await help.hover();
          assert(await tooltip.isVisible(), 'Packet count help must open on hover');
          await fixturePage.mouse.move(0, 0);
          await help.focus();
          await fixturePage.keyboard.press('Shift+Tab');
          await fixturePage.keyboard.press('Tab');
          assert(await help.evaluate(el => el === document.activeElement), 'Packet count help must be keyboard reachable');
        }
        assert(await tooltip.isVisible(), `Packet count help is not visible after ${width < 640 ? 'tap' : 'keyboard focus'}`);
        const explanation = await tooltip.innerText();
        assert(/distinct transmissions/i.test(explanation), 'Help must explain the Total Packets count');
        assert(/originator/i.test(explanation) && /destination/i.test(explanation) && /resolved relay/i.test(explanation),
          'Help must explain that counted traffic can involve this node in different roles');
        assert(/seen/i.test(explanation) && /one transmission can have multiple observations/i.test(explanation),
          'Help must explain why seen observations can exceed transmissions');
        const box = await tooltip.boundingBox();
        assert(box && box.x >= 0 && box.x + box.width <= width && box.y >= 0 && box.y + box.height <= height,
          `Packet count help is clipped in ${view}`);
        const clippedBy = await tooltip.evaluate(el => {
          const rect = el.getBoundingClientRect();
          for (let parent = el.parentElement; parent; parent = parent.parentElement) {
            const style = getComputedStyle(parent);
            const bounds = parent.getBoundingClientRect();
            if ((/hidden|auto|scroll|clip/.test(style.overflowX) && (rect.left < bounds.left - 1 || rect.right > bounds.right + 1)) ||
                (/hidden|auto|scroll|clip/.test(style.overflowY) && (rect.top < bounds.top - 1 || rect.bottom > bounds.bottom + 1))) {
              return parent.id || parent.className || parent.tagName;
            }
          }
          return null;
        });
        assert(!clippedBy, `Packet count help is clipped by ${clippedBy} in ${view}`);
        if (width < 640) await label.locator('..').locator('td').nth(1).tap();
        else await fixturePage.keyboard.press('Tab');
        assert(!await tooltip.isVisible(), 'Packet count help must close when focus or touch moves away');

        if (interaction === 'Escape' || interaction === 'hover Escape') {
          const selectedUrl = fixturePage.url();
          if (interaction === 'Escape') await help.focus();
          else await help.hover();
          const focusedBeforeEscape = await fixturePage.evaluateHandle(() => document.activeElement);
          assert(await tooltip.isVisible(), 'Help must be open before Escape');
          await fixturePage.keyboard.press('Escape');
          assert(await help.count() === 1, `Escape dismissed the selected node in ${view}`);
          assert(fixturePage.url() === selectedUrl, `Escape changed the selected node URL in ${view}`);
          assert(await focusedBeforeEscape.evaluate(el => el === document.activeElement), 'Escape must preserve the current focus');
          assert(!await tooltip.isVisible(), 'Escape must dismiss the packet count help');
          await fixturePage.keyboard.press('Escape');
          await fixturePage.waitForFunction(() => location.hash === '#/nodes');
          await help.waitFor({ state: 'detached' });
          assert(await help.count() === 0, 'A second Escape must retain normal node dismissal');
          if (!full) assert(await fixturePage.locator('#nodesRight.empty').count() === 1, 'A second Escape must clear the side pane');
        }

        if (interaction === 'scroll edges') {
          await fixturePage.evaluate(() => document.fonts.ready);
          const container = fixturePage.locator(full ? '#nodeFullBody' : '#nodesRight');
          for (const edge of ['top', 'bottom']) {
            await help.evaluate((el, edge) => {
              const scroller = el.closest('#nodeFullBody, #nodesRight');
              const bounds = scroller.getBoundingClientRect();
              const trigger = el.getBoundingClientRect();
              const target = edge === 'top' ? bounds.top + 40 : bounds.bottom - trigger.height - 40;
              scroller.scrollTop += trigger.top - target;
            }, edge);
            const trigger = await help.boundingBox();
            const bounds = await container.boundingBox();
            assert(trigger && bounds && trigger.y >= bounds.y && trigger.y + trigger.height <= bounds.y + bounds.height,
              `Help trigger must remain visible near the ${edge} in ${view}`);
            assert(edge === 'top' ? trigger.y - bounds.y <= 50 : bounds.y + bounds.height - trigger.y - trigger.height <= 50,
              `Help trigger did not reach the ${edge} of the scroll container in ${view}`);
            if (width < 640) await help.tap();
            else await help.hover();
            assert(await tooltip.isVisible(), `Help must open after scrolling near the ${edge} in ${view}`);
            const tip = await tooltip.boundingBox();
            assert(tip && tip.x >= Math.max(0, bounds.x) && tip.x + tip.width <= Math.min(width, bounds.x + bounds.width) &&
              tip.y >= Math.max(0, bounds.y) && tip.y + tip.height <= Math.min(height, bounds.y + bounds.height),
            `Packet count help is clipped at the scroll container ${edge} in ${view}: ${JSON.stringify({ tip, bounds })}`);
            if (width < 640) await label.locator('..').locator('td').nth(1).tap();
            else await fixturePage.mouse.move(0, 0);
            assert(!await tooltip.isVisible(), 'Help must close before testing the next scroll edge');
          }
        }

        if (interaction === 'hover transfer') {
          assert(!await help.evaluate(el => el === document.activeElement), 'Hover transfer must not rely on trigger focus');
          await help.hover();
          assert(await tooltip.isVisible(), 'Help must open before pointer transfer');
          const tip = await tooltip.boundingBox();
          await fixturePage.mouse.move(tip.x + tip.width / 2, tip.y + tip.height / 2, { steps: 20 });
          assert(await tooltip.isVisible(), `Help disappeared while the pointer moved into its explanation in ${view}`);
          await fixturePage.mouse.move(0, 0);
          assert(!await tooltip.isVisible(), 'Help must close when the pointer leaves both trigger and explanation');
        }
      } finally {
        await fixtureContext.close();
      }
    });
  }

  // API contract fixtures exercise both real node renderers at desktop/mobile sizes.
  for (const width of [1280, 375]) {
    await test(`#2073 recent adverts grouped in both node views at ${width}px`, async () => {
      const fixtureContext = await browser.newContext({ viewport: { width, height: 900 } });
      const fixturePage = await fixtureContext.newPage();
      const pubkey = 'a'.repeat(64);
      const node = { public_key: pubkey, name: 'Advert fixture', role: 'repeater',
        last_seen: new Date().toISOString(), advert_count: 900 };
      const routes = [
        { advert_kind: 'flood', route_type: 1, raw_hex: '110000' },
        { advert_kind: 'zero_hop', route_type: 2, raw_hex: '120000' },
        { advert_kind: 'flood', route_type: 0, raw_hex: '10010203040000' },
        { advert_kind: 'zero_hop', route_type: 3, raw_hex: '13010203040000' },
        { advert_kind: 'other', route_type: 2, raw_hex: '1201ab00', path_json: '[]' },
        { route_type: null, raw_hex: null },
        { route_type: 2, raw_hex: '1200zz' },
        { advert_kind: 'mixed', route_type: 1, raw_hex: '110000' },
        { advert_kind: 'mixed', route_type: 2, raw_hex: '120000' },
        { route_type: 1, raw_hex: '110000' },
        { advert_kind: 'future_kind', route_type: 2, raw_hex: '120000' },
      ];
      let adverts = routes.map((route, i) => ({ ...route, hash: String(i + 1).repeat(16),
        timestamp: new Date(Date.now() - i * 60000).toISOString(), payload_type: 4,
        observer_name: `Fixture observer ${i + 1}`, snr: 7 + i, rssi: -80 - i, observation_count: 2,
        // Row 4 was heard through a relay: its signal is the relay's, not shown.
        path_json: i === 3 ? '["A1B2"]' : '[]' }));
      await fixturePage.route('**/api/nodes**', async route => {
        const path = new URL(route.request().url()).pathname;
        let body;
        if (path === '/api/nodes') body = { nodes: [node], total: 1 };
        else if (path === '/api/nodes/' + pubkey) body = { node, recentAdverts: adverts };
        else if (path === '/api/nodes/' + pubkey + '/health') body = {};
        else return route.continue();
        await route.fulfill({ json: body });
      });
      try {
        for (const empty of [false, true]) {
          if (empty) adverts = [];
          for (const full of [false, true]) {
            await fixturePage.goto(`${BASE}/#/nodes${full ? '/' + pubkey : ''}`, { waitUntil: 'domcontentloaded' });
            await fixturePage.reload({ waitUntil: 'domcontentloaded' });
            if (!full) await fixturePage.locator(`tr[data-key="${pubkey}"]`).click();
            // On phones a list click opens the full page; only desktop has a side pane.
            const fullView = full || width <= 640;
            const root = fullView ? '#node-packets' : '#advertTimeline';
            await fixturePage.locator(root).waitFor();
            const groups = await fixturePage.locator(root + ' [data-advert-kind]').evaluateAll(els => els.map(el => ({
              kind: el.dataset.advertKind,
              heading: el.querySelector('h5').textContent.trim(),
              rows: Array.from(el.querySelectorAll('a.ch-analyze-link'), a => ({
                href: a.getAttribute('href'),
                text: a.closest('.node-activity-item, .advert-entry').textContent,
              })),
              text: el.textContent,
              overflow: el.scrollWidth > el.clientWidth + 1,
            })));
            assert(groups.length === (empty ? 2 : 4), `Expected ${empty ? 2 : 4} advert groups, got ${groups.length}`);
            const expected = empty ? [[], []] : [[0, 2], [7, 8], [1, 3], [4, 5, 6, 9, 10]];
            const labels = empty ? ['Flood adverts', 'Direct adverts (empty path)'] : ['Flood adverts', 'Mixed flood / direct (empty path) adverts', 'Direct adverts (empty path)', 'Other / unknown adverts'];
            assert(groups.reduce((count, group) => count + group.rows.length, 0) === adverts.length, 'Each advert must appear exactly once');
            expected.forEach((indices, i) => {
              assert(groups[i].heading === `${labels[i]} (${indices.length})`, `Wrong sample count: ${groups[i].heading}`);
              assert(JSON.stringify(groups[i].rows.map(row => row.href)) === JSON.stringify(indices.map(j => '#/packets/' + adverts[j].hash)), 'Advert order or analyze links changed');
              assert(!groups[i].overflow, `${labels[i]} overflows at ${width}px`);
              if (empty) assert(groups[i].text.includes('None in this recent sample'), `${labels[i]} empty-state message missing`);
              indices.forEach((j, rowIndex) => {
                const advert = adverts[j];
                const row = groups[i].rows[rowIndex];
                const direct = advert.path_json === '[]';
                assert(row.text.includes(advert.observer_name) && row.text.includes(`SNR ${advert.snr}dB`) === direct && row.text.includes(`RSSI ${advert.rssi}dBm`) === direct, `RF/observer metadata changed for ${row.href}`);
              });
            });
            const heading = fullView ? fixturePage.locator('#node-packets h4') : fixturePage.locator('#advertTimeline').locator('..').locator('h4');
            assert(await heading.textContent() === `Recent Adverts (${adverts.length})`, 'Recent Adverts count must reflect sample, not lifetime');
            assert((await heading.getAttribute('title')).includes('originated'), 'Existing origin tooltip lost');
            const explanation = await heading.getAttribute('title');
            assert(explanation.includes('available observations') && explanation.includes('older history may be incomplete'), 'Grouping must explain the available-evidence limit');
            assert(explanation.includes('observed empty direct path') && explanation.includes('cannot prove an origin-local send or RF distance'), 'Both node views must distinguish an observed path from send origin and distance');
          }
        }
      } finally {
        await fixtureContext.close();
      }
    });
  }

  // --- Group: Home page (tests 1, 6, 7) ---

  // Test 1: Home page loads
  await test('Home page loads', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const title = await page.title();
    assert(title.toLowerCase().includes('corescope'), `Title "${title}" doesn't contain CoreScope`);
    const nav = await page.$('nav, .navbar, .nav, [class*="nav"]');
    assert(nav, 'Nav bar not found');
  });

  // #1137 follow-up: Aldrich webfont must actually load so the navbar logo SVG
  // renders in the intended typeface (not the silent monospace fallback).
  await test('#1137 Aldrich webfont is loaded for navbar logo SVG', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    // Explicitly request the font (waits for download). On the broken state
    // there is no @font-face for Aldrich, so no FontFace matches and check()
    // stays false — the assertion below fails on behavior, not infra.
    const aldrichLoaded = await page.evaluate(async () => {
      try { await document.fonts.load('1em Aldrich'); } catch (_) {}
      await document.fonts.ready;
      return document.fonts.check('1em Aldrich');
    });
    assert(aldrichLoaded, 'document.fonts.check("1em Aldrich") returned false — Aldrich is not loaded');
    // Sanity: the inline SVG <text> still declares Aldrich in its font-family.
    const fontFamily = await page.evaluate(() => {
      const t = document.querySelector('nav svg text, .navbar svg text, header svg text');
      return t ? (t.getAttribute('font-family') || getComputedStyle(t).fontFamily) : null;
    });
    assert(fontFamily && /aldrich/i.test(fontFamily),
      `Navbar SVG <text> font-family should include Aldrich, got: ${fontFamily}`);
  });

  // Test 6: Theme customizer opens (reuses home page from test 1)
  await test('Theme customizer opens', async () => {
    // Look for palette/customize button
    const btn = await page.$('button[title*="ustom" i], button[aria-label*="theme" i], [class*="customize"], button:has-text("\ud83c\udfa8")');
    if (!btn) {
      // Try finding by emoji content
      const allButtons = await page.$$('button');
      let found = false;
      for (const b of allButtons) {
        const text = await b.textContent();
        if (text.includes('\ud83c\udfa8')) {
          await b.click();
          found = true;
          break;
        }
      }
      assert(found, 'Could not find theme customizer button');
    } else {
      await btn.click();
    }
    await page.waitForFunction(() => {
      const html = document.body.innerHTML;
      return html.includes('preset') || html.includes('Preset') || html.includes('theme') || html.includes('Theme');
    });
    const html = await page.content();
    const hasCustomizer = html.includes('preset') || html.includes('Preset') || html.includes('theme') || html.includes('Theme');
    assert(hasCustomizer, 'Customizer panel not found after clicking');
  });

  await test('Customizer open does not overwrite server home config without edits', async () => {
    // TODO: requires running server with full customize/home wiring
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    await page.evaluate(() => {
      localStorage.removeItem('cs-theme-overrides');
      window.SITE_CONFIG = window.SITE_CONFIG || {};
      window.SITE_CONFIG.home = {
        heroTitle: 'Server Hero (E2E)',
        heroSubtitle: 'Server Subtitle (E2E)',
        steps: [{ emoji: 'S', title: 'Server Step', description: 'server' }],
        checklist: [{ question: 'Server Q', answer: 'Server A' }],
        footerLinks: [{ label: 'Server Link', url: '#/server' }]
      };
    });
    const before = await page.evaluate(() => JSON.stringify(window.SITE_CONFIG && window.SITE_CONFIG.home));
    const btn = await page.$('#customizeToggle, button[title*="ustom" i], [class*="customize"]');
    if (!btn) {
      console.log('    ⏭️  Customizer toggle not found — TODO: requires running server');
      return;
    }
    await btn.click();
    await page.waitForTimeout(200);
    const after = await page.evaluate(() => JSON.stringify(window.SITE_CONFIG && window.SITE_CONFIG.home));
    assert(after === before, 'Opening customizer should not mutate server home config');
  });

  await test('Home customization persists through page refresh', async () => {
    // TODO: requires running server with full customize/home wiring
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const toggleSelector = '#customizeToggle, button[title*="ustom" i], button[aria-label*="theme" i], [class*="customize"]';
    const btn = await page.$(toggleSelector);
    if (!btn) {
      console.log('    ⏭️  Customizer toggle not found — TODO: requires running server');
      return;
    }
    const editedHero = 'Persisted Hero From Playwright';
    await page.click(toggleSelector);
    const homeTab = page.locator('.cust-tab[data-tab="home"]');
    await homeTab.waitFor({ state: 'visible', timeout: 10000 });
    await homeTab.click();
    const heroInput = page.locator('[data-cv2-field="home.heroTitle"]');
    if (await heroInput.count() === 0) {
      console.log('    ⏭️  home.heroTitle input not found — TODO: requires running server');
      return;
    }
    await heroInput.waitFor({ state: 'visible', timeout: 10000 });
    await heroInput.fill(editedHero);
    await page.waitForTimeout(700); // debounce is 300ms, allow margin
    await page.reload({ waitUntil: 'domcontentloaded' });
    const persistedHero = await page.evaluate(() => {
      try {
        const saved = JSON.parse(localStorage.getItem('cs-theme-overrides') || '{}');
        return saved && saved.home ? saved.home.heroTitle : '';
      } catch {
        return '';
      }
    });
    assert(persistedHero === editedHero, `Expected persisted hero "${editedHero}" but got "${persistedHero}"`);
  });

  // Test 7: Dark mode toggle (fresh navigation \u2014 customizer panel may be open)
  await test('Dark mode toggle', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const themeBefore = await page.$eval('html', el => el.getAttribute('data-theme'));

    // The toggle may be a <label#darkModeToggle> wrapping a checkbox (new toggle-switch
    // design) or a <button#darkModeToggle> (legacy button design). Try the checkbox path
    // first, then fall back to the old button scan.
    let toggled = false;

    // New toggle-switch: click the label or directly set the checkbox
    const toggleLabel = await page.$('#darkModeToggle');
    if (toggleLabel) {
      await toggleLabel.click();
      toggled = true;
    } else {
      // Legacy fallback: scan buttons for sun/moon emoji
      const allButtons = await page.$$('button');
      for (const b of allButtons) {
        const text = await b.textContent();
        if (text.includes('\u2600') || text.includes('\ud83c\udf19') || text.includes('\ud83c\udf11') || text.includes('\ud83c\udf15')) {
          await b.click();
          toggled = true;
          break;
        }
      }
    }

    assert(toggled, 'Could not find dark mode toggle button');
    await page.waitForFunction(
      (before) => document.documentElement.getAttribute('data-theme') !== before,
      themeBefore
    );
    const themeAfter = await page.$eval('html', el => el.getAttribute('data-theme'));
    assert(themeBefore !== themeAfter, `Theme didn't change: before=${themeBefore}, after=${themeAfter}`);

    // PR #893 follow-up: tighten — if the new toggle-switch is present, verify
    // (a) the checkbox is present and behaves as role="switch", and
    // (b) the chosen theme persists across a full reload (localStorage path).
    const checkbox = await page.$('#darkModeCheckbox');
    if (checkbox) {
      const role = await checkbox.evaluate(el => el.getAttribute('role'));
      assert(role === 'switch', `Expected role="switch" on #darkModeCheckbox, got "${role}"`);
      const checkedNow = await checkbox.evaluate(el => el.checked);
      assert(checkedNow === (themeAfter === 'dark'),
        `Checkbox state out of sync: checked=${checkedNow}, theme=${themeAfter}`);
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.waitForSelector('#darkModeToggle');
      const themePersisted = await page.$eval('html', el => el.getAttribute('data-theme'));
      assert(themePersisted === themeAfter,
        `Theme did not persist across reload: was=${themeAfter}, after-reload=${themePersisted}`);
    }
  });

  // Test: Version info is on Perf page (not navbar)
  await test('Version info lives on Perf dashboard, not in navbar', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    // Wait for nav stats bar to load
    await page.waitForFunction(() => {
      const stats = document.getElementById('navStats');
      return stats && stats.textContent.trim().length > 5;
    }, { timeout: 10000 });
    const navStats = await page.$('#navStats');
    assert(navStats, 'Nav stats bar (#navStats) not found');
    // Version/engine badges must NOT appear in the navbar
    const navVersionBadge = await page.$('#navStats .version-badge');
    assert(!navVersionBadge, 'version-badge should not be in the navbar (moved to Perf dashboard)');
    const navEngineBadge = await page.$('#navStats .engine-badge');
    assert(!navEngineBadge, 'engine-badge should not be in the navbar (moved to Perf dashboard)');
    // Check if health API exposes version info
    const hasVersionData = await page.evaluate(async () => {
      try {
        const res = await fetch('/api/health');
        const data = await res.json();
        return !!(data.version || data.commit);
      } catch { return false; }
    });
    if (!hasVersionData) {
      console.log('    ⏭️  Server does not expose version/commit in /api/health — perf card test skipped');
      return;
    }
    // Version card should appear on the Perf dashboard
    await page.goto(`${BASE}/#/perf`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => {
      const cards = document.querySelectorAll('.perf-card .perf-label');
      return Array.from(cards).some(el => el.textContent.trim() === 'Version');
    }, { timeout: 10000 });
    // waitForFunction already confirmed the Version label exists; just grab the num text
    const versionNumText = await page.evaluate(() => {
      const labels = document.querySelectorAll('.perf-card .perf-label');
      const label = Array.from(labels).find(el => el.textContent.trim() === 'Version');
      if (!label) return null;
      const num = label.closest('.perf-card').querySelector('.perf-num, .perf-num--small');
      return num ? num.textContent.trim() : '';
    });
    assert(versionNumText !== null, 'Version perf-card not found on #/perf');
    assert(versionNumText.length > 0, 'Version card .perf-num should have non-empty text');
  });

  // --- Group: Nodes page (tests 2, 5) ---

  await test('Nodes reloads once per area change and stops listening on departure (#2758)', async () => {
    const view = await browser.newPage();
    try {
      await view.route('**/api/config/areas', route => route.fulfill({ json: [
        { key: 'north', label: 'North' }, { key: 'south', label: 'South' },
      ] }));
      await view.goto(BASE + '/#/home');
      // Count first-page loads before api() coalesces identical requests.
      const calls = await view.evaluateHandle(() => {
        const get = window.api;
        const areas = [];
        window.api = (path, options) => {
          const url = new URL(path, location.origin);
          if (url.pathname === '/nodes' && url.searchParams.get('offset') === '0') {
            const area = url.searchParams.get('area');
            areas.push(area);
            if (area) {
              const node = {
                name: area + ' relay', public_key: (area === 'north' ? 'AA' : 'BB').repeat(32),
                role: 'repeater', last_heard: new Date().toISOString(),
              };
              return Promise.resolve({ nodes: [node], total: 1, has_more: false });
            }
          }
          return get(path, options);
        };
        return areas;
      });
      async function selectArea(selector, key) {
        const picker = view.locator(selector);
        await picker.locator('.region-dropdown-trigger').click();
        await calls.evaluate(areas => { areas.length = 0; });
        await picker.locator(`[data-area="${key}"]`).click();
        return calls.jsonValue();
      }

      let lastTrigger;
      for (const key of ['north', 'south']) {
        await view.goto(BASE + '/#/nodes');
        await view.locator('#nodesLeft[data-loaded="true"]').waitFor();
        const loads = await selectArea('#nodesAreaFilter', key);
        assert(loads.length === 1 && loads[0] === key, `Expected one ${key} load, got ${JSON.stringify(loads)}`);
        await view.locator('#nodesBody').getByText(key + ' relay', { exact: true }).waitFor();
        lastTrigger = await view.locator('#nodesAreaFilter .region-dropdown-trigger').elementHandle();
        await lastTrigger.click();
        await view.goto(BASE + '/#/home');
        await view.locator('#app h1').waitFor();
      }

      // Check the detached picker before another init can release its document listener.
      const expanded = await lastTrigger.getAttribute('aria-expanded');
      await view.locator('#app h1').click();
      assert(await lastTrigger.getAttribute('aria-expanded') === expanded, 'Detached picker reacted to a Home click');
      await view.evaluate(() => {
        const picker = document.createElement('div');
        picker.id = 'otherAreaFilter';
        document.getElementById('app').prepend(picker);
        return window.AreaFilter.init(picker);
      });
      const inactive = await selectArea('#otherAreaFilter', 'north');
      assert(inactive.length === 0, `Expected no Nodes loads on Home, got ${inactive.length}`);
      await view.evaluate(() => {
        const previous = window.RegionFilter.getSelected();
        window.RegionFilter.setSelected(previous ? null : ['SFO']);
        window.RegionFilter.setSelected(previous);
      });
      assert((await calls.jsonValue()).length === 0, 'Changing regions on Home must not reload Nodes');
      await view.goto(BASE + '/#/nodes');
      await view.locator('#nodesLeft[data-loaded="true"]').waitFor();
      const rows = await view.locator('#nodesBody').innerText();
      assert(rows.includes('north relay') && !rows.includes('south relay'),
        'Returning to Nodes must show the area selected on Home');
    } finally {
      await view.close();
    }
  });

  await test('Nodes cannot export the last area while the next one loads or fails (#2785)', async () => {
    const view = await browser.newPage();
    try {
      await view.route('**/api/config/areas', route => route.fulfill({ json: [
        { key: 'north', label: 'North' }, { key: 'south', label: 'South' },
      ] }));
      await view.addInitScript(() => localStorage.setItem('meshcore-area-filter', 'north'));
      let failSouth;
      const south = new Promise(resolve => { failSouth = resolve; });
      await view.route(url => url.pathname === '/api/nodes' && url.searchParams.has('offset'), async route => {
        const area = new URL(route.request().url()).searchParams.get('area');
        if (area === 'south') {
          await south;
          return route.fulfill({ status: 500, json: { error: 'unavailable' } });
        }
        return route.fulfill({ json: { has_more: false, counts: { repeaters: 1 }, nodes: [
          { name: 'north relay', public_key: 'a'.repeat(64), role: 'repeater', lat: 45, lon: -75 },
        ] } });
      });
      await view.goto(BASE + '/#/nodes');
      const button = view.locator('#nodesExportBtn');
      const rows = view.locator('#nodesBody tr[data-key]');
      await rows.first().waitFor();
      assert(await button.isEnabled(), 'North has one exportable contact');
      await view.locator('#nodesAreaFilter .region-dropdown-trigger').click();
      await view.locator('#nodesAreaFilter [data-area="south"]').click();
      const pending = await button.isDisabled() && await rows.count() === 0;
      failSouth();
      await view.locator('#nodesBody [role="alert"]').waitFor();
      assert(pending, 'North contacts stayed available while South was loading');
      assert(await button.isDisabled() && await rows.count() === 0, 'Failed South load left North exportable');
      await view.locator('#nodesAreaFilter .region-dropdown-trigger').click();
      await view.locator('#nodesAreaFilter [data-area="north"]').click();
      await rows.first().waitFor();
      assert(await button.isEnabled(), 'A successful load should re-enable export');
    } finally {
      await view.close();
    }
  });

  await test('Nodes finishes a slow page before refreshing for adverts (#2785)', async () => {
    const view = await browser.newPage();
    try {
      await view.goto(BASE + '/#/home');
      await view.locator('#app h1').waitFor();
      const load = await view.evaluateHandle(() => {
        const get = window.api;
        const subscribe = window.debouncedOnWS;
        const state = { offsets: [] };
        window.debouncedOnWS = (fn, ms) => {
          state.advert = () => fn([{ type: 'packet', data: { packet: { payload_type: 4 } } }]);
          return subscribe(fn, ms);
        };
        window.api = (path, options) => {
          const url = new URL(path, location.origin);
          if (url.pathname !== '/nodes' || !url.searchParams.has('offset')) return get(path, options);
          const offset = Number(url.searchParams.get('offset'));
          state.offsets.push(offset);
          if (state.offsets.length === 1) return Promise.resolve({ nodes: [], has_more: true });
          return new Promise(resolve => {
            state.finish = name => resolve({ nodes: [
              { name, public_key: 'a'.repeat(64), role: 'repeater' },
            ], has_more: false });
          });
        };
        return state;
      });
      await view.goto(BASE + '/#/nodes');
      await view.waitForFunction(state => state.finish && state.advert, load);
      const offsets = await load.evaluate(state => {
        state.advert();
        state.advert();
        return state.offsets.slice();
      });
      assert(offsets.join() === '0,500', 'Adverts restarted a pending load: ' + offsets);
      await load.evaluate(state => state.finish('first relay'));
      await view.locator('#nodesBody').getByText('first relay', { exact: true }).waitFor();
      assert(await load.evaluate(state => state.offsets.join()) === '0,500,0', 'Expected one follow-up load');
      await load.evaluate(state => state.finish('updated relay'));
      await view.locator('#nodesBody').getByText('updated relay', { exact: true }).waitFor();
    } finally {
      await view.close();
    }
  });

  for (const status of [200, 500]) {
    await test(`Nodes ignores a late All Regions page (${status}) in the table and export (#2785)`, async () => {
      const view = await browser.newPage();
      try {
        await view.route('**/api/config/regions', route => route.fulfill({ json: { QBB: 'QBB', SFO: 'SFO' } }));
        await view.goto(BASE + '/#/home');
        await view.locator('#app h1').waitFor();
        const pages = await view.evaluateHandle(() => {
          const get = window.api;
          const state = { calls: [] };
          const contact = (name, digit) => ({
            name, public_key: digit.repeat(64), role: 'repeater', lat: 45, lon: -75,
            last_heard: new Date().toISOString(),
          });
          window.api = (path, options) => {
            const url = new URL(path, location.origin);
            if (url.pathname !== '/nodes' || !url.searchParams.has('offset')) return get(path, options);
            const region = url.searchParams.get('region') || '';
            const offset = url.searchParams.get('offset');
            state.calls.push(region + ':' + offset);
            if (region === 'QBB') return Promise.resolve({ nodes: [contact('qbb relay', 'b')], has_more: false });
            if (offset === '0') return Promise.resolve({ nodes: [contact('all relay', 'a')], has_more: true });
            if (offset === '500') {
              return new Promise((resolve, reject) => {
                state.release = code => {
                  if (code === 500) reject(Object.assign(new Error('API 500: ' + path), { status: code }));
                  else resolve({ nodes: [contact('late relay', 'c')], has_more: true });
                };
              });
            }
            return Promise.resolve({ nodes: [], has_more: false });
          };
          return state;
        });
        await view.goto(BASE + '/#/nodes');
        await view.waitForFunction(state => !!state.release, pages);
        await view.evaluate(() => window.RegionFilter.setSelected(['QBB']));
        await view.locator('#nodesBody').getByText('qbb relay', { exact: true }).waitFor();
        await pages.evaluate((state, code) => state.release(code), status);

        const calls = await pages.evaluate(state => state.calls);
        assert(calls.join(',') === ':0,:500,QBB:0', 'Unexpected pagination: ' + calls.join(','));
        const keys = await view.locator('#nodesBody tr[data-key]').evaluateAll(rows => rows.map(r => r.dataset.key));
        assert(keys.length === 1 && keys[0] === 'b'.repeat(64), 'Wrong region in table: ' + keys);
        const [download] = await Promise.all([
          view.waitForEvent('download', { timeout: 5000 }),
          view.locator('#nodesExportBtn').click(),
        ]);
        const { contacts } = JSON.parse(require('fs').readFileSync(await download.path(), 'utf8'));
        assert(contacts.length === 1 && contacts[0].public_key === keys[0], 'Export must contain only the QBB contact');
      } finally {
        await view.close();
      }
    });
  }

  // Test 2: Nodes page loads with data
  await test('Nodes page loads with data', async () => {
    await page.goto(`${BASE}/#/nodes`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });
    await page.waitForSelector('table tbody tr:not([id^=vscroll])');
    const headers = await page.$$eval('th', els => els.map(e => e.textContent.trim()));
    for (const col of ['Name', 'Public Key', 'Role']) {
      assert(headers.some(h => h.includes(col)), `Missing column: ${col}`);
    }
    assert(headers.some(h => h.includes('Last Seen') || h.includes('Last')), 'Missing Last Seen column');
    const rows = await page.$$('table tbody tr:not([id^=vscroll])');
    assert(rows.length >= 1, `Expected >=1 nodes, got ${rows.length}`);
  });

  // Test 5: Node detail loads (reuses nodes page from test 2)
  await test('Node detail loads', async () => {
    await page.waitForSelector('table tbody tr:not([id^=vscroll])');
    // Use page.click() instead of an element handle to avoid detached-element races
    // when the WebSocket auto-refresh re-renders the table between querySelector and click.
    await page.click('table tbody tr:not([id^=vscroll])');
    // Wait for detail pane to appear
    await page.waitForSelector('.node-detail');
    const html = await page.content();
    // Check for status indicator
    const hasStatus = html.includes('\ud83d\udfe2') || html.includes('\u26aa') || html.includes('status') || html.includes('Active') || html.includes('Stale');
    assert(hasStatus, 'No status indicator found in node detail');
  });

  // Test: Node side panel Details link navigates to full detail page (#778)
  await test('Node side panel Details link navigates', async () => {
    await page.goto(`${BASE}/#/nodes`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });
    await page.waitForSelector('table tbody tr:not([id^=vscroll])');
    // Use page.click() to avoid detached-element race with WebSocket auto-refresh.
    await page.click('table tbody tr:not([id^=vscroll])');
    await page.waitForSelector('.node-detail');
    // Find the Details button in the side panel. The a.btn-primary next to
    // it is the Analytics link (#2218).
    await page.waitForSelector('#nodesRight .node-detail-btn');
    const pk = await page.$eval('#nodesRight .node-detail-btn', el => el.getAttribute('data-pubkey'));
    assert(pk, 'Details button not found in side panel');
    const href = '#/nodes/' + pk;
    // Click the Details button — this should navigate to the full detail page
    await page.click('#nodesRight .node-detail-btn');
    // Wait for navigation — the full detail page has sections like neighbors/packets
    await page.waitForFunction((expectedHash) => {
      return location.hash === expectedHash;
    }, href, { timeout: 5000 });
    // Verify we're on the full detail page (should have section tabs or detail content)
    const hash = await page.evaluate(() => location.hash);
    assert(hash === href, `Expected hash "${href}" but got "${hash}"`);
  });

  // Test: Nodes page has WebSocket auto-update listener (#131)
  // NOTE: This test verifies the WS *infrastructure* exists on the Nodes page.
  // It deliberately does NOT wait for `table tbody tr` — that creates a flake
  // because rows arriving via WS push are timing-dependent in CI. The preceding
  // "Nodes page loads with data" test already covers initial table population.
  await test('Nodes page has WebSocket auto-update', async () => {
    await page.goto(`${BASE}/#/nodes`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });
    // #1173: #liveDot was replaced by the brand-logo packet-pulse animation.
    // WS connectivity is now reflected by the .logo-disconnected class on the
    // SVG (added on close, removed on open). Verify the Logo state machine and
    // the WS infra exist; actual connection is best-effort.
    const logoExists = await page.$('.brand-logo');
    assert(logoExists, 'Brand logo (.brand-logo) not found — needed for WS state surface');
    // Verify WS infrastructure exists (onWS/offWS globals from app.js)
    const hasWsInfra = await page.evaluate(() => {
      return typeof onWS === 'function' && typeof offWS === 'function';
    });
    assert(hasWsInfra, 'WebSocket listener infrastructure (onWS/offWS) should be available');
    // Verify the Logo connection-state hook exists (#1173). The seam at
    // window.__corescopeLogo.setConnected exposes the state-toggle for tests.
    const hasLogoSeam = await page.evaluate(() => {
      return !!(window.__corescopeLogo && typeof window.__corescopeLogo.setConnected === 'function');
    });
    assert(hasLogoSeam, 'Logo state seam (window.__corescopeLogo.setConnected) should be available');
    // Best-effort: if WS connects within 5s, verify the .logo-disconnected
    // class is absent. Don't fail otherwise — CI may not have a live MQTT
    // feed. Infra-existence assertions above are the contract.
    try {
      await page.waitForFunction(() => {
        const lg = document.querySelector('.brand-logo');
        return lg && !lg.classList.contains('logo-disconnected');
      }, { timeout: 5000 });
    } catch (_) {
      // WS may not connect against remote — Logo seam existence is sufficient
    }
  });

  // --- Group: Map page (tests 3, 9, 10, 13, 16) ---

  // Test 3: Map page loads with markers
  await test('Map page loads with markers', async () => {
    await page.goto(`${BASE}/#/map`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });
    await page.waitForSelector('.leaflet-container');
    await page.waitForSelector('.leaflet-tile-loaded');
    // Wait for markers/overlays to render (may not exist with empty DB)
    try {
      await page.waitForSelector('.leaflet-marker-icon, .leaflet-interactive, circle, .marker-cluster, .leaflet-marker-pane > *, .leaflet-overlay-pane svg path, .leaflet-overlay-pane svg circle', { timeout: 8000 });
    } catch (_) {
      // No markers with empty DB \u2014 assertion below handles it
    }
    const markers = await page.$$('.leaflet-marker-icon, .leaflet-interactive, circle, .marker-cluster, .leaflet-marker-pane > *, .leaflet-overlay-pane svg path, .leaflet-overlay-pane svg circle');
    assert(markers.length > 0, 'No map markers/overlays found');
  });

  // Test 9: Map heat checkbox persists in localStorage (reuses map page)
  await test('Map heat checkbox persists in localStorage', async () => {
    await page.waitForSelector('#mcHeatmap');
    // Uncheck first to ensure clean state
    await page.evaluate(() => localStorage.removeItem('meshcore-map-heatmap'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#mcHeatmap');
    let checked = await page.$eval('#mcHeatmap', el => el.checked);
    assert(!checked, 'Heat checkbox should be unchecked by default');
    // Check it
    await page.click('#mcHeatmap');
    const stored = await page.evaluate(() => localStorage.getItem('meshcore-map-heatmap'));
    assert(stored === 'true', `localStorage should be "true" but got "${stored}"`);
    // Reload and verify persisted — wait for async map init to restore state
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => {
      const el = document.getElementById('mcHeatmap');
      return el && el.checked;
    }, { timeout: 10000 });
    checked = await page.$eval('#mcHeatmap', el => el.checked);
    assert(checked, 'Heat checkbox should be checked after reload');
    // Clean up
    await page.evaluate(() => localStorage.removeItem('meshcore-map-heatmap'));
  });

  // Test 10: Map heat checkbox is not disabled (unless matrix mode)
  await test('Map heat checkbox is clickable', async () => {
    await page.waitForSelector('#mcHeatmap');
    const disabled = await page.$eval('#mcHeatmap', el => el.disabled);
    assert(!disabled, 'Heat checkbox should not be disabled');
    // Click and verify state changes
    const before = await page.$eval('#mcHeatmap', el => el.checked);
    await page.click('#mcHeatmap');
    const after = await page.$eval('#mcHeatmap', el => el.checked);
    assert(before !== after, 'Heat checkbox state should toggle on click');
  });

  // Test 13: Heatmap opacity stored in localStorage (reuses map page)
  await test('Heatmap opacity persists in localStorage', async () => {
    await page.evaluate(() => localStorage.setItem('meshcore-heatmap-opacity', '0.5'));
    // Enable heat to trigger layer creation with saved opacity
    await page.evaluate(() => localStorage.setItem('meshcore-map-heatmap', 'true'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#mcHeatmap');
    const opacity = await page.evaluate(() => localStorage.getItem('meshcore-heatmap-opacity'));
    assert(opacity === '0.5', `Opacity should persist as "0.5" but got "${opacity}"`);
    // Verify the canvas element has the opacity applied (if heat layer exists)
    const canvasOpacity = await page.evaluate(() => {
      if (window._meshcoreHeatLayer && window._meshcoreHeatLayer._canvas) {
        return window._meshcoreHeatLayer._canvas.style.opacity;
      }
      return null; // no heat layer (no node data) \u2014 skip
    });
    if (canvasOpacity !== null) {
      assert(canvasOpacity === '0.5', `Canvas opacity should be "0.5" but got "${canvasOpacity}"`);
    }
    // Clean up
    await page.evaluate(() => {
      localStorage.removeItem('meshcore-heatmap-opacity');
      localStorage.removeItem('meshcore-map-heatmap');
    });
  });

  // Test 16: Map re-renders markers on resize (decollision recalculates)
  await test('Map re-renders on resize', async () => {
    await page.waitForSelector('.leaflet-container');
    // Wait for markers (may not exist with empty DB)
    try {
      await page.waitForSelector('.leaflet-marker-icon, .leaflet-interactive', { timeout: 8000 });
    } catch (_) {
      // No markers with empty DB
    }
    // Count markers before resize
    const beforeCount = await page.$$eval('.leaflet-marker-icon, .leaflet-interactive', els => els.length);
    // Resize viewport
    await page.setViewportSize({ width: 600, height: 400 });
    // Wait for Leaflet to process resize
    await page.waitForFunction(() => {
      const c = document.querySelector('.leaflet-container');
      return c && c.offsetWidth <= 600;
    });
    // Markers should still be present after resize (re-rendered, not lost)
    const afterCount = await page.$$eval('.leaflet-marker-icon, .leaflet-interactive', els => els.length);
    assert(afterCount > 0, `Should have markers after resize, got ${afterCount}`);
    // Restore
    await page.setViewportSize({ width: 1280, height: 720 });
  });

  // --- Group: Packets page (test 4) ---

  // Test 4: Packets page loads with filter
  await test('Packets page loads with filter', async () => {
    // Ensure desktop viewport and broad time window so fixture timestamps are included.
    await page.setViewportSize({ width: 1280, height: 720 });
    // Set time window BEFORE packets.js IIFE re-executes (525600 min ≈ 1 year).
    // Navigate to the packets URL then reload — avoids about:blank cross-origin issues
    // that can prevent the SPA from fully initializing within the timeout.
    await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
    await page.evaluate(() => localStorage.setItem('meshcore-time-window', '525600'));
    await page.reload({ waitUntil: 'load' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });
    await page.waitForSelector('table tbody tr:not([id^=vscroll])', { timeout: 15000 });
    const rowsBefore = await page.$$('table tbody tr:not([id^=vscroll])');
    assert(rowsBefore.length > 0, 'No packets visible');
    // Use the specific filter input
    const filterInput = await page.$('#packetFilterInput');
    assert(filterInput, 'Packet filter input not found');
    await filterInput.fill('type == ADVERT');
    // Client-side filter has input debounce (~250ms); wait for it to apply
    await page.waitForTimeout(500);
    // Verify filter was applied (count may differ)
    const rowsAfter = await page.$$('table tbody tr:not([id^=vscroll])');
    assert(rowsAfter.length > 0, 'No packets after filtering');
  });

  // Test (#1791): "Group Data" (payload_type=6) appears in the message-type
  // filter checklist and selecting it narrows the table to type-6 rows only.
  await test('Packets type filter includes Group Data (#1791)', async () => {
    // Selector shared across assertion + interaction; keep in one place.
    const TYPE_6_CHECKBOX_SEL = '#typeMenu input[data-type-id="6"]';
    // Wide time window so the seeded GRP_DATA fixture row is included.
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
    await page.evaluate(() => {
      localStorage.setItem('meshcore-time-window', '525600');
      localStorage.removeItem('meshcore-type-filter');
    });
    await page.reload({ waitUntil: 'load' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });
    await page.waitForSelector('table tbody tr:not([id^=vscroll])', { timeout: 15000 });

    // Open the type multi-select menu.
    const typeTrigger = await page.$('#typeTrigger');
    assert(typeTrigger, 'Type filter trigger (#typeTrigger) not found');
    await typeTrigger.click();
    await page.waitForSelector('#typeMenu.open', { timeout: 5000 });

    // Assert the Group Data checkbox exists (regression: was missing in #1791).
    const grpDataCheckbox = await page.$(TYPE_6_CHECKBOX_SEL);
    assert(grpDataCheckbox, '#1791: "Group Data" (data-type-id="6") checkbox missing from type filter menu');
    const grpDataLabel = await page.$eval(TYPE_6_CHECKBOX_SEL, el => (el.parentElement && el.parentElement.textContent || '').trim());
    // Strict equality: the rendered label must be exactly "Group Data"
    // (no casing/whitespace drift) to guard against silent renames.
    assert(grpDataLabel === 'Group Data', `#1791: checkbox for type 6 should be labeled exactly "Group Data", got "${grpDataLabel}"`);

    // Select only Group Data and verify the table narrows to type-6 rows.
    await grpDataCheckbox.click();
    // Filter is applied via renderTableRows synchronously; allow a frame for DOM swap.
    await page.waitForFunction(() => {
      const rows = document.querySelectorAll('#pktBody tr:not([id^=vscroll])');
      if (rows.length === 0) return false;
      // Every visible row should show the Group Data badge.
      return Array.from(rows).every(r => {
        const badge = r.querySelector('.col-type .badge');
        return badge && /Group Data/i.test(badge.textContent || '');
      });
    }, { timeout: 5000 });

    const badgeTexts = await page.$$eval('#pktBody tr:not([id^=vscroll]) .col-type .badge', els => els.map(e => e.textContent.trim()));
    assert(badgeTexts.length > 0, '#1791: expected at least one Group Data row after filter');
    const nonGrp = badgeTexts.filter(t => !/Group Data/i.test(t));
    assert(nonGrp.length === 0, `#1791: type filter should yield only Group Data rows, found other types: ${nonGrp.join(',')}`);

    // Cleanup: close the open #typeMenu, clear all localStorage keys this
    // test set, and reload so the in-memory `selectedTypes` Set is reset
    // for subsequent tests (clearing localStorage alone leaks state).
    await typeTrigger.click();
    await page.waitForSelector('#typeMenu:not(.open)', { timeout: 5000 }).catch(() => {});
    await page.evaluate(() => {
      localStorage.removeItem('meshcore-type-filter');
      localStorage.removeItem('meshcore-time-window');
    });
    await page.reload({ waitUntil: 'load' });
  });

  // Test (#1798): The Packets-page type checklist must include the three
  // firmware payload types currently missing from `typeMap` in `public/packets.js`:
  //   10 — Multipart
  //   11 — Control
  //   15 — Raw Custom
  // Other surfaces (`packet-filter.js`, `live.js`, `map.js`) already know about
  // these three types; only the Packets checklist UI omits them. This regression
  // test renders the checklist and asserts each new `data-type-id` checkbox is
  // present with the expected label.
  await test('Packets type filter includes Multipart/Control/Raw Custom (#1798)', async () => {
    const EXPECTED = [
      { id: '10', label: 'Multipart' },
      { id: '11', label: 'Control' },
      { id: '15', label: 'Raw Custom' },
    ];
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
    await page.evaluate(() => {
      localStorage.setItem('meshcore-time-window', '525600');
      localStorage.removeItem('meshcore-type-filter');
    });
    await page.reload({ waitUntil: 'load' });
    await page.waitForSelector('[data-loaded="true"]', { timeout: 15000 });

    // Open the type multi-select menu.
    const typeTrigger = await page.$('#typeTrigger');
    assert(typeTrigger, 'Type filter trigger (#typeTrigger) not found');
    await typeTrigger.click();
    await page.waitForSelector('#typeMenu.open', { timeout: 5000 });

    for (const { id, label } of EXPECTED) {
      const sel = `#typeMenu input[data-type-id="${id}"]`;
      const cb = await page.$(sel);
      assert(cb, `#1798: checkbox for data-type-id="${id}" (${label}) missing from type filter menu`);
      const rendered = await page.$eval(sel, el => (el.parentElement && el.parentElement.textContent || '').trim());
      assert(rendered === label, `#1798: checkbox for type ${id} should be labeled exactly "${label}", got "${rendered}"`);
    }

    // Cleanup: close menu and reset state for subsequent tests.
    await typeTrigger.click();
    await page.waitForSelector('#typeMenu:not(.open)', { timeout: 5000 }).catch(() => {});
    await page.evaluate(() => {
      localStorage.removeItem('meshcore-type-filter');
      localStorage.removeItem('meshcore-time-window');
    });
    await page.reload({ waitUntil: 'load' });
  });

  await test('Packets initial fetch honors persisted time window', async () => {
    // Set persisted time window to 60 min and reload so the IIFE reads it
    await page.evaluate(() => localStorage.setItem('meshcore-time-window', '60'));

    const packetsRequestPromise = page.waitForRequest((req) => {
      try {
        const parsed = new URL(req.url());
        return parsed.pathname === '/api/packets' && parsed.searchParams.has('since');
      } catch {
        return false;
      }
    }, { timeout: 10000 });

    // Force a full page reload to reset module-level state (savedTimeWindowMin is
    // read from localStorage once at IIFE time). Navigating from /#/packets to /#/packets
    // is a hash-only change — no reload, so the IIFE never re-reads localStorage.
    // Going to / first forces a fresh page load, then the hash change to /#/packets
    // calls init() with the freshly-read savedTimeWindowMin = 60.
    await page.goto(`${BASE}/`, { waitUntil: 'load' });
    await page.goto(`${BASE}/#/packets`, { waitUntil: 'load' });
    await page.waitForSelector('#fTimeWindow', { timeout: 10000 });
    const timeWindowValue = await page.$eval('#fTimeWindow', (el) => el.value);
    assert(timeWindowValue === '60', `Expected time window dropdown to restore 60, got ${timeWindowValue}`);

    const req = await packetsRequestPromise;
    const parsed = new URL(req.url());
    const since = parsed.searchParams.get('since');
    assert(since, 'Expected since query parameter on initial packets request');

    const deltaMin = (Date.now() - Date.parse(since)) / 60000;
    assert(deltaMin > 45 && deltaMin < 75, `Expected ~60 minute window, got ${deltaMin.toFixed(2)} minutes`);
  });

  // Test: Packet detail pane hidden on fresh load
  await test('Packets detail pane hidden on fresh load', async () => {
    await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#pktRight', { state: 'attached' });
    const isEmpty = await page.$eval('#pktRight', el => el.classList.contains('empty'));
    assert(isEmpty, 'Detail pane should have "empty" class on fresh load');
  });

  // Test: Packets groupByHash toggle changes view
  await test('Packets groupByHash toggle works', async () => {
    // Restore wide time window — previous test set it to 60 min which excludes fixture data
    await page.evaluate(() => localStorage.setItem('meshcore-time-window', '525600'));
    await page.reload({ waitUntil: 'load' });
    await page.waitForSelector('table tbody tr:not([id^=vscroll])', { timeout: 15000 });
    const groupBtn = await page.$('#fGroup');
    assert(groupBtn, 'Group by hash button (#fGroup) not found');
    // Check initial state (default is grouped/active)
    const initialActive = await page.$eval('#fGroup', el => el.classList.contains('active'));
    // Click to toggle
    await groupBtn.click();
    await page.waitForFunction((wasActive) => {
      const btn = document.getElementById('fGroup');
      return btn && btn.classList.contains('active') !== wasActive;
    }, initialActive, { timeout: 5000 });
    const afterFirst = await page.$eval('#fGroup', el => el.classList.contains('active'));
    assert(afterFirst !== initialActive, 'Group button state should change after click');
    await page.waitForSelector('table tbody tr:not([id^=vscroll])');
    const rows = await page.$$eval('table tbody tr:not([id^=vscroll])', r => r.length);
    assert(rows > 0, 'Should have rows after toggle');
    // Click again to toggle back
    await groupBtn.click();
    await page.waitForFunction((prev) => {
      const btn = document.getElementById('fGroup');
      return btn && btn.classList.contains('active') !== prev;
    }, afterFirst, { timeout: 5000 });
    const afterSecond = await page.$eval('#fGroup', el => el.classList.contains('active'));
    assert(afterSecond === initialActive, 'Group button should return to initial state after second click');
  });

  // Test: Clicking a packet row opens detail pane
  // SKIPPED: flaky test — see https://github.com/Kpa-clawbot/CoreScope/issues/257
  console.log('  ⏭️  Packets clicking row shows detail pane (SKIPPED — flaky)');
  /*await test('Packets clicking row shows detail pane', async () => {
    // Fresh navigation to avoid stale row references from previous test
    await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
    // Wait for table rows AND initial API data to settle
    await page.waitForSelector('table tbody tr[data-action]', { timeout: 15000 });
    await page.waitForLoadState('networkidle');
    const firstRow = await page.$('table tbody tr[data-action]');
    assert(firstRow, 'No clickable packet rows found');
    // Click the row and wait for the /packets/{hash} API response
    const [response] = await Promise.all([
      page.waitForResponse(resp => resp.url().includes('/packets/') && resp.status() === 200, { timeout: 15000 }),
      firstRow.click(),
    ]);
    assert(response, 'API response for packet detail not received');
    await page.waitForFunction(() => {
      const panel = document.getElementById('pktRight');
      return panel && !panel.classList.contains('empty');
    }, { timeout: 15000 });
    const panelVisible = await page.$eval('#pktRight', el => !el.classList.contains('empty'));
    assert(panelVisible, 'Detail pane should open after clicking a row');
    const content = await page.$eval('#pktRight', el => el.textContent.trim());
    assert(content.length > 0, 'Detail pane should have content');
  });

  // Test: Packet detail pane dismiss button (Issue #125)
  await test('Packet detail pane closes on ✕ click', async () => {
    // Ensure we're on packets page with detail pane open
    const pktRight = await page.$('#pktRight');
    if (!pktRight) {
      await page.goto(`${BASE}/#/packets`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('table tbody tr[data-action]', { timeout: 15000 });
      await page.waitForLoadState('networkidle');
    }
    const panelOpen = await page.$eval('#pktRight', el => !el.classList.contains('empty'));
    if (!panelOpen) {
      const firstRow = await page.$('table tbody tr[data-action]');
      if (!firstRow) { console.log('    ⏭️  Skipped (no clickable rows)'); return; }
      await Promise.all([
        page.waitForResponse(resp => resp.url().includes('/packets/') && resp.status() === 200, { timeout: 15000 }),
        firstRow.click(),
      ]);
      await page.waitForFunction(() => {
        const panel = document.getElementById('pktRight');
        return panel && !panel.classList.contains('empty');
      }, { timeout: 15000 });
    }
    const closeBtn = await page.$('#pktRight .panel-close-btn');
    assert(closeBtn, 'Close button (✕) not found in detail pane');
    await closeBtn.click();
    await page.waitForFunction(() => {
      const panel = document.getElementById('pktRight');
      return panel && panel.classList.contains('empty');
    }, { timeout: 3000 });
    const panelHidden = await page.$eval('#pktRight', el => el.classList.contains('empty'));
    assert(panelHidden, 'Detail pane should be hidden after clicking ✕');
  });*/
  console.log('  ⏭️  Packet detail pane closes on ✕ click (SKIPPED — depends on flaky test above)');

  // Test: GRP_TXT packet detail shows Channel Hash (#123)
  await test('GRP_TXT packet detail shows Channel Hash', async () => {
    // Find an undecrypted GRP_TXT packet via API (only these show Channel Hash)
    const hash = await page.evaluate(async () => {
      try {
        const res = await fetch('/api/packets?limit=500');
        const data = await res.json();
        for (const p of (data.packets || [])) {
          try {
            const d = JSON.parse(p.decoded_json || '{}');
            if (d.type === 'GRP_TXT' && !d.text && d.channelHash != null) return p.hash;
          } catch {}
        }
      } catch {}
      return null;
    });
    if (!hash) { console.log('    ⏭️  Skipped (no undecrypted GRP_TXT packets found)'); return; }
    await page.goto(`${BASE}/#/packets/${hash}`, { waitUntil: 'domcontentloaded' });
    // Wait for detail to render with actual content (not "Loading…")
    await page.waitForFunction(() => {
      const panel = document.getElementById('pktRight');
      if (!panel || panel.classList.contains('empty')) return false;
      const text = panel.textContent;
      return text.length > 50 && !text.includes('Loading');
    }, { timeout: 8000 });
    const detailHtml = await page.$eval('#pktRight', el => el.innerHTML);
    const hasChannelHash = detailHtml.includes('Channel Hash') || detailHtml.includes('Ch 0x');
    assert(hasChannelHash, 'Undecrypted GRP_TXT detail should show "Channel Hash"');
  });

  await test('#1530 copy-link-btn color differs from accent', async () => {
    const hash = await page.evaluate(async () => (await (await fetch('/api/packets?limit=1')).json()).packets?.[0]?.hash);
    if (!hash) return console.log('    ⏭️  Skipped (no packets)');
    await page.goto(`${BASE}/#/packets/${hash}`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.copy-link-btn', { timeout: 8000 });
    const diff = await page.evaluate(() => window.getComputedStyle(document.querySelector('.copy-link-btn')).color !== window.getComputedStyle(document.documentElement).getPropertyValue('--accent').trim());
    assert(diff, 'copy-link-btn color should not match --accent');
  });

  // --- Group: Analytics page (test 8 + sub-tabs) ---

  // Test 8: Analytics page loads with overview
  await test('Analytics page loads', async () => {
    await page.goto(`${BASE}/#/analytics`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#analyticsTabs');
    const tabs = await page.$$('#analyticsTabs .tab-btn');
    assert(tabs.length >= 10, `Expected >=10 analytics tabs, got ${tabs.length}`);
    // Overview tab should be active by default and show stat cards
    await page.waitForSelector('#analyticsContent .stat-card', { timeout: 8000 });
    const cards = await page.$$('#analyticsContent .stat-card');
    assert(cards.length >= 3, `Expected >=3 overview stat cards, got ${cards.length}`);
  });

  // Test 8b (#842): time-window picker triggers requests with ?window=… param.
  // #2041: exercise the overview's actual API-to-renderer path at both sizes.
  await test('Relay airtime chart splits adverts without hiding zero-relay rows', async () => {
    const chartPage = await context.newPage();
    try {
      await chartPage.route('**/api/analytics/relay-airtime-share*', route => route.fulfill({
        json: { total_count: 5, total_score: 300, rows: [
          { payload_type: 'ADVERT', type: 4, advert_kind: 'flood', count: 1, count_pct: 20, score: 100, airtime_pct: 33.333 },
          { payload_type: 'ADVERT', type: 4, advert_kind: 'other', count: 1, count_pct: 20, score: 100, airtime_pct: 33.333 },
          { payload_type: 'ADVERT', type: 4, advert_kind: 'zero_hop', count: 1, count_pct: 20, score: 0, airtime_pct: 0 },
          { payload_type: 'ADVERT', type: 4, advert_kind: 'mixed', count: 1, count_pct: 20, score: 100, airtime_pct: 33.333 },
          { payload_type: 'ACK', type: 3, count: 1, count_pct: 20, score: 0, airtime_pct: 0 },
        ] },
      }));
      for (const width of [1280, 320]) {
        await chartPage.setViewportSize({ width, height: 900 });
        await chartPage.goto(BASE + '/#/analytics');
        await chartPage.reload({ waitUntil: 'domcontentloaded' });
        await chartPage.waitForSelector('.dumbbell-row');
        const labels = await chartPage.locator('.dumbbell-label').allTextContents();
        assert(JSON.stringify(labels) === JSON.stringify(['Flood adverts', 'Other adverts', 'Direct adverts (empty path)', 'Mixed adverts', 'ACK']), 'advert chart labels: ' + labels.join(', '));
        assert((await chartPage.locator('.dumbbell-evidence-note').textContent()).includes('older overwritten observations cannot be recovered'), 'known-evidence caveat is visible');
        const zero = chartPage.locator('.dumbbell-row').filter({ hasText: 'Direct adverts (empty path)' });
        assert((await zero.textContent()).includes('air 0.0%'), 'zero-relay advert row must remain visible');
        assert((await zero.getAttribute('title')).includes('Count: 1 (20.00%)'), 'tooltip retains count');
        // A theme refresh can replace the chart. Find and measure it in the same browser task.
        const measurement = await chartPage.waitForFunction(expectedRows => {
          const chart = document.querySelector('#analyticsContent .dumbbell-chart');
          if (!chart) return false;
          const rows = [...chart.querySelectorAll('.dumbbell-row')];
          const box = chart.getBoundingClientRect();
          if (rows.length !== expectedRows || !box.width || !box.height) return false;
          const axisLabels = [...chart.querySelectorAll('.dumbbell-axis span')];
          const expectedAxis = ['0%', '50%', '100%'];
          return {
            axisFits: axisLabels.length === expectedAxis.length && axisLabels.every((label, i) => {
              const bounds = label.getBoundingClientRect();
              return label.textContent.trim() === expectedAxis[i] && bounds.width > 0 && bounds.height > 0 &&
                (i === 0 || axisLabels[i - 1].getBoundingClientRect().right <= bounds.left);
            }),
            overflow: chart.scrollWidth > chart.clientWidth + 1,
            outside: box.left < -1 || box.right > window.innerWidth + 1,
            rowsFit: rows.every(row => {
              const label = row.querySelector('.dumbbell-label').getBoundingClientRect();
              const track = row.querySelector('.dumbbell-track').getBoundingClientRect();
              const values = row.querySelector('.dumbbell-values').getBoundingClientRect();
              return label.right <= track.left && track.width >= 20 && track.right <= values.left && values.right <= box.right + 1;
            }),
          };
        }, labels.length, { timeout: 5000 });
        const layout = await measurement.jsonValue();
        assert(!layout.overflow && !layout.outside && layout.rowsFit && layout.axisFits, `relay chart layout at ${width}px: ${JSON.stringify(layout)}`);
      }
    } finally { await chartPage.close(); }
  });

  await test('Relay airtime zero-activity state does not infer direct routing', async () => {
    const chartPage = await context.newPage();
    try {
      await chartPage.route('**/api/analytics/relay-airtime-share*', route => route.fulfill({
        json: { total_count: 1, total_score: 0, rows: [
          { payload_type: 'ADVERT', type: 4, advert_kind: 'flood', count: 1, count_pct: 100, score: 0, airtime_pct: 0 },
        ] },
      }));
      await chartPage.goto(BASE + '/#/analytics');
      await chartPage.waitForFunction(() => document.body.textContent.includes('No relay activity observed'));
      assert(!(await chartPage.locator('body').textContent()).includes('all packets direct'), 'no resolved relays does not imply direct packets');
    } finally { await chartPage.close(); }
  });
  await test('Analytics time-window picker refetches with window param', async () => {
    // Picker must be rendered.
    await page.waitForSelector('#analyticsTimeWindow', { timeout: 5000 });
    const opts = await page.$$eval('#analyticsTimeWindow option', els => els.map(e => e.value));
    assert(opts.includes('24h'), `picker must offer 24h, got ${JSON.stringify(opts)}`);

    // Capture all analytics requests fired after we change the picker.
    const seen = [];
    const onReq = r => {
      const u = r.url();
      if (/\/api\/analytics\/(rf|topology|channels|hash-sizes|hash-collisions)(\?|$)/.test(u)) {
        seen.push(u);
      }
    };
    page.on('request', onReq);
    const reqPromise = page.waitForRequest(
      r => /\/api\/analytics\/rf(\?|$)/.test(r.url()),
      { timeout: 8000 }
    );
    await page.selectOption('#analyticsTimeWindow', '24h');
    const req = await reqPromise;
    assert(
      /[?&]window=24h(&|$)/.test(req.url()),
      `analytics/rf request should carry window=24h, got ${req.url()}`
    );
    // Drain the rest of the parallel fetches.
    await page.waitForTimeout(500);
    page.off('request', onReq);

    // Window reaches rf/topology/channels and hash-sizes (its packet counts,
    // #2731), not hash-collisions, which is about node identity.
    const winFor = pat => seen.filter(u => pat.test(u)).some(u => /[?&]window=24h(&|$)/.test(u));
    const noWinFor = pat => seen.filter(u => pat.test(u)).every(u => !/[?&]window=/.test(u));
    assert(winFor(/\/api\/analytics\/rf/), `expected window=24h on rf, saw: ${seen.join(', ')}`);
    assert(winFor(/\/api\/analytics\/topology/), `expected window=24h on topology, saw: ${seen.join(', ')}`);
    assert(winFor(/\/api\/analytics\/channels/), `expected window=24h on channels, saw: ${seen.join(', ')}`);
    assert(winFor(/\/api\/analytics\/hash-sizes/), `expected window=24h on hash-sizes, saw: ${seen.join(', ')}`);
    assert(noWinFor(/\/api\/analytics\/hash-collisions/), `hash-collisions must NOT carry window param, saw: ${seen.join(', ')}`);
  });

  // Analytics sub-tab tests
  await test('Analytics RF tab renders content', async () => {
    await page.click('[data-tab="rf"]');
    await page.waitForSelector('#analyticsContent .analytics-table, #analyticsContent svg', { timeout: 8000 });
    const hasTables = await page.$$eval('#analyticsContent .analytics-table', els => els.length);
    const hasSvg = await page.$$eval('#analyticsContent svg', els => els.length);
    assert(hasTables > 0 || hasSvg > 0, 'RF tab should render tables or SVG charts');
  });

  await test('Analytics Topology tab renders content', async () => {
    await page.click('[data-tab="topology"]');
    await page.waitForFunction(() => {
      const c = document.getElementById('analyticsContent');
      return c && (c.querySelector('.repeater-list') || c.querySelector('.analytics-card') || c.querySelector('.reach-rings'));
    }, { timeout: 8000 });
    const hasContent = await page.$$eval('#analyticsContent .analytics-card, #analyticsContent .repeater-list', els => els.length);
    assert(hasContent > 0, 'Topology tab should render cards or repeater list');
  });

  await test('Analytics Channels tab renders content', async () => {
    await page.click('[data-tab="channels"]');
    await page.waitForFunction(() => {
      const c = document.getElementById('analyticsContent');
      return c && c.textContent.trim().length > 10;
    }, { timeout: 8000 });
    const content = await page.$eval('#analyticsContent', el => el.textContent.trim());
    assert(content.length > 10, 'Channels tab should render content');
  });

  await test('Analytics Hash Stats tab renders content', async () => {
    await page.click('[data-tab="hashsizes"]');
    await page.waitForSelector('#analyticsContent .hash-bar-row, #analyticsContent .analytics-table', { timeout: 8000 });
    const content = await page.$eval('#analyticsContent', el => el.textContent.trim());
    assert(content.length > 10, 'Hash Stats tab should render content');
  });

  await test('Analytics Hash Issues tab renders content', async () => {
    await page.click('[data-tab="collisions"]');
    await page.waitForFunction(() => {
      const c = document.getElementById('analyticsContent');
      return c && (c.querySelector('#hashMatrix') || c.querySelector('#inconsistentHashSection') || c.textContent.trim().length > 20);
    }, { timeout: 8000 });
    const hasContent = await page.$('#analyticsContent #hashMatrix, #analyticsContent #inconsistentHashSection');
    const text = await page.$eval('#analyticsContent', el => el.textContent.trim());
    assert(hasContent || text.length > 20, 'Hash Issues tab should render content');
  });

  await test('Route Patterns opens one detail per row click after repeated renders (#2465)', async () => {
    const tab = page.locator('#analyticsTabs [data-tab="subpaths"]');
    const rows = page.locator('#subpathList tr[data-hops]:visible');
    for (let i = 0; i < 2; i++) {
      await tab.click();
      await rows.first().waitFor();
    }
    await page.click('#analyticsTabs [data-tab="hashsizes"]');
    await page.locator('#subpathList').waitFor({ state: 'detached' });
    await tab.click();
    await rows.first().waitFor();

    // Count calls before api() combines in-flight requests for the same route.
    const probe = await page.evaluateHandle(() => {
      const get = window.api;
      let calls = 0;
      window.api = (path, options) => {
        if (path.startsWith('/analytics/subpath-detail?')) calls++;
        return get(path, options);
      };
      return { count: () => calls, restore: () => { window.api = get; } };
    });
    try {
      for (const index of [0, 1]) {
        const row = rows.nth(index);
        const hops = await row.getAttribute('data-hops');
        await row.locator('.hop-prefix').click();
        await page.waitForFunction(
          expected => document.querySelector('#subpathDetail .subpath-meta .hop-prefix')?.textContent === expected,
          hops.split(',').join(' → '));
        const selected = page.locator('#subpathList tr.subpath-selected');
        assert(await selected.count() === 1 && await row.evaluate(tr => tr.classList.contains('subpath-selected')),
          'only the clicked route is selected');
        const calls = await probe.evaluate(p => p.count());
        assert(calls === index + 1, `expected one detail load per click, got ${calls} loads after click ${index + 1}`);
      }
    } finally {
      await probe.evaluate(p => p.restore());
      await probe.dispose();
    }
  });

  await test('Analytics Route Patterns tab renders content', async () => {
    await page.click('[data-tab="subpaths"]');
    await page.waitForFunction(() => {
      const c = document.getElementById('analyticsContent');
      return c && (c.querySelector('.subpath-layout') || c.textContent.trim().length > 20);
    }, { timeout: 8000 });
    const content = await page.$eval('#analyticsContent', el => el.textContent.trim());
    assert(content.length > 10, 'Route Patterns tab should render content');
  });

  await test('Analytics Distance tab renders content', async () => {
    await page.click('[data-tab="distance"]');
    await page.waitForFunction(() => {
      const c = document.getElementById('analyticsContent');
      return c && (c.querySelector('.stat-card') || c.querySelector('.data-table') || c.textContent.trim().length > 20);
    }, { timeout: 8000 });
    const content = await page.$eval('#analyticsContent', el => el.textContent.trim());
    assert(content.length > 10, 'Distance tab should render content');
  });

  await test('Analytics Neighbor Graph tab renders canvas and stats', async () => {
    await page.click('[data-tab="neighbor-graph"]');
    await page.waitForSelector('#ngCanvas', { timeout: 8000 });
    const hasCanvas = await page.$('#ngCanvas');
    assert(hasCanvas, 'Neighbor Graph tab should have a canvas element');
    // Stats are populated after the async API call — wait for at least one card before counting
    await page.waitForSelector('#ngStats .stat-card', { timeout: 8000 });
    const hasStats = await page.$$eval('#ngStats .stat-card', els => els.length);
    assert(hasStats >= 3, `Neighbor Graph stats should have >=3 cards, got ${hasStats}`);
    // Verify filters exist
    const hasSlider = await page.$('#ngMinScore');
    assert(hasSlider, 'Should have min score slider');
    const hasConfidence = await page.$('#ngConfidence');
    assert(hasConfidence, 'Should have confidence filter');
  });

  await test('Analytics Neighbor Graph filter changes update stats', async () => {
    // Capture edge count before filter
    const edgesBefore = await page.$eval('#ngStats', el => {
      const cards = el.querySelectorAll('.stat-card');
      for (const c of cards) {
        if (c.textContent.toLowerCase().includes('edge')) {
          const m = c.textContent.match(/\d+/);
          if (m) return parseInt(m[0], 10);
        }
      }
      return -1;
    });
    // Set min score slider to high value to reduce edges
    await page.$eval('#ngMinScore', el => { el.value = 90; el.dispatchEvent(new Event('input')); });
    await page.waitForTimeout(300);
    const edgesAfter = await page.$eval('#ngStats', el => {
      const cards = el.querySelectorAll('.stat-card');
      for (const c of cards) {
        if (c.textContent.toLowerCase().includes('edge')) {
          const m = c.textContent.match(/\d+/);
          if (m) return parseInt(m[0], 10);
        }
      }
      return -1;
    });
    assert(edgesBefore >= 0, 'Should find edge count in stats before filter');
    assert(edgesAfter >= 0, 'Should find edge count in stats after filter');
    assert(edgesAfter <= edgesBefore, `Raising min score should reduce (or keep) edge count: ${edgesBefore} → ${edgesAfter}`);
    // Reset slider
    await page.$eval('#ngMinScore', el => { el.value = 0; el.dispatchEvent(new Event('input')); });
    await page.waitForTimeout(200);
  });

  // --- Group: Compare page ---

  await test('Compare page loads with observer dropdowns', async () => {
    await page.goto(`${BASE}/#/compare`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => {
      const selA = document.getElementById('compareObsA');
      return selA && selA.options.length > 1;
    }, { timeout: 10000 });
    const optionsA = await page.$$eval('#compareObsA option', opts => opts.length);
    const optionsB = await page.$$eval('#compareObsB option', opts => opts.length);
    assert(optionsA > 1, `Observer A dropdown should have options, got ${optionsA}`);
    assert(optionsB > 1, `Observer B dropdown should have options, got ${optionsB}`);
  });

  await test('Compare page runs comparison', async () => {
    const options = await page.$$eval('#compareObsA option', opts =>
      opts.filter(o => o.value).map(o => o.value)
    );
    assert(options.length >= 2, `Need >=2 observers, got ${options.length}`);
    await page.selectOption('#compareObsA', options[0]);
    await page.selectOption('#compareObsB', options[1]);
    // #1646 — comparison auto-runs once both observers are chosen; the
    // legacy explicit Compare button has been removed entirely. The
    // picker collapses (.is-collapsed) once the run kicks off.
    await page.waitForFunction(() => {
      const c = document.getElementById('compareContent');
      return c && c.textContent.trim().length > 20;
    }, { timeout: 15000 });
    const hasResults = await page.$eval('#compareContent', el => el.textContent.trim().length > 0);
    assert(hasResults, 'Comparison should produce results');
    // And the picker should have collapsed (.is-collapsed class).
    const collapsed = await page.$eval('#compareControls', el => el.classList.contains('is-collapsed'));
    assert(collapsed, 'Picker should collapse once both observers chosen (.is-collapsed missing)');
    // The legacy Compare button must NOT exist in the DOM (#1646).
    const btnExists = await page.$('#compareBtn');
    assert(btnExists === null, 'Legacy #compareBtn must be removed — auto-run replaces it');
  });

  // Test: Compare results show shared/unique breakdown (#129)
  await test('Compare results show shared/unique cards', async () => {
    // Results should be visible from previous test.
    // Redesign (#1644) replaced the 3-card layout with a proportional strip
    // (shared-axis small-multiples): two side segments (A-only / B-only)
    // flanking a middle segment (shared).
    const stripMid = await page.$('.compare-strip-mid');
    assert(stripMid, 'Should have "shared" strip middle (.compare-strip-mid)');
    const sides = await page.$$('.compare-strip-side');
    assert(sides.length >= 2, `Should have >=2 side strips (A-only + B-only), got ${sides.length}`);
    // All three cells now lead with a percentage (#1646 Tufte): two
    // .compare-strip-side-pct on the sides + one .compare-strip-mid-pct
    // in the middle. The raw shared count still hangs underneath.
    const sidePcts = await page.$$eval('.compare-strip-side-pct', els => els.map(e => e.textContent.trim()));
    const midPct = await page.$eval('.compare-strip-mid-pct', el => el.textContent.trim());
    assert(sidePcts.length >= 2, `Expected >=2 side pct cells, got ${sidePcts.length}`);
    assert(/\d+%/.test(midPct), `Mid pct should look like a percentage, got "${midPct}"`);
    sidePcts.concat([midPct]).forEach((c, i) => {
      assert(/\d+\s*%/.test(c), `Pct ${i} should contain a % value but got "${c}"`);
    });
    // The raw shared count exists and is purely numeric (no embedded label).
    const midCount = await page.$eval('.compare-strip-mid-count', el => el.textContent.trim());
    assert(/^[\d,]+$/.test(midCount), `Shared count should be a bare number, got "${midCount}"`);
    // Verify tab buttons exist for both/onlyA/onlyB
    const tabs = await page.$$eval('[data-cview]', els => els.map(e => e.getAttribute('data-cview')));
    assert(tabs.includes('both'), 'Should have "both" tab');
    assert(tabs.includes('onlyA'), 'Should have "onlyA" tab');
    assert(tabs.includes('onlyB'), 'Should have "onlyB" tab');
  });

  // Test: Compare "both" tab shows table with shared packets
  await test('Compare both tab shows shared packets table', async () => {
    const bothTab = await page.$('[data-cview="both"]');
    assert(bothTab, '"both" tab button not found');
    await bothTab.click();
    // Table renders inside #compareDetail (not #compareContent)
    await page.waitForFunction(() => {
      const d = document.getElementById('compareDetail');
      return d && (d.querySelector('.compare-table') || d.textContent.trim().length > 5);
    }, { timeout: 5000 });
    const table = await page.$('#compareDetail .compare-table');
    if (table) {
      // Verify table has expected columns (Hash, Time, Type)
      const headers = await page.$$eval('#compareDetail .compare-table th', els => els.map(e => e.textContent.trim()));
      assert(headers.some(h => h.includes('Hash') || h.includes('hash')), 'Table should have Hash column');
      assert(headers.some(h => h.includes('Type') || h.includes('type')), 'Table should have Type column');
    } else {
      // No shared packets — should show "No packets" message
      const text = await page.$eval('#compareDetail', el => el.textContent.trim());
      assert(text.includes('No packets') || text.length > 0, 'Should show message or table');
    }
  });

  // --- Group: Live page ---

  // Test (issue #1046): Activating the Live nav link MUST NOT cause the
  // "🔴 Live" label to wrap onto two lines, which makes the whole top
  // nav bar grow taller and "hop". The label has to stay on one line in
  // every state, and the nav bar height must be identical with/without
  // the .active class.
  await test('Live nav-link does not wrap or change nav height when active (#1046)', async () => {
    // Use the exact viewport width from the issue screenshots.
    await page.setViewportSize({ width: 1115, height: 800 });
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('a.nav-link[data-route="live"]');

    const measure = await page.evaluate(() => {
      const link = document.querySelector('a.nav-link[data-route="live"]');
      const nav  = document.querySelector('.top-nav');
      const ws   = getComputedStyle(link).whiteSpace;
      // Force inactive state.
      const wasActive = link.classList.contains('active');
      link.classList.remove('active');
      const inactive = {
        navH:  nav.getBoundingClientRect().height,
        lines: link.getClientRects().length,
      };
      // Force active state.
      link.classList.add('active');
      const active = {
        navH:  nav.getBoundingClientRect().height,
        lines: link.getClientRects().length,
      };
      // Restore.
      link.classList.toggle('active', wasActive);
      return { ws, inactive, active };
    });

    assert(
      ['nowrap', 'pre', 'pre-wrap'].includes(measure.ws),
      `Live nav-link must not wrap; computed white-space=${measure.ws}`,
    );
    assert(
      measure.inactive.lines === 1,
      `Live nav-link must render on one line when inactive (got ${measure.inactive.lines})`,
    );
    assert(
      measure.active.lines === 1,
      `Live nav-link must render on one line when active (got ${measure.active.lines})`,
    );
    assert(
      measure.active.navH === measure.inactive.navH,
      `Top nav height must not change when Live becomes active (inactive=${measure.inactive.navH}, active=${measure.active.navH})`,
    );
  });

  // Test: Live page loads with map and stats
  await test('Live page loads with map and stats', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveMap');
    // Verify key page elements exist
    const hasMap = await page.$('#liveMap');
    assert(hasMap, 'Live page should have map element');
    const hasHeader = await page.$('#liveHeader, .live-header');
    assert(hasHeader, 'Live page should have header');
    // Check stats elements exist
    const pktCount = await page.$('#livePktCount');
    assert(pktCount, 'Live page should have packet count element');
    const nodeCount = await page.$('#liveNodeCount');
    assert(nodeCount, 'Live page should have node count element');
  });

  // Test: Live page WebSocket connects
  await test('Live page WebSocket connects', async () => {
    // Check for live beacon indicator (shows page is in live mode)
    const hasBeacon = await page.$('.live-beacon');
    assert(hasBeacon, 'Live page should have beacon indicator');
    // Check VCR mode indicator shows LIVE
    const vcrMode = await page.$('#vcrMode, #vcrLcdMode');
    assert(vcrMode, 'Live page should have VCR mode indicator');
    // Verify WebSocket is connected by checking for the ws object
    const wsConnected = await page.evaluate(() => {
      // The live page creates a WebSocket - check if it exists
      // Look for any WebSocket instances or connection indicators
      const beacon = document.querySelector('.live-beacon');
      const vcrDot = document.querySelector('.vcr-live-dot');
      return !!(beacon || vcrDot);
    });
    assert(wsConnected, 'WebSocket connection indicators should be present');
  });


  // Issue #1207: Live Feed panel (bottom-left) must NOT render as orphan
  // chrome (only header buttons ✕ + ◫) when there are no feed items yet.
  // Either content (live-feed-item) renders, or an explicit empty-state
  // placeholder with the "Waiting for packets…" copy fills the panel-content
  // body. The bug is the panel showing its header chrome with an empty body
  // on first paint / cold load.
  await test('#1207 Live Feed panel never renders as empty chrome', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveFeed', { timeout: 10000 });
    // Force the empty state: clear any feed items that may have arrived,
    // then verify the placeholder copy is rendered in the panel body.
    const state = await page.evaluate(() => {
      const feed = document.getElementById('liveFeed');
      if (!feed) return { found: false };
      const content = feed.querySelector('.panel-content');
      if (!content) return { found: true, hasContent: false };
      // Wipe item children to simulate first-paint / no-traffic state.
      content.querySelectorAll('.live-feed-item').forEach((el) => el.remove());
      const visibleText = (content.innerText || '').trim();
      return {
        found: true,
        hasContent: true,
        feedHidden: feed.classList.contains('hidden'),
        visibleText,
      };
    });
    assert(state.found, '#liveFeed should be present on Live page');
    assert(state.hasContent, '#liveFeed must have a .panel-content body');
    if (state.feedHidden) return; // user hid the feed → header chrome gone too
    // Pin to the actual placeholder copy — a non-empty div with no recognisable
    // text would still be orphan chrome.
    assert(
      /Waiting for packets/i.test(state.visibleText),
      `#1207: Live Feed body must contain placeholder copy "Waiting for packets…". ` +
        `Got: ${JSON.stringify(state.visibleText)}`,
    );
  });

  // Issue #1207 (kent #2): the eviction loop in addFeedItem must use
  // querySelectorAll('.live-feed-item').length, NOT feed.children.length —
  // otherwise the placeholder div counts as a "child" and gets trimmed
  // (or items are under-evicted) once the feed is full. Fill the feed with
  // synthetic items, run the eviction guard, then strip items back to zero
  // and assert the placeholder survives.
  await test('#1207 eviction loop never trims the empty-state placeholder', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveFeed .panel-content', { timeout: 10000 });
    // Drive the REAL production addFeedItem (exposed as window._liveAddFeedItem)
    // 30 times so the production eviction guard inside addFeedItem fires past
    // the cap of 25. If production reverts to feed.children.length, the
    // placeholder counts as a child and either under-evicts (26 items) or
    // gets trimmed itself — both observable failures below.
    const result = await page.evaluate(() => {
      if (typeof window._liveAddFeedItem !== 'function') {
        return { ok: false, reason: 'window._liveAddFeedItem not exposed (test seam missing)' };
      }
      const feed = document.querySelector('#liveFeed .panel-content');
      if (!feed) return { ok: false, reason: 'no .panel-content' };
      // Clean slate: remove any pre-existing items the page may have rendered.
      feed.querySelectorAll('.live-feed-item').forEach((el) => el.remove());
      // Re-add placeholder if a prior packet wiped it.
      if (!feed.querySelector('.live-feed-empty')) {
        const ph = document.createElement('div');
        ph.className = 'live-feed-empty';
        ph.setAttribute('aria-hidden', 'true');
        ph.textContent = 'Waiting for packets…';
        feed.appendChild(ph);
      }
      const placeholderBefore = !!feed.querySelector('.live-feed-empty');

      // Fire 30 distinct packets through PRODUCTION addFeedItem.
      // Unique hashes prevent dedup; minimal pkt shape mirrors what
      // renderPacketTree passes through.
      for (let i = 0; i < 30; i++) {
        const hash = 'evict-test-' + i.toString(16).padStart(8, '0');
        const pkt = {
          hash,
          _ts: Date.now() + i,
          route_type: 0,
          observation_count: 1,
          decoded: { header: { payloadTypeName: 'TXT_MSG' }, payload: { text: 'evict-' + i }, path: { hops: [] } },
        };
        window._liveAddFeedItem('💬', 'TXT_MSG', { text: 'evict-' + i }, [], '#888', pkt);
      }
      const itemsAfterEvict = feed.querySelectorAll('.live-feed-item').length;
      const placeholderAfterEvict = !!feed.querySelector('.live-feed-empty');
      const childrenAfterEvict = feed.children.length;
      return {
        ok: true,
        placeholderBefore,
        itemsAfterEvict,
        placeholderAfterEvict,
        childrenAfterEvict,
      };
    });
    assert(result.ok, `setup failed: ${result.reason || ''}`);
    assert(result.placeholderBefore, 'placeholder must be present before firing packets');
    // The production guard `while (feed.querySelectorAll('.live-feed-item').length > 25)`
    // MUST cap items at exactly 25. A buggy `feed.children.length` form caps at 25
    // total children (24 items + 1 placeholder) → itemsAfterEvict === 24 → fails here.
    assert(
      result.itemsAfterEvict === 25,
      `eviction guard must cap at 25 .live-feed-item (got ${result.itemsAfterEvict}). ` +
        `If 24: production is using feed.children.length (placeholder counted as child).`,
    );
    // And the placeholder must SURVIVE the eviction loop. A buggy form that
    // does removeChild on the last child would yank the placeholder once it's
    // appended last.
    assert(
      result.placeholderAfterEvict,
      'eviction must NOT remove .live-feed-empty placeholder',
    );
    // Total children == 25 items + 1 placeholder.
    assert(
      result.childrenAfterEvict === 26,
      `feed.children.length should be 26 (25 items + 1 placeholder), got ${result.childrenAfterEvict}`,
    );
  });

  // Issue #1207 (kent #3): CSS rule
  //   .live-feed .panel-content:has(.live-feed-item) .live-feed-empty { display: none }
  // must hide the placeholder when at least one item is present. Inject an
  // item and assert getComputedStyle(empty).display === 'none'.
  await test('#1207 :has() rule hides placeholder when items present', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveFeed .panel-content', { timeout: 10000 });
    const result = await page.evaluate(() => {
      const feed = document.querySelector('#liveFeed .panel-content');
      if (!feed) return { ok: false, reason: 'no .panel-content' };
      // Strip any pre-existing items to isolate the test.
      feed.querySelectorAll('.live-feed-item').forEach((el) => el.remove());
      // Ensure placeholder exists.
      if (!feed.querySelector('.live-feed-empty')) {
        const ph = document.createElement('div');
        ph.className = 'live-feed-empty';
        ph.textContent = 'Waiting for packets…';
        feed.appendChild(ph);
      }
      const ph = feed.querySelector('.live-feed-empty');
      const displayBefore = getComputedStyle(ph).display;
      // Inject a real .live-feed-item child of .panel-content (sibling of ph).
      const item = document.createElement('div');
      item.className = 'live-feed-item';
      item.textContent = 'injected';
      feed.prepend(item);
      const displayAfter = getComputedStyle(ph).display;
      return { ok: true, displayBefore, displayAfter };
    });
    assert(result.ok, `setup failed: ${result.reason || ''}`);
    assert(
      result.displayBefore !== 'none',
      `placeholder must be visible with no items (got display=${result.displayBefore})`,
    );
    assert(
      result.displayAfter === 'none',
      `:has(.live-feed-item) rule must hide placeholder (got display=${result.displayAfter})`,
    );
  });

  // Issue #1207 (kent #4): rebuildFeedList() must re-add the empty-state
  // placeholder when it was previously removed. Without this, a sequence of
  // (live packets render → user navigates / state rebuilds → placeholder gone)
  // leaves the panel as orphan chrome. Drive the REAL production
  // rebuildFeedList (via window._liveRebuildFeedList) AFTER explicitly
  // removing the placeholder; assert it comes back.
  await test('#1207 rebuildFeedList re-adds placeholder when missing', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveFeed .panel-content', { timeout: 10000 });
    const result = await page.evaluate(() => {
      if (typeof window._liveRebuildFeedList !== 'function') {
        return { ok: false, reason: 'window._liveRebuildFeedList not exposed (test seam missing)' };
      }
      const feed = document.querySelector('#liveFeed .panel-content');
      if (!feed) return { ok: false, reason: 'no .panel-content' };
      // Simulate: ingest wiped the placeholder out (e.g. innerHTML replace,
      // or a future code path that forgot to preserve it).
      feed.querySelectorAll('.live-feed-empty').forEach((el) => el.remove());
      feed.querySelectorAll('.live-feed-item').forEach((el) => el.remove());
      const placeholderBefore = !!feed.querySelector('.live-feed-empty');
      // Call production rebuild.
      window._liveRebuildFeedList();
      const placeholderAfter = feed.querySelector('.live-feed-empty');
      return {
        ok: true,
        placeholderBefore,
        placeholderPresent: !!placeholderAfter,
        placeholderText: placeholderAfter ? (placeholderAfter.textContent || '').trim() : '',
        ariaHidden: placeholderAfter ? placeholderAfter.getAttribute('aria-hidden') : null,
      };
    });
    assert(result.ok, `setup failed: ${result.reason || ''}`);
    assert(
      result.placeholderBefore === false,
      'precondition: placeholder must be removed before rebuildFeedList()',
    );
    assert(
      result.placeholderPresent,
      'rebuildFeedList MUST re-add .live-feed-empty placeholder when missing',
    );
    assert(
      /Waiting for packets/i.test(result.placeholderText),
      `re-added placeholder copy must match. Got: ${JSON.stringify(result.placeholderText)}`,
    );
    assert(
      result.ariaHidden === 'true',
      `re-added placeholder must have aria-hidden="true" (got ${JSON.stringify(result.ariaHidden)})`,
    );
  });

  // Test 11: Live page heat checkbox disabled by matrix/ghosts mode
  await test('Live heat disabled when ghosts mode active', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    // Wait for live init to complete (Leaflet tiles load after map creation + loadNodes)
    await page.waitForSelector('.leaflet-tile-loaded', { timeout: 15000 });
    await page.waitForSelector('#liveHeatToggle');
    // Enable matrix mode if not already
    const matrixEl = await page.$('#liveMatrixToggle');
    if (matrixEl) {
      await page.evaluate(() => {
        const mt = document.getElementById('liveMatrixToggle');
        if (mt && !mt.checked) mt.click();
      });
      await page.waitForFunction(() => {
        const heat = document.getElementById('liveHeatToggle');
        return heat && heat.disabled;
      });
      const heatDisabled = await page.$eval('#liveHeatToggle', el => el.disabled);
      assert(heatDisabled, 'Heat should be disabled when ghosts/matrix is on');
      // Turn off matrix
      await page.evaluate(() => {
        const mt = document.getElementById('liveMatrixToggle');
        if (mt && mt.checked) mt.click();
      });
      await page.waitForFunction(() => {
        const heat = document.getElementById('liveHeatToggle');
        return heat && !heat.disabled;
      });
      const heatEnabled = await page.$eval('#liveHeatToggle', el => !el.disabled);
      assert(heatEnabled, 'Heat should be re-enabled when ghosts/matrix is off');
    }
  });

  // Test 12: Live page heat checkbox persists across reload (reuses live page)
  await test('Live heat checkbox persists in localStorage', async () => {
    await page.waitForSelector('#liveHeatToggle');
    // Clear state and set to 'false' so we can verify persistence after reload
    await page.evaluate(() => localStorage.setItem('meshcore-live-heatmap', 'false'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    // Wait for async init to read localStorage and uncheck the toggle
    await page.waitForFunction(() => {
      const el = document.getElementById('liveHeatToggle');
      return el && !el.checked;
    }, { timeout: 10000 });
    const afterReload = await page.$eval('#liveHeatToggle', el => el.checked);
    assert(!afterReload, 'Live heat checkbox should stay unchecked after reload');
    // Set to 'true' and verify that also persists
    await page.evaluate(() => localStorage.setItem('meshcore-live-heatmap', 'true'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => {
      const el = document.getElementById('liveHeatToggle');
      return el && el.checked;
    }, { timeout: 10000 });
    const afterReload2 = await page.$eval('#liveHeatToggle', el => el.checked);
    assert(afterReload2, 'Live heat checkbox should stay checked after reload');
    // Clean up
    await page.evaluate(() => localStorage.removeItem('meshcore-live-heatmap'));
  });

  // --- Group: No navigation needed (tests 14, 15) ---

  // Test 14: Live heatmap opacity stored in localStorage
  await test('Live heatmap opacity persists in localStorage', async () => {
    // Verify localStorage key works (no page load needed \u2014 reuse current page)
    await page.evaluate(() => localStorage.setItem('meshcore-live-heatmap-opacity', '0.6'));
    const opacity = await page.evaluate(() => localStorage.getItem('meshcore-live-heatmap-opacity'));
    assert(opacity === '0.6', `Live opacity should persist as "0.6" but got "${opacity}"`);
    await page.evaluate(() => localStorage.removeItem('meshcore-live-heatmap-opacity'));
  });

  // Test 15: Customizer has separate Map and Live opacity sliders
  await test('Customizer has separate map and live opacity sliders', async () => {
    // Verify by checking JS source \u2014 avoids heavy page reloads that crash ARM chromium
    const custJs = await page.evaluate(async () => {
      const res = await fetch('/customize.js?_=' + Date.now());
      return res.text();
    });
    assert(custJs.includes('custHeatOpacity'), 'customize.js should have map opacity slider (custHeatOpacity)');
    assert(custJs.includes('custLiveHeatOpacity'), 'customize.js should have live opacity slider (custLiveHeatOpacity)');
    assert(custJs.includes('meshcore-heatmap-opacity'), 'customize.js should use meshcore-heatmap-opacity key');
    assert(custJs.includes('meshcore-live-heatmap-opacity'), 'customize.js should use meshcore-live-heatmap-opacity key');
    // Verify labels are distinct
    assert(custJs.includes('Nodes Map') || custJs.includes('nodes map') || custJs.includes('\ud83d\uddfa'), 'Map slider should have map-related label');
    assert(custJs.includes('Live Map') || custJs.includes('live map') || custJs.includes('\ud83d\udce1'), 'Live slider should have live-related label');
  });

  // --- Group: Channels page ---

  await test('Channels page loads with channel list', async () => {
    await page.goto(`${BASE}/#/channels`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#chList', { timeout: 8000 });
    // Channels are fetched async — wait for items to render
    await page.waitForFunction(() => {
      const list = document.getElementById('chList');
      return list && list.querySelectorAll('.ch-item').length > 0;
    }, { timeout: 15000 });
    const items = await page.$$('#chList .ch-item');
    assert(items.length > 0, `Expected >=1 channel items, got ${items.length}`);
    // Verify channel items have names
    const names = await page.$$eval('#chList .ch-item-name', els => els.map(e => e.textContent.trim()));
    assert(names.length > 0, 'Channel items should have names');
    assert(names[0].length > 0, 'First channel name should not be empty');
  });

  await test('Channels clicking channel shows messages', async () => {
    await page.waitForFunction(() => {
      const list = document.getElementById('chList');
      return list && list.querySelectorAll('.ch-item').length > 0;
    }, { timeout: 10000 });
    const firstItem = await page.$('#chList .ch-item');
    assert(firstItem, 'No channel items to click');
    await firstItem.click();
    await page.waitForFunction(() => {
      const msgs = document.getElementById('chMessages');
      return msgs && msgs.children.length > 0;
    }, { timeout: 10000 });
    const msgCount = await page.$$eval('#chMessages > *', els => els.length);
    assert(msgCount > 0, `Expected messages after clicking channel, got ${msgCount}`);
    // Verify header updated with channel name
    const header = await page.$eval('#chHeader', el => el.textContent.trim());
    assert(header.length > 0, 'Channel header should show channel name');
  });

  // --- Group: Traces page ---

  await test('Traces page loads with search input', async () => {
    await page.goto(`${BASE}/#/traces`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#traceHashInput', { timeout: 8000 });
    const input = await page.$('#traceHashInput');
    assert(input, 'Trace hash input not found');
    const btn = await page.$('#traceBtn');
    assert(btn, 'Trace button not found');
  });

  await test('Traces search returns results for valid hash', async () => {
    // First get a real packet hash from the packets API
    const hash = await page.evaluate(async () => {
      const res = await fetch('/api/packets?limit=1');
      const data = await res.json();
      if (data.packets && data.packets.length > 0) return data.packets[0].hash;
      if (Array.isArray(data) && data.length > 0) return data[0].hash;
      return null;
    });
    if (!hash) { console.log('    ⏭️  Skipped (no packets available)'); return; }
    await page.fill('#traceHashInput', hash);
    await page.click('#traceBtn');
    await page.waitForFunction(() => {
      const r = document.getElementById('traceResults');
      return r && r.textContent.trim().length > 10;
    }, { timeout: 10000 });
    const content = await page.$eval('#traceResults', el => el.textContent.trim());
    assert(content.length > 10, 'Trace results should have content');
  });

  // --- Group: Observers page ---

  await test('Observers page loads with table', async () => {
    await page.goto(`${BASE}/#/observers`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#obsTable', { timeout: 8000 });
    const table = await page.$('#obsTable');
    assert(table, 'Observers table not found');
    // Check for summary stats
    const summary = await page.$('.obs-summary');
    assert(summary, 'Observer summary stats not found');
    // Verify table has rows
    const rows = await page.$$('#obsTable tbody tr');
    assert(rows.length > 0, `Expected >=1 observer rows, got ${rows.length}`);
  });

  await test('Observers table shows health indicators', async () => {
    const dots = await page.$$('#obsTable .health-dot');
    assert(dots.length > 0, 'Observer rows should have health status dots');
    // Verify at least one row has an observer name
    const firstCell = await page.$eval('#obsTable tbody tr td', el => el.textContent.trim());
    assert(firstCell.length > 0, 'Observer name cell should not be empty');
  });

  // --- Group: Perf page ---

  await test('Perf page loads with metrics', async () => {
    await page.goto(`${BASE}/#/perf`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#perfContent', { timeout: 8000 });
    // Wait for perf cards to render (fetches /api/perf and /api/health)
    await page.waitForFunction(() => {
      const c = document.getElementById('perfContent');
      return c && (c.querySelector('.perf-card') || c.querySelector('.perf-table') || c.textContent.trim().length > 20);
    }, { timeout: 10000 });
    const content = await page.$eval('#perfContent', el => el.textContent.trim());
    assert(content.length > 10, 'Perf page should show metrics content');
  });

  await test('Perf page has refresh button', async () => {
    const refreshBtn = await page.$('#perfRefresh');
    assert(refreshBtn, 'Perf refresh button not found');
    // Click refresh and verify content updates (no errors)
    await refreshBtn.click();
    await page.waitForFunction(() => {
      const c = document.getElementById('perfContent');
      return c && c.textContent.trim().length > 10;
    }, { timeout: 8000 });
    const content = await page.$eval('#perfContent', el => el.textContent.trim());
    assert(content.length > 10, 'Perf content should still be present after refresh');
  });



  // Test: Go perf page shows Go Runtime section (goroutines, GC)
  // NOTE: This test requires GO_BASE_URL pointing to Go staging (port 82)
  if (GO_BASE) {
    await test('Go perf page shows Go Runtime metrics', async () => {
      await page.goto(`${GO_BASE}/#/perf`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('#perfContent', { timeout: 8000 });
      await page.waitForFunction(() => {
        const c = document.getElementById('perfContent');
        return c && c.textContent.trim().length > 20;
      }, { timeout: 10000 });
      const perfText = await page.$eval('#perfContent', el => el.textContent);
      assert(perfText.includes('Go Runtime'), 'Go perf page should show "Go Runtime" section');
      assert(perfText.includes('Goroutines') || perfText.includes('goroutines'),
        'Go perf page should show Goroutines metric');
      assert(perfText.includes('GC') || perfText.includes('Heap'),
        'Go perf page should show GC or Heap metrics');
      // Should NOT show Event Loop on Go server
      const hasEventLoop = perfText.includes('Event Loop');
      assert(!hasEventLoop, 'Go perf page should NOT show Event Loop section');
    });
  } else {
    console.log('  ⏭️  Go perf test skipped (set GO_BASE_URL for Go staging, e.g. port 82)');
  }

  // --- Group: Audio Lab page ---

  await test('Audio Lab page loads with controls', async () => {
    await page.goto(`${BASE}/#/audio-lab`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#alabSidebar', { timeout: 8000 });
    // Verify core controls exist
    const playBtn = await page.$('#alabPlay');
    assert(playBtn, 'Audio Lab play button not found');
    const voiceSelect = await page.$('#alabVoice');
    assert(voiceSelect, 'Audio Lab voice selector not found');
    const bpmSlider = await page.$('#alabBPM');
    assert(bpmSlider, 'Audio Lab BPM slider not found');
    const volSlider = await page.$('#alabVol');
    assert(volSlider, 'Audio Lab volume slider not found');
  });

  await test('Audio Lab sidebar lists packets', async () => {
    // Wait for packets to load from API
    await page.waitForFunction(() => {
      const sidebar = document.getElementById('alabSidebar');
      return sidebar && sidebar.querySelectorAll('.alab-pkt').length > 0;
    }, { timeout: 10000 });
    const packets = await page.$$('#alabSidebar .alab-pkt');
    assert(packets.length > 0, `Expected packets in sidebar, got ${packets.length}`);
    // Verify type headers exist
    const typeHeaders = await page.$$('#alabSidebar .alab-type-hdr');
    assert(typeHeaders.length > 0, 'Should have packet type headers');
  });

  await test('Audio Lab clicking packet shows detail', async () => {
    const firstPkt = await page.$('#alabSidebar .alab-pkt');
    assert(firstPkt, 'No packets to click');
    await firstPkt.click();
    await page.waitForFunction(() => {
      const detail = document.getElementById('alabDetail');
      return detail && detail.textContent.trim().length > 10;
    }, { timeout: 5000 });
    const detail = await page.$eval('#alabDetail', el => el.textContent.trim());
    assert(detail.length > 10, 'Packet detail should show content after click');
    // Verify hex dump is present
    const hexDump = await page.$('#alabHex');
    assert(hexDump, 'Hex dump should be visible after selecting a packet');
  });

  // --- Group: Customizer v2 E2E tests ---

  await test('Customizer v2: setOverride persists and applies CSS', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    // Force light mode — CI headless browsers may default to dark mode,
    // and in dark mode themeDark.accent overwrites theme.accent in applyCSS
    await page.evaluate(() => {
      localStorage.setItem('meshcore-theme', 'light');
      document.documentElement.setAttribute('data-theme', 'light');
    });
    // Clear any existing overrides
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
    // Wait for init() to complete (server config fetch + full pipeline) before
    // setting override, so _runPipeline from init doesn't overwrite our value.
    await page.waitForFunction(() => {
      return window._customizerV2 && window._customizerV2.initDone;
    }, { timeout: 5000 });
    // Set an override via the API
    const result = await page.evaluate(() => {
      window._customizerV2.setOverride('theme', 'accent', '#ff0000');
      // Wait for debounce (300ms) + buffer
      return new Promise(resolve => setTimeout(() => {
        const stored = JSON.parse(localStorage.getItem('cs-theme-overrides') || '{}');
        const cssVal = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim();
        resolve({ stored, cssVal });
      }, 500));
    });
    assert(result.stored.theme && result.stored.theme.accent === '#ff0000',
      'Override not persisted to localStorage');
    assert(result.cssVal === '#ff0000',
      `CSS variable --accent expected #ff0000 but got "${result.cssVal}"`);
    // Cleanup
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: clearOverride resets to server default', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    // Force light mode for consistent CSS testing
    await page.evaluate(() => {
      localStorage.setItem('meshcore-theme', 'light');
      document.documentElement.setAttribute('data-theme', 'light');
    });
    // Wait for init() to complete so _serverDefaults is populated
    await page.waitForFunction(() => {
      return window._customizerV2 && window._customizerV2.initDone;
    }, { timeout: 5000 });
    const result = await page.evaluate(() => {
      // Set the server default accent
      window._customizerV2.setOverride('theme', 'accent', '#ff0000');
      return new Promise(resolve => setTimeout(() => {
        window._customizerV2.clearOverride('theme', 'accent');
        const stored = JSON.parse(localStorage.getItem('cs-theme-overrides') || '{}');
        const hasAccent = stored.theme && stored.theme.hasOwnProperty('accent');
        resolve({ hasAccent });
      }, 500));
    });
    assert(!result.hasAccent, 'accent should be removed from overrides after clearOverride');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: full reset clears all overrides', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const result = await page.evaluate(() => {
      if (!window._customizerV2) return { error: 'customizerV2 not loaded' };
      localStorage.setItem('cs-theme-overrides', JSON.stringify({ theme: { accent: '#ff0000' }, nodeColors: { repeater: '#00ff00' } }));
      // Simulate full reset
      localStorage.removeItem('cs-theme-overrides');
      const stored = localStorage.getItem('cs-theme-overrides');
      return { stored };
    });
    assert(!result.error, result.error || '');
    assert(result.stored === null, 'cs-theme-overrides should be null after full reset');
  });

  await test('Customizer v2: export produces valid JSON', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const result = await page.evaluate(() => {
      if (!window._customizerV2) return { error: 'customizerV2 not loaded' };
      // Set some overrides
      localStorage.setItem('cs-theme-overrides', JSON.stringify({ theme: { accent: '#123456' } }));
      const delta = window._customizerV2.readOverrides();
      const json = JSON.stringify(delta, null, 2);
      try { JSON.parse(json); return { valid: true, hasAccent: delta.theme && delta.theme.accent === '#123456' }; }
      catch { return { valid: false }; }
    });
    assert(!result.error, result.error || '');
    assert(result.valid, 'Exported JSON must be valid');
    assert(result.hasAccent, 'Exported JSON must contain the stored override');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: import applies overrides', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const result = await page.evaluate(() => {
      if (!window._customizerV2) return { error: 'customizerV2 not loaded' };
      localStorage.removeItem('cs-theme-overrides');
      const importData = { theme: { accent: '#abcdef' }, nodeColors: { repeater: '#112233' } };
      const validation = window._customizerV2.validateShape(importData);
      if (!validation.valid) return { error: 'Validation failed: ' + validation.errors.join(', ') };
      window._customizerV2.writeOverrides(importData);
      const stored = window._customizerV2.readOverrides();
      return { accent: stored.theme && stored.theme.accent, repeater: stored.nodeColors && stored.nodeColors.repeater };
    });
    assert(!result.error, result.error || '');
    assert(result.accent === '#abcdef', 'Imported accent should be #abcdef');
    assert(result.repeater === '#112233', 'Imported repeater should be #112233');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: migration from legacy keys', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const result = await page.evaluate(() => {
      if (!window._customizerV2) return { error: 'customizerV2 not loaded' };
      // Clear new key so migration can run
      localStorage.removeItem('cs-theme-overrides');
      // Set legacy keys
      localStorage.setItem('meshcore-user-theme', JSON.stringify({ theme: { accent: '#aabb01' }, branding: { siteName: 'LegacyName' } }));
      localStorage.setItem('meshcore-timestamp-mode', 'absolute');
      localStorage.setItem('meshcore-heatmap-opacity', '0.5');
      // Run migration
      const migrated = window._customizerV2.migrateOldKeys();
      const stored = window._customizerV2.readOverrides();
      const legacyGone = localStorage.getItem('meshcore-user-theme') === null &&
                         localStorage.getItem('meshcore-timestamp-mode') === null &&
                         localStorage.getItem('meshcore-heatmap-opacity') === null;
      return {
        migrated: !!migrated,
        accent: stored.theme && stored.theme.accent,
        siteName: stored.branding && stored.branding.siteName,
        tsMode: stored.timestamps && stored.timestamps.defaultMode,
        opacity: stored.heatmapOpacity,
        legacyGone
      };
    });
    assert(!result.error, result.error || '');
    assert(result.migrated, 'migrateOldKeys should return non-null');
    assert(result.accent === '#aabb01', 'Theme accent should be migrated');
    assert(result.siteName === 'LegacyName', 'Branding should be migrated');
    assert(result.tsMode === 'absolute', 'Timestamp mode should be migrated');
    assert(result.opacity === 0.5, 'Heatmap opacity should be migrated');
    assert(result.legacyGone, 'Legacy keys should be removed after migration');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: browser-local banner visible', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    // Open customizer
    const toggleSel = '#customizeToggle, button[title*="ustom" i], [class*="customize"]';
    const btn = await page.$(toggleSel);
    if (!btn) { console.log('    ⏭️  Customizer toggle not found'); return; }
    await btn.click();
    await page.waitForSelector('.cv2-local-banner', { timeout: 5000 });
    const bannerText = await page.$eval('.cv2-local-banner', el => el.textContent);
    assert(bannerText.includes('browser only'), `Banner should mention "browser only" but got "${bannerText}"`);
  });

  await test('Customizer v2: auto-save status indicator', async () => {
    // Panel should already be open from previous test
    const statusEl = await page.$('#cv2-save-status');
    if (!statusEl) { console.log('    ⏭️  Save status element not found'); return; }
    const statusText = await page.$eval('#cv2-save-status', el => el.textContent);
    assert(statusText.includes('saved') || statusText.includes('Saving'),
      `Status should show save state but got "${statusText}"`);
  });

  await test('Customizer v2: override indicator appears and disappears', async () => {
    // Set override BEFORE page load so _renderTheme sees it during init
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.evaluate(() => {
      // Force light mode so theme tab renders 'theme' section (not 'themeDark')
      localStorage.setItem('meshcore-theme', 'light');
      localStorage.setItem('cs-theme-overrides', JSON.stringify({ theme: { accent: '#ff0000' } }));
    });
    // Reload so customizer v2 initializes with the override in place
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    // Ensure light mode is active (CI headless may default to dark)
    await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'light'));
    const result = await page.evaluate(() => {
      if (!window._customizerV2) return { error: 'customizerV2 not loaded' };
      return { ok: true };
    });
    assert(!result.error, result.error || '');
    // Open customizer and check for override dot
    const toggleSel = '#customizeToggle, button[title*="ustom" i], [class*="customize"]';
    const btn = await page.$(toggleSel);
    if (!btn) { console.log('    ⏭️  Customizer toggle not found'); return; }
    await btn.click();
    await page.waitForSelector('.cust-overlay', { timeout: 5000 });
    // Click theme tab
    const themeTab = await page.$('.cust-tab[data-tab="theme"]');
    if (themeTab) await themeTab.click();
    await page.waitForTimeout(200);
    // Check for override dot
    const dots = await page.$$('.cv2-override-dot');
    assert(dots.length > 0, 'Override dot should be visible when overrides exist');
    // Clear overrides and reload to verify dots disappear
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    const btn2 = await page.$(toggleSel);
    if (btn2) await btn2.click();
    await page.waitForSelector('.cust-overlay', { timeout: 5000 });
    const themeTab2 = await page.$('.cust-tab[data-tab="theme"]');
    if (themeTab2) await themeTab2.click();
    await page.waitForTimeout(200);
    const dotsAfter = await page.$$('.cv2-override-dot');
    assert(dotsAfter.length === 0, 'Override dots should disappear after clearing overrides');
  });

  await test('Customizer v2: presets apply through standard pipeline', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
    const toggleSel = '#customizeToggle, button[title*="ustom" i], [class*="customize"]';
    const btn = await page.$(toggleSel);
    if (!btn) { console.log('    ⏭️  Customizer toggle not found'); return; }
    await btn.click();
    await page.waitForSelector('.cust-overlay', { timeout: 5000 });
    // Click theme tab
    const themeTab = await page.$('.cust-tab[data-tab="theme"]');
    if (themeTab) await themeTab.click();
    await page.waitForTimeout(200);
    // Click ocean preset
    const oceanBtn = await page.$('.cust-preset-btn[data-preset="ocean"]');
    if (!oceanBtn) { console.log('    ⏭️  Ocean preset button not found'); return; }
    await oceanBtn.click();
    await page.waitForTimeout(300);
    const result = await page.evaluate(() => {
      const stored = JSON.parse(localStorage.getItem('cs-theme-overrides') || '{}');
      const cssAccent = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim();
      return { hasTheme: !!stored.theme, cssAccent };
    });
    assert(result.hasTheme, 'Preset should write theme to localStorage');
    assert(result.cssAccent.length > 0, 'CSS accent should be set after preset');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: page load applies overrides from localStorage', async () => {
    // Set overrides BEFORE navigating
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.evaluate(() => {
      localStorage.setItem('cs-theme-overrides', JSON.stringify({ theme: { accent: '#ee1122' } }));
    });
    // Reload to trigger init with overrides
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    await page.waitForTimeout(500); // allow pipeline to run
    const cssAccent = await page.evaluate(() =>
      getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()
    );
    assert(cssAccent === '#ee1122', `Page load should apply override accent #ee1122 but got "${cssAccent}"`);
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });

  await test('Customizer v2: typing in text field does not collapse focus (re-render guard)', async () => {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav, .navbar, .nav, [class*="nav"]');
    await page.waitForFunction(() => window._customizerV2 && window._customizerV2.initDone, { timeout: 5000 });
    const toggleSel = '#customizeToggle, button[title*="ustom" i], [class*="customize"]';
    const btn = await page.$(toggleSel);
    if (!btn) { console.log('    ⏭️  Customizer toggle not found'); return; }
    await btn.click();
    await page.waitForSelector('.cust-overlay', { timeout: 5000 });
    const result = await page.evaluate(() => {
      const input = document.querySelector('.cust-overlay input[type="text"][data-cv2-field]');
      if (!input) return { skipped: true };
      input.focus();
      input.value = 'test';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      const inputRef = input;
      return new Promise(resolve => {
        setTimeout(() => {
          const panel = document.querySelector('.cust-overlay');
          resolve({
            inputConnected: inputRef.isConnected,
            focusInPanel: panel ? panel.contains(document.activeElement) : false,
          });
        }, 500);
      });
    });
    if (result.skipped) { console.log('    ⏭️  No text input with data-cv2-field found in panel'); return; }
    assert(result.inputConnected, 'Input element should remain connected to DOM after debounce fires');
    assert(result.focusInPanel, 'Focus should remain inside panel after debounce — re-render must not run while typing');
    await page.evaluate(() => localStorage.removeItem('cs-theme-overrides'));
  });


  await test('Show Neighbors populates neighborPubkeys from affinity API', async () => {
    const testPubkey = 'aabbccdd11223344556677889900aabbccddeeff00112233445566778899001122';
    const neighborPubkey1 = '1111111111111111111111111111111111111111111111111111111111111111';
    const neighborPubkey2 = '2222222222222222222222222222222222222222222222222222222222222222';

    await page.route(`**/api/nodes/${testPubkey}/neighbors*`, route => {
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          node: testPubkey,
          neighbors: [
            { pubkey: neighborPubkey1, prefix: '11', name: 'Neighbor-1', role: 'repeater', count: 50, score: 0.9, ambiguous: false },
            { pubkey: neighborPubkey2, prefix: '22', name: 'Neighbor-2', role: 'companion', count: 20, score: 0.7, ambiguous: false }
          ],
          total_observations: 70
        })
      });
    });

    await page.goto(`${BASE}/#/map`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1500);

    const result = await page.evaluate(async (args) => {
      if (typeof window._mapSelectRefNode !== 'function') return { error: 'no _mapSelectRefNode' };
      await window._mapSelectRefNode(args.pk, 'TestNode');
      return { neighbors: window._mapGetNeighborPubkeys() };
    }, { pk: testPubkey });

    assert(!result.error, result.error || '');
    assert(result.neighbors.includes(neighborPubkey1), 'Should contain neighbor1');
    assert(result.neighbors.includes(neighborPubkey2), 'Should contain neighbor2');
    assert(result.neighbors.length === 2, `Expected 2 neighbors, got ${result.neighbors.length}`);
    await page.unroute(`**/api/nodes/${testPubkey}/neighbors*`);
  });

  await test('Show Neighbors resolves correct node on hash collision via affinity API', async () => {
    const nodeA = 'c0dedad4208acb6cbe44b848943fc6d3c5d43cf38a21e48b43826a70862980e4';
    const nodeB = 'c0f1a2b3000000000000000000000000000000000000000000000000000000ff';
    const neighborR1 = 'r1aaaaaa000000000000000000000000000000000000000000000000000000aa';
    const neighborR2 = 'r2bbbbbb000000000000000000000000000000000000000000000000000000bb';
    const neighborR4 = 'r4dddddd000000000000000000000000000000000000000000000000000000dd';

    await page.route(`**/api/nodes/${nodeA}/neighbors*`, route => {
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          node: nodeA,
          neighbors: [
            { pubkey: neighborR1, prefix: 'R1', name: 'Repeater-R1', role: 'repeater', count: 100, score: 0.95, ambiguous: false },
            { pubkey: neighborR2, prefix: 'R2', name: 'Repeater-R2', role: 'repeater', count: 80, score: 0.85, ambiguous: false }
          ],
          total_observations: 180
        })
      });
    });

    await page.route(`**/api/nodes/${nodeB}/neighbors*`, route => {
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          node: nodeB,
          neighbors: [
            { pubkey: neighborR4, prefix: 'R4', name: 'Repeater-R4', role: 'repeater', count: 60, score: 0.75, ambiguous: false }
          ],
          total_observations: 60
        })
      });
    });

    await page.goto(`${BASE}/#/map`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1500);

    // Select Node A — should get R1, R2 but NOT R4
    const resultA = await page.evaluate(async (pk) => {
      await window._mapSelectRefNode(pk, 'NodeA');
      return window._mapGetNeighborPubkeys();
    }, nodeA);
    assert(resultA.includes(neighborR1), 'Node A should have R1');
    assert(resultA.includes(neighborR2), 'Node A should have R2');
    assert(!resultA.includes(neighborR4), 'Node A should NOT have R4');

    // Select Node B — should get R4 but NOT R1, R2
    const resultB = await page.evaluate(async (pk) => {
      await window._mapSelectRefNode(pk, 'NodeB');
      return window._mapGetNeighborPubkeys();
    }, nodeB);
    assert(resultB.includes(neighborR4), 'Node B should have R4');
    assert(!resultB.includes(neighborR1), 'Node B should NOT have R1');
    assert(!resultB.includes(neighborR2), 'Node B should NOT have R2');

    await page.unroute(`**/api/nodes/${nodeA}/neighbors*`);
    await page.unroute(`**/api/nodes/${nodeB}/neighbors*`);
  });

  await test('Show Neighbors falls back to path walking when affinity API returns empty', async () => {
    const testPubkey = 'fallbacktest0000000000000000000000000000000000000000000000000000';
    const hopBefore = 'aaaa000000000000000000000000000000000000000000000000000000000000';
    const hopAfter = 'bbbb000000000000000000000000000000000000000000000000000000000000';

    await page.route(`**/api/nodes/${testPubkey}/neighbors*`, route => {
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ node: testPubkey, neighbors: [], total_observations: 0 })
      });
    });

    await page.route(`**/api/nodes/${testPubkey}/paths*`, route => {
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          paths: [{
            hops: [
              { pubkey: hopBefore, name: 'HopBefore' },
              { pubkey: testPubkey, name: 'Self' },
              { pubkey: hopAfter, name: 'HopAfter' }
            ]
          }]
        })
      });
    });

    await page.goto(`${BASE}/#/map`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1500);

    const result = await page.evaluate(async (pk) => {
      if (typeof window._mapSelectRefNode !== 'function') return { error: 'no-function' };
      await window._mapSelectRefNode(pk, 'FallbackNode');
      return { neighbors: window._mapGetNeighborPubkeys() };
    }, testPubkey);

    assert(!result.error, result.error || '');
    assert(result.neighbors.includes(hopBefore), 'Fallback should find hopBefore');
    assert(result.neighbors.includes(hopAfter), 'Fallback should find hopAfter');
    assert(result.neighbors.length === 2, `Expected 2 fallback neighbors, got ${result.neighbors.length}`);
    await page.unroute(`**/api/nodes/${testPubkey}/neighbors*`);
    await page.unroute(`**/api/nodes/${testPubkey}/paths*`);
  });
  // ─── Neighbor section tests ───────────────────────────────────────────────

  await test('Node detail: neighbors section exists with correct columns', async () => {
    // Full-screen node view (with #node-neighbors) is mobile-only since #676 fix.
    await page.setViewportSize({ width: 390, height: 844 });
    // Navigate to a node detail page (use the first node in the list)
    await page.goto(BASE + '/#/nodes');
    await page.waitForSelector('#nodesBody tr[data-key]', { timeout: 10000 });
    // Get the first node's pubkey from the row's data-key attribute
    const pubkey = await page.$eval('#nodesBody tr[data-key]', el => el.dataset.key);
    // Use evaluate to change hash (reliable same-document navigation)
    await page.evaluate((pk) => { location.hash = '#/nodes/' + pk; }, pubkey);
    // Wait for the full-node view to render (async API fetch populates body)
    await page.waitForSelector('.node-fullscreen', { timeout: 10000 });
    await page.waitForSelector('#node-neighbors', { timeout: 25000 });
    // Check the section exists
    const header = await page.$eval('#fullNeighborsHeader', el => el.textContent);
    assert(header.startsWith('Neighbors'), 'Header should start with "Neighbors", got: ' + header);
    // Wait for content to load (either table or empty state)
    await page.waitForFunction(() => {
      const el = document.getElementById('fullNeighborsContent');
      return el && !el.innerHTML.includes('spinner');
    }, { timeout: 10000 });
    const hasTable = await page.$('#fullNeighborsContent .data-table');
    if (hasTable) {
      // Check columns
      const headers = await page.$$eval('#fullNeighborsContent thead th', ths => ths.map(t => t.textContent.trim().replace(/\s*[▲▼]\s*$/, '')));
      assert(headers.includes('Neighbor'), 'Should have Neighbor column');
      assert(headers.includes('Role'), 'Should have Role column');
      assert(headers.includes('Score'), 'Should have Score column');
      assert(headers.includes('Obs'), 'Should have Obs column');
      assert(headers.includes('Last Seen'), 'Should have Last Seen column');
      assert(headers.includes('Conf'), 'Should have Conf column');
    } else {
      // Empty state
      const text = await page.$eval('#fullNeighborsContent', el => el.textContent);
      assert(text.includes('No neighbor data') || text.includes('Could not load'), 'Should show empty or error state');
    }
    await page.setViewportSize({ width: 1280, height: 800 });
  });


  // ─── End neighbor section tests ───────────────────────────────────────────

  // ─── Affinity debug overlay tests ─────────────────────────────────────────

  await test('Map: affinity debug checkbox exists in DOM', async () => {
    await page.goto(BASE + '/#/map');
    await page.waitForSelector('#mapControls', { timeout: 5000 });
    const checkbox = await page.$('#mcAffinityDebug');
    assert(checkbox !== null, 'Affinity debug checkbox should exist in DOM');
  });

  await test('Map: affinity debug checkbox toggles without crash', async () => {
    await page.goto(BASE + '/#/map');
    await page.waitForSelector('#mapControls', { timeout: 5000 });
    // Make the checkbox visible by setting localStorage
    await page.evaluate(() => localStorage.setItem('meshcore-affinity-debug', 'true'));
    await page.reload();
    await page.waitForSelector('#mapControls', { timeout: 5000 });
    const label = await page.$('#mcAffinityDebugLabel');
    if (label) {
      const display = await label.evaluate(el => getComputedStyle(el).display);
      // When debugAffinity or localStorage is set, label should be visible
      // Just verify toggling doesn't crash
      const cb = await page.$('#mcAffinityDebug');
      if (cb) {
        await cb.click();
        // Wait a bit for fetch to complete (or fail gracefully)
        await page.waitForTimeout(500);
        await cb.click();
        await page.waitForTimeout(200);
      }
    }
    // Clean up
    await page.evaluate(() => localStorage.removeItem('meshcore-affinity-debug'));
    assert(true, 'Toggle did not crash');
  });

  await test('Node detail: affinity debug loads on demand and stays with its node (#2682)', async () => {
    const view = await browser.newPage();
    try {
      const { nodes } = await (await view.request.get(BASE + '/api/nodes?limit=2')).json();
      const [a, b] = nodes.map(n => n.public_key);
      assert(a && b && a !== b, 'fixture needs two different nodes');
      // The startup theme refresh replaces the detail panel, including its focused button.
      await view.addInitScript(() => {
        window.addEventListener('theme-refresh', () => { window.__affinityThemeReady = true; }, { once: true });
      });
      await view.goto(BASE + '/#/home', { waitUntil: 'domcontentloaded' });
      await view.waitForFunction(() => window.__affinityThemeReady);
      await view.evaluate(() => {
        localStorage.setItem('meshcore-affinity-debug', 'true');
        const originalFetch = CSApi.fetch;
        CSApi.fetch = (path, opts) => {
          if (!path.startsWith('/api/debug/affinity?')) return originalFetch(path, opts);
          const key = new URL(path, location.href).searchParams.get('node');
          return new Promise(resolve => window.affinityRequests.push({ key, resolve }));
        };
      });
      const toggle = view.getByRole('button', { name: 'Affinity Debug' });
      const content = view.locator('#affinityDebugContent');
      const requested = () => view.evaluate(() => window.affinityRequests.map(r => r.key));
      const retryEdges = ['11', '22'].map(prefix => ({
        nodeA: b, nodeB: prefix.repeat(32), prefix, weight: 1, observationCount: 1,
        score: 0.75, lastSeen: '2026-01-01T00:00:00Z', observers: ['observer'], ambiguous: false,
      }));
      const reply = (index, status, edges = []) => view.evaluate(([i, code, edges]) => {
        const stats = {
          totalEdges: edges.length, totalNodes: edges.length ? edges.length + 1 : 0,
          resolvedCount: edges.length, ambiguousCount: 0, unresolvedCount: 0,
          avgConfidence: edges.length ? edges[0].score : 0, coldStartCoverage: 0,
        };
        window.affinityRequests[i].resolve({ ok: code === 200, status: code,
          json: () => ({ edges, resolutions: [], stats }) });
      }, [index, status, edges]);
      const panel = view.locator('#node-affinity-debug');
      async function visitNode(key, state = 'visible') {
        const old = await view.$('#affinityDebugContent');
        await view.evaluate(pk => { location.hash = '#/nodes/' + pk; }, key);
        if (old) await view.waitForFunction(el => !el.isConnected, old);
        await panel.waitFor({ state });
      }
      for (const staleStatus of [200, 503]) {
        await view.evaluate(() => { window.affinityRequests = []; });
        await visitNode(a);
        assert((await requested()).length === 0, 'Collapsed affinity panel must make no request');
        await toggle.press('Enter');
        await content.waitFor();
        await toggle.click();
        await content.waitFor({ state: 'hidden' });
        await toggle.click();
        assert((await requested()).join() === a, 'Reopening must reuse the pending request');

        await visitNode(b);
        await toggle.click();
        assert((await requested()).join() === [a, b].join(), 'New node needs its own request');
        await reply(1, 503);
        await content.getByText(/Failed to load debug data/).waitFor();
        await toggle.click();
        await toggle.press('Space');
        await reply(2, 200, retryEdges);
        await content.getByText(/Total edges: 2/).waitFor();
        await reply(0, staleStatus);
        assert(await toggle.getAttribute('aria-expanded') === 'true', 'Old response collapsed the panel');
        await toggle.click();
        await content.waitFor({ state: 'hidden' });
        await toggle.click();
        assert(await content.isVisible() && await toggle.getAttribute('aria-expanded') === 'true', 'Panel must reopen');
        assert((await content.innerText()).includes('Total edges: 2'), 'Old response overwrote new node');
        assert((await requested()).join() === [a, b, b].join(), 'Only retry a failed request');
      }

      await view.evaluate(() => {
        window.affinityRequests = [];
        window.CLIENT_CONFIG = { ...window.CLIENT_CONFIG, debugAffinity: false };
        localStorage.removeItem('meshcore-affinity-debug');
      });
      await visitNode(a, 'attached');
      assert(await panel.isHidden(), 'Disabled affinity debug must stay hidden');
      assert((await requested()).length === 0, 'Disabled affinity debug must make no request');

      await view.evaluate(() => {
        localStorage.setItem('meshcore-affinity-debug', 'true');
        CSApi.anonymous = true;
      });
      await visitNode(b);
      await toggle.click();
      await content.locator('.cs-classic-only', { hasText: 'Affinity debug is available on the classic site.' }).waitFor();
      assert((await requested()).length === 0, 'Anonymous affinity debug must make no request');
    } finally {
      await view.close();
    }
  });

  // ─── End affinity debug tests ─────────────────────────────────────────────

  // ─── Mobile filter dropdown tests (#534) ──────────────────────────────────

  await test('Mobile: filter toggle expands filter bar on packets page (#534)', async () => {
    // Use a mobile viewport
    await page.setViewportSize({ width: 480, height: 800 });
    await page.goto(`${BASE}/#/packets`);
    await page.waitForTimeout(1500);

    const filterBar = await page.$('.filter-bar');
    assert(filterBar, 'Filter bar should exist on packets page');

    // #1471: on mobile, the in-page .filter-toggle-btn is hidden + the
    // operator-visible toggle is the navbar mirror injected by
    // public/mobile-page-actions.js (class: filter-toggle-btn-mirror).
    // Try mirror first, fall back to in-page button for any test rig where
    // the mirror script didn't load.
    let toggleBtn = await page.$('.filter-toggle-btn-mirror');
    if (!toggleBtn) {
      toggleBtn = await page.$('.filter-toggle-btn');
    }
    assert(toggleBtn, 'Filter toggle button (navbar mirror or in-page fallback) should exist on mobile');

    await toggleBtn.click();
    await page.waitForTimeout(300);

    // After clicking, .filters-expanded should be on the filter bar
    const expanded = await filterBar.evaluate(el => el.classList.contains('filters-expanded'));
    assert(expanded, 'Filter bar should have filters-expanded class after toggle');

    // Filter inputs should now be visible
    const filterInput = await page.$('.filter-bar input');
    if (filterInput) {
      const display = await filterInput.evaluate(el => getComputedStyle(el).display);
      assert(display !== 'none', `Filter input should be visible when expanded, got display: ${display}`);
    }

    const filterSelect = await page.$('.filter-bar select');
    if (filterSelect) {
      const display = await filterSelect.evaluate(el => getComputedStyle(el).display);
      assert(display !== 'none', `Filter select should be visible when expanded, got display: ${display}`);
    }

    // Reset viewport
    await page.setViewportSize({ width: 1280, height: 720 });
  });

  // ─── End mobile filter tests ──────────────────────────────────────────────

  // ─── #1468 — drop client-side "unknown" channel synthesis ────────────────

  await test('#1468: live WS CHAN message with no payload.channel is dropped (no "unknown" bucket)', async () => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.goto(`${BASE}/#/channels`, { waitUntil: 'domcontentloaded' });
    // Wait for the channels init() to mount and expose the test hook.
    await page.waitForFunction(() => typeof window._channelsProcessWSBatchForTest === 'function', { timeout: 10000 });

    // Keep both snapshots and the synchronous batch in one browser turn so
    // initial channel loading cannot change the registry between snapshots.
    const { before, after } = await page.evaluate(() => {
      const s = window._channelsGetStateForTest();
      const before = { count: s.channels.length, names: s.channels.map(c => c.name || c.channel || '') };

      // Feed a CHAN-like message with NO payload.channel field (but valid hash).
      window._channelsProcessWSBatchForTest([
        {
          type: 'packet',
          data: {
            hash: 'test1468drophash' + Date.now(),
            decoded: {
              header: { payloadTypeName: 'GRP_TXT' },
              payload: { /* no `channel` */ text: 'orphan: hello' },
            },
          },
        },
      ], null);

      const end = window._channelsGetStateForTest();
      const after = { count: end.channels.length, names: end.channels.map(c => c.name || c.channel || '') };
      return { before, after };
    });

    // No "unknown" channel materialized.
    assert(!after.names.includes('unknown'),
      'channels list does not contain a synthesized "unknown" entry — got ' + JSON.stringify(after.names));
    // And the channel-count delta is 0 — the orphan message was dropped, not bucketed.
    assert(after.count === before.count,
      `channel count unchanged after orphan WS msg — before=${before.count}, after=${after.count}`);
  });

  await test('#1468 control: same WS message WITH payload.channel is still routed', async () => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.goto(`${BASE}/#/channels`, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => typeof window._channelsProcessWSBatchForTest === 'function', { timeout: 10000 });

    const sentinel = '__test_chan_1468_' + Date.now();
    // Initial channel loading must not overwrite the sentinel between reads.
    const { before, after } = await page.evaluate((name) => {
      const s = window._channelsGetStateForTest();
      const before = { hasSentinel: s.channels.some(c => (c.name || c.channel) === name) };

      window._channelsProcessWSBatchForTest([
        {
          type: 'packet',
          data: {
            hash: 'test1468hash' + Date.now(),
            decoded: {
              header: { payloadTypeName: 'GRP_TXT' },
              payload: { channel: name, text: 'alice: hi', sender: 'alice' },
            },
          },
        },
      ], null);

      const end = window._channelsGetStateForTest();
      const after = {
        hasSentinel: end.channels.some(c => (c.name || c.channel) === name),
        names: end.channels.map(c => c.name || c.channel || ''),
      };
      return { before, after };
    }, sentinel);
    assert(!before.hasSentinel, 'pre: sentinel channel does not pre-exist');
    assert(after.hasSentinel,
      'control: channel WITH payload.channel IS routed into the registry — got ' + JSON.stringify(after.names));
  });

  // ─── End #1468 tests ──────────────────────────────────────────────────────

  // --- Group: Deep linking (#536) ---

  // Test: nodes tab deep link
  await test('Nodes tab deep link restores active tab', async () => {
    await page.goto(BASE + '#/nodes?tab=repeater', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.node-tab', { timeout: 8000 });
    const activeTab = await page.$('.node-tab.active');
    assert(activeTab, 'No active tab found');
    const tabText = await activeTab.textContent();
    assert(tabText.includes('Repeater'), `Expected Repeater tab active, got: ${tabText}`);
    const url = page.url();
    assert(url.includes('tab=repeater'), `URL should contain tab=repeater, got: ${url}`);
  });

  // Test: nodes tab click updates URL
  await test('Nodes tab click updates URL', async () => {
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.node-tab', { timeout: 8000 });
    const roomTab = await page.$('.node-tab[data-tab="room"]');
    assert(roomTab, 'Room tab (data-tab="room") not found — nodes page may not have rendered or tab selector changed');
    await roomTab.click();
    await page.waitForTimeout(300);
    const url = page.url();
    assert(url.includes('tab=room'), `URL should contain tab=room after click, got: ${url}`);
  });

  // Test: clicking a node on desktop updates URL hash (#676)
  await test('Desktop: clicking a node updates URL to #/nodes/{pubkey}', async () => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#nodesBody tr[data-key]', { timeout: 10000 });
    const pubkey = await page.$eval('#nodesBody tr[data-key]', el => el.dataset.key);
    await page.click('#nodesBody tr[data-key]');
    await page.waitForTimeout(300);
    const url = page.url();
    assert(url.includes(encodeURIComponent(pubkey)), `URL should contain pubkey after click, got: ${url}`);
    assert(!url.includes('node-fullscreen') || await page.$('#nodesRight:not(.empty)'), 'Split panel should be visible on desktop');
  });

  // Test: loading #/nodes/{pubkey} on desktop opens full-screen detail view (#823)
  // Updated from #676's earlier "split panel on desktop" assertion. The Details
  // link now opens the full-screen single-node view on desktop too — see PR #824.
  await test('Desktop: deep link #/nodes/{pubkey} opens full-screen detail view', async () => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#nodesBody tr[data-key]', { timeout: 10000 });
    const pubkey = await page.$eval('#nodesBody tr[data-key]', el => el.dataset.key);
    await page.goto(BASE + '#/nodes/' + encodeURIComponent(pubkey), { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(500);
    const hasFullScreen = await page.$('.node-fullscreen');
    assert(hasFullScreen, 'Full-screen detail view should be open on desktop deep link (#823)');
  });

  // Test: short URL prefix resolves AND copy short URL button is rendered (#772)
  await test('Short URL: 8-char prefix resolves and Copy short URL button is present', async () => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#nodesBody tr[data-key]', { timeout: 10000 });
    const pubkey = await page.$eval('#nodesBody tr[data-key]', el => el.dataset.key);
    const prefix = pubkey.slice(0, 8);
    // Navigate via the SHORT URL only.
    await page.goto(BASE + '#/nodes/' + prefix, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.node-fullscreen', { timeout: 10000 });
    // Either the prefix resolved unambiguously (button exists) or the prod
    // fixture has multiple matching prefixes; in the latter case the page
    // shows an error rather than a detail card. Accept either, but require
    // detail surface (button) when it does resolve.
    const btn = await page.$('#copyShortUrlBtn');
    if (btn) {
      const txt = await btn.evaluate(el => el.textContent);
      assert(txt.includes('Copy short URL'), `expected button text to include 'Copy short URL', got: ${txt}`);
    } else {
      // Skip silently if fixture has prefix collisions — main assertion below covers backend.
      const e = new Error('Prefix collision in fixture; backend behavior covered by Go tests');
      e.skip = true;
      throw e;
    }
  });

  // Test: the short URL also opens a node subpage (#2714)
  await test('Short URL: 8-char prefix opens the Reach page with the full key', async () => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#nodesBody tr[data-key]', { timeout: 10000 });
    const pubkey = await page.$eval('#nodesBody tr[data-key]', el => el.dataset.key);
    const prefix = pubkey.slice(0, 8);
    const probe = await page.request.get(BASE.replace(/\/?$/, '/') + 'api/nodes/' + prefix);
    if (probe.status() === 409) {
      const e = new Error('Prefix collision in fixture; the 409 path is covered by the unit test');
      e.skip = true;
      throw e;
    }
    await page.goto(BASE + '#/nodes/' + prefix + '/reach', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#nqShortUrlBtn', { timeout: 15000 });
    const hash = await page.evaluate(() => location.hash);
    assert(hash === '#/nodes/' + pubkey + '/reach', `expected the full key in the address, got: ${hash}`);
  });

  // Test: packets timeWindow deep link
  await test('Packets timeWindow deep link restores dropdown', async () => {
    await page.goto(BASE + '#/packets?timeWindow=60', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#fTimeWindow', { timeout: 8000 });
    const val = await page.$eval('#fTimeWindow', el => el.value);
    assert(val === '60', `Expected timeWindow dropdown = 60, got: ${val}`);
    const url = page.url();
    assert(url.includes('timeWindow=60'), `URL should still contain timeWindow=60, got: ${url}`);
  });

  await test('#2231 All time survives selection, reload and fresh shared links', async () => {
    const desktop = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const fresh = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const mobile = await browser.newContext({ viewport: { width: 375, height: 812 }, isMobile: true });
    try {
      const allTimePage = await desktop.newPage();
      await allTimePage.goto(BASE + '/#/packets', { waitUntil: 'domcontentloaded' });
      await allTimePage.waitForSelector('#fTimeWindow');
      assert(await allTimePage.inputValue('#fTimeWindow') === '15', 'new visitors must still default to 15 minutes');
      const request = allTimePage.waitForRequest(req => {
        const url = new URL(req.url());
        return url.pathname === '/api/packets' && !url.searchParams.has('since');
      });
      await allTimePage.selectOption('#fTimeWindow', '0');
      await request;
      assert(new URLSearchParams(new URL(allTimePage.url()).hash.split('?')[1]).get('timeWindow') === '0',
        'selecting All time must write timeWindow=0');
      assert(await allTimePage.evaluate(() => localStorage.getItem('meshcore-time-window')) === '0',
        'selecting All time must persist zero');
      const sharedUrl = allTimePage.url();
      await allTimePage.reload({ waitUntil: 'domcontentloaded' });
      await allTimePage.waitForSelector('#fTimeWindow');
      assert(await allTimePage.inputValue('#fTimeWindow') === '0', 'reload must retain All time');

      const sharedPage = await fresh.newPage();
      await sharedPage.goto(sharedUrl, { waitUntil: 'domcontentloaded' });
      await sharedPage.waitForSelector('#fTimeWindow');
      assert(await sharedPage.inputValue('#fTimeWindow') === '0', 'a fresh browser must restore shared All time');

      // The #1486 fixture is deliberately older than the default window and
      // carries multiple observations. Select it through the real grouped UI.
      const hash = 'fae0c9e6d357a814';
      const detail = await (await desktop.request.get(BASE + '/api/packets/' + hash)).json();
      assert(detail.packet && detail.observations.length > 1, '#2231 requires the grouped-packet fixture');
      assert(detail.observations.every(obs => Date.parse(obs.timestamp) < Date.now() - 15 * 60000),
        'the selected grouped packet must be older than 15 minutes');
      const filtered = allTimePage.waitForResponse(response => {
        const url = new URL(response.url());
        return url.pathname === '/api/packets' && url.searchParams.get('hash') === hash;
      });
      await allTimePage.fill('#fHash', hash);
      const filteredResponse = await filtered;
      assert(filteredResponse.ok(), 'the debounced hash-filter request must succeed');
      await filteredResponse.finished();
      await allTimePage.waitForFunction(hash => {
        const rows = document.querySelectorAll('#pktBody tr[data-hash]');
        return rows.length === 1 && rows[0].dataset.hash === hash;
      }, hash);
      // Row centers can contain navigable hop links; use the group expand control.
      await allTimePage.locator('#pktBody tr[data-hash="' + hash + '"][data-action="toggle-select"] > .col-expand').click();
      await allTimePage.waitForSelector('#pktRight .detail-obs-row');
      const obsId = String(detail.observations[1].id);
      await allTimePage.locator('#pktRight .detail-obs-row[data-obs-id="' + obsId + '"]').click();
      await allTimePage.waitForSelector('#pktRight .detail-obs-row.observation-current[data-obs-id="' + obsId + '"]');
      const selectedUrl = allTimePage.url();
      const selectedParams = new URLSearchParams(new URL(selectedUrl).hash.split('?')[1]);
      assert(selectedParams.get('timeWindow') === '0', 'selecting an old group/observation must retain All time');
      assert(selectedParams.get('obs') === obsId, 'the selected observation must remain in the shared URL');
      await allTimePage.reload({ waitUntil: 'domcontentloaded' });
      await allTimePage.waitForSelector('#pktRight .detail-obs-row.observation-current[data-obs-id="' + obsId + '"]');
      assert(await allTimePage.inputValue('#fTimeWindow') === '0', 'selected group reload must retain All time');

      await fresh.clearCookies();
      await sharedPage.evaluate(() => localStorage.clear());
      await sharedPage.goto(BASE + '/#/home', { waitUntil: 'domcontentloaded' });
      await sharedPage.goto(selectedUrl, { waitUntil: 'domcontentloaded' });
      await sharedPage.reload({ waitUntil: 'domcontentloaded' });
      await sharedPage.waitForSelector('#pktRight .detail-obs-row.observation-current[data-obs-id="' + obsId + '"]');
      assert(await sharedPage.inputValue('#fTimeWindow') === '0', 'a fresh shared group link must retain All time');

      const mobilePage = await mobile.newPage();
      const mobileRequest = mobilePage.waitForRequest(req => new URL(req.url()).pathname === '/api/packets');
      await mobilePage.goto(sharedUrl, { waitUntil: 'domcontentloaded' });
      await mobilePage.locator('.filter-toggle-btn-mirror').click();
      await mobilePage.waitForSelector('#fTimeWindow');
      const mobileParams = new URL((await mobileRequest).url()).searchParams;
      const mobileMinutes = (Date.now() - Date.parse(mobileParams.get('since'))) / 60000;
      assert(await mobilePage.inputValue('#fTimeWindow') === '15', 'mobile must keep the safe 15-minute window');
      assert(mobileMinutes >= 15 && mobileMinutes < 16 && mobileParams.get('limit') === '1000',
        'mobile All time links must keep the request bounded');
      assert(await mobilePage.locator('#fTimeWindow option[value="0"]').count() === 0,
        'mobile must not offer All time');
    } finally {
      await desktop.close();
      await fresh.close();
      await mobile.close();
    }
  });

  // Test: hash filter updates URL and is restored (#682)
  await test('Packets hash filter updates URL and restores on reload', async () => {
    await page.goto(BASE + '#/packets', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#fHash', { timeout: 8000 });
    await page.fill('#fHash', 'abc123');
    await page.waitForTimeout(500);
    const url = page.url();
    assert(url.includes('hash=abc123'), `URL should contain hash=abc123, got: ${url}`);
    // Reload and check input restored
    await page.goto(url, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#fHash', { timeout: 8000 });
    const val = await page.$eval('#fHash', el => el.value);
    assert(val === 'abc123', `fHash should be restored to abc123, got: ${val}`);
  });

  // Test: Wireshark filter expression updates URL and is restored (#682)
  await test('Packets filter expression updates URL and restores on reload', async () => {
    await page.goto(BASE + '#/packets', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#packetFilterInput', { timeout: 8000 });
    await page.fill('#packetFilterInput', 'type == ADVERT');
    await page.waitForTimeout(500);
    const url = page.url();
    assert(url.includes('filter=') && url.includes('ADVERT'), `URL should contain filter=type%3D%3DADVERT, got: ${url}`);
    // Reload and check expression restored
    await page.goto(url, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#packetFilterInput', { timeout: 8000 });
    const val = await page.$eval('#packetFilterInput', el => el.value);
    assert(val === 'type == ADVERT', `packetFilterInput should be restored, got: ${val}`);
  });

  // Test: timeWindow change updates URL
  await test('Packets timeWindow change updates URL', async () => {
    await page.goto(BASE + '#/packets', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#fTimeWindow', { timeout: 8000 });
    await page.selectOption('#fTimeWindow', '30');
    await page.waitForTimeout(300);
    const url = page.url();
    assert(url.includes('timeWindow=30'), `URL should contain timeWindow=30 after change, got: ${url}`);
  });

  // Test: channels selected channel survives refresh (already implemented, verify it still works)
  await test('Channels channel selection is URL-addressable', async () => {
    await page.goto(BASE + '#/channels', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.ch-item', { timeout: 8000 }).catch(() => null);
    const firstChannel = await page.$('.ch-item');
    if (firstChannel) {
      await firstChannel.click();
      await page.waitForTimeout(500);
      const url = page.url();
      assert(url.includes('#/channels/') || url.includes('#/channels'), `URL should reflect channel selection, got: ${url}`);
    }
  });

  // Test: Expanded group children have unique observation ids (#866)
  await test('Expanded group children update detail pane per-observation', async () => {
    await gotoPackets(page);

    // Find a group row with observation_count > 1 (has expand button)
    const expandBtn = await page.$('table tbody tr .expand-btn, table tbody tr [data-expand]');
    if (!expandBtn) {
      console.log('    ℹ️  No expandable groups found — skipping child assertion');
      return;
    }

    // Click expand and wait for the /packets/<hash> detail API call
    const [detailResp] = await Promise.all([
      page.waitForResponse(resp => {
        const u = new URL(resp.url(), BASE);
        // Match /api/packets/<hash> but not /api/packets?... or /api/packets/observations
        return /\/api\/packets\/[A-Fa-f0-9]+$/.test(u.pathname) && resp.status() === 200;
      }, { timeout: 15000 }),
      expandBtn.click(),
    ]);
    assert(detailResp, 'Expected /api/packets/<hash> response on expand');

    // Wait for child rows to appear
    await page.waitForSelector('table tbody tr.child-row, table tbody tr[class*="child"]', { timeout: 5000 });
    const childRows = await page.$$('table tbody tr.child-row, table tbody tr[class*="child"]');
    if (childRows.length < 2) {
      console.log('    ℹ️  Group has < 2 children — skipping per-observation assertion');
      return;
    }

    // Click first child row
    await childRows[0].click();
    await page.waitForFunction(() => {
      const panel = document.getElementById('pktRight');
      return panel && !panel.classList.contains('empty') && panel.textContent.trim().length > 0;
    }, { timeout: 10000 });
    const content1 = await page.$eval('#pktRight', el => el.textContent.trim());
    const url1 = page.url();

    // Click second child row
    await childRows[1].click();
    await page.waitForTimeout(500);
    const content2 = await page.$eval('#pktRight', el => el.textContent.trim());
    const url2 = page.url();

    // URL should contain ?obs= with a real observation id
    assert(url1.includes('obs=') || url2.includes('obs='), `URL should contain obs= parameter, got: ${url1}`);

    // The two children should show different detail pane content (different observers)
    // At minimum, the URL obs= values should differ
    if (url1.includes('obs=') && url2.includes('obs=')) {
      const obs1 = new URL(url1).hash.match(/obs=(\d+)/)?.[1];
      const obs2 = new URL(url2).hash.match(/obs=(\d+)/)?.[1];
      if (obs1 && obs2) {
        assert(obs1 !== obs2, `Two children should have different obs ids, both got obs=${obs1}`);
      }
    }

    // Verify obs id is NOT the aggregate packet id (the bug from #866)
    const obsMatch = url2.match(/obs=(\d+)/);
    if (obsMatch) {
      const detailJson = await detailResp.json().catch(() => null);
      if (detailJson?.packet?.id) {
        const aggId = String(detailJson.packet.id);
        // At least one child obs id should differ from the aggregate packet id
        const obs1 = url1.match(/obs=(\d+)/)?.[1];
        const obs2 = url2.match(/obs=(\d+)/)?.[1];
        const allSameAsAgg = obs1 === aggId && obs2 === aggId;
        assert(!allSameAsAgg, `Child obs ids should not all equal aggregate packet.id (${aggId})`);
      }
    }
  });

  // Test: per-observation raw_hex — hex pane updates when switching observations (#881)
  await test('Packet detail hex pane updates per observation', async () => {
    // Reuse the real #1486 transmission, seeded with distinct raw bytes after
    // migration in deploy.yml. Missing fixture data must fail, never skip.
    const hash = 'fae0c9e6d357a814';
    const expectedHex = [
      '1501aa0102030405060708090a0b0c0d0e0f',
      '1501bb0102030405060708090a0b0c0d0e0f'
    ];
    const response = await context.request.get(BASE + '/api/packets/' + hash);
    assert(response.ok(), '#2104 requires the #1486 grouped-packet fixture');
    const detail = await response.json();
    assert(detail.packet && detail.packet.hash === hash && Array.isArray(detail.observations),
      'fixture must expose the expected packet and observations');
    const observations = expectedHex.map(hex => detail.observations.find(o => o.raw_hex === hex));
    assert(observations.every(Boolean), 'fixture must include both distinct observation raw byte strings');
    assert(String(observations[0].id) !== String(observations[1].id), 'observation IDs must differ');

    // Start on B so selecting A must complete a render before selecting B again.
    await page.goto(BASE + '/#/packets/' + hash + '?obs=' + observations[1].id + '&timeWindow=0',
      { waitUntil: 'domcontentloaded' });
    await page.reload({ waitUntil: 'load' });
    await page.waitForSelector('#pktRight .detail-obs-row.observation-current[data-obs-id="' + observations[1].id + '"]');
    const obsRows = observations.map(o =>
      page.locator('#pktRight .detail-obs-row[data-obs-id="' + o.id + '"]'));

    for (const index of [0, 1, 0]) {
      const id = String(observations[index].id);
      await doesNotReject(() => obsRows[index].click({ timeout: 5000 }),
        'Observation ' + id + ' must remain selectable after the detail rerenders');
      await page.waitForFunction(expectedId => {
        const selected = document.querySelector('#pktRight .detail-obs-row.observation-current');
        return selected && selected.dataset.obsId === expectedId;
      }, id);
      const selectedId = await page.locator('#pktRight .detail-obs-row.observation-current').getAttribute('data-obs-id');
      assert(selectedId === id, 'expected selected observation ' + id + ', got ' + selectedId);
      const hex = (await page.locator('#pktRight .hex-dump').textContent()).replace(/\s+/g, '').toLowerCase();
      assert(hex === expectedHex[index], 'observation ' + id + ': expected hex ' + expectedHex[index] + ', got ' + hex);
    }
  });

  // Test: path pill (top) and byte breakdown (bottom) agree on hop count
  // Regression for visual mismatch where badge said "1 hop" but path text listed N names
  await test('Packet detail path pill and byte breakdown agree on hop count', async () => {
    await gotoPackets(page);
    await page.waitForTimeout(500);

    // Click rows until we find one whose detail pane renders a multi-hop path
    const rows = await page.$$('table tbody tr[data-action]');
    let found = false;
    for (let i = 0; i < Math.min(rows.length, 15); i++) {
      await rows[i].click({ timeout: 3000 }).catch(() => null);
      await page.waitForTimeout(500);

      const result = await page.evaluate(() => {
        // Path pill: <dt>Path</dt><dd><span class="badge ...">N hops</span> ...names...</dd>
        const dts = document.querySelectorAll('dl.detail-meta dt');
        let pillBadgeCount = null;
        let pillNameCount = null;
        for (const dt of dts) {
          if (dt.textContent.trim() === 'Path') {
            const dd = dt.nextElementSibling;
            if (!dd) break;
            const badge = dd.querySelector('.badge');
            if (badge) {
              const m = badge.textContent.match(/(\d+)\s*hop/);
              if (m) pillBadgeCount = parseInt(m[1], 10);
            }
            // Count rendered hop links/spans (HopDisplay.renderHop output)
            const hops = dd.querySelectorAll('.hop-link, [data-hop-link], .hop-named, .hop-anonymous');
            pillNameCount = hops.length;
            break;
          }
        }
        // Byte breakdown: section row "Path (N hops)" + N "Hop X — ..." rows
        let breakdownSectionCount = null;
        let breakdownRowCount = 0;
        const fieldTable = document.querySelector('table.field-table');
        if (fieldTable) {
          for (const tr of fieldTable.querySelectorAll('tr')) {
            const txt = tr.textContent.trim();
            const sec = txt.match(/^Path\s*\((\d+)\s*hops?\)/);
            if (sec) breakdownSectionCount = parseInt(sec[1], 10);
            if (/^\s*\d+\s*Hop\s+\d+\s*—/.test(txt) || /^Hop\s+\d+\s*—/.test(txt.replace(/^\d+/, '').trim())) {
              breakdownRowCount++;
            }
          }
        }
        return { pillBadgeCount, pillNameCount, breakdownSectionCount, breakdownRowCount };
      });

      if (result.pillBadgeCount && result.pillBadgeCount > 0 && result.breakdownSectionCount != null) {
        found = true;
        // Top badge count must equal bottom section count
        assert(result.pillBadgeCount === result.breakdownSectionCount,
          `Path pill badge says ${result.pillBadgeCount} hops but byte breakdown says ${result.breakdownSectionCount} hops`);
        // Number of rendered hop names in pill should also match (within 1, since renderPath may add separators)
        if (result.pillNameCount != null && result.pillNameCount > 0) {
          assert(Math.abs(result.pillNameCount - result.pillBadgeCount) <= 1,
            `Path pill badge ${result.pillBadgeCount} but rendered ${result.pillNameCount} hop names`);
        }
        // And breakdown rendered rows should match its own section count
        assert(result.breakdownRowCount > 0,
          'breakdown rows selector matched nothing — selector or DOM changed');
        assert(result.breakdownRowCount === result.breakdownSectionCount,
          `Byte breakdown section says ${result.breakdownSectionCount} hops but rendered ${result.breakdownRowCount} hop rows`);
        console.log(`    ✓ Path pill (${result.pillBadgeCount}) and byte breakdown (${result.breakdownSectionCount}) agree`);
        break;
      }
    }
    if (!found) {
      if (process.env.E2E_REQUIRE_PATH_TEST === '1') {
        throw new Error('BLOCKED — no multi-hop packet found in first 15 rows (E2E_REQUIRE_PATH_TEST=1 requires it)');
      }
      const skipErr = new Error('SKIP: No multi-hop packet with byte breakdown found in first 15 rows — needs fixture');
      skipErr.skip = true;
      throw skipErr;
    }
  });

  // Test: hex-strip color spans match the labeled byte rows (per-obs raw_hex).
  // Regression #891: server-supplied breakdown was computed once from top-level
  // raw_hex, so per-observation rendering had off-by-N highlights vs the labels.
  await test('Packet detail hex strip Path range matches hop row count', async () => {
    await gotoPackets(page);
    await page.waitForTimeout(500);

    const rows = await page.$$('table tbody tr[data-action]');
    let checked = 0;
    for (let i = 0; i < Math.min(rows.length, 25) && checked < 3; i++) {
      await rows[i].click({ timeout: 3000 }).catch(() => null);
      await page.waitForTimeout(400);

      const result = await page.evaluate(() => {
        const dump = document.querySelector('.hex-dump');
        const fieldTable = document.querySelector('table.field-table');
        if (!dump || !fieldTable) return null;
        const pathSpan = dump.querySelector('span.hex-byte.hex-path');
        const pathBytes = pathSpan ? pathSpan.textContent.trim().split(/\s+/).filter(Boolean).length : 0;
        const hopRows = [];
        for (const tr of fieldTable.querySelectorAll('tr')) {
          const cells = [...tr.cells].map(c => c.textContent.trim());
          if (cells.length >= 2 && /^Hop\s+\d+/.test(cells[1])) hopRows.push(cells[2]);
        }
        return { pathBytes, hopRows };
      });

      if (!result || (result.pathBytes === 0 && result.hopRows.length === 0)) continue;
      checked++;
      // Either both zero, or the count of bytes inside hex-path == hop rows.
      // (For multi-byte hash sizes this is bytes-per-hop * hops; for hash_size=1 it's just hops.)
      // The simpler invariant: if there are hop rows, hex-path span must exist and have at least
      // as many bytes as there are hops (== exactly hops * hash_size).
      assert(result.hopRows.length > 0,
        `row ${i}: hex-path span has ${result.pathBytes} bytes but no hop rows in the labeled table`);
      assert(result.pathBytes >= result.hopRows.length,
        `row ${i}: hex-path has ${result.pathBytes} bytes but ${result.hopRows.length} hop rows — strip and labels disagree`);
      assert(result.pathBytes % result.hopRows.length === 0,
        `row ${i}: hex-path has ${result.pathBytes} bytes but ${result.hopRows.length} hop rows — bytes/hops not divisible (hash_size violated)`);
      console.log(`    ✓ row ${i}: hex-path ${result.pathBytes} bytes / ${result.hopRows.length} hop rows (hash_size=${result.pathBytes / result.hopRows.length})`);
    }
    if (checked === 0) {
      const skipErr = new Error('SKIP: no packet with rendered hex strip + hop rows found in first 25 rows');
      skipErr.skip = true;
      throw skipErr;
    }
  });

  // Test: clicking a different observation row re-renders strip + breakdown consistently.
  // Regression: observations of the same packet hash have different raw_hex (#882),
  // so picking a different obs must recompute the byte ranges, not reuse the old ones.
  await test('Packet detail switches consistently across observations', async () => {
    await gotoPackets(page);
    await page.waitForTimeout(500);

    let opened = false;
    const groupRows = await page.$$('table tbody tr[data-action]');
    for (let i = 0; i < Math.min(groupRows.length, 10); i++) {
      await groupRows[i].click({ timeout: 3000 }).catch(() => null);
      await page.waitForTimeout(400);
      const obsCount = await page.evaluate(() => {
        return document.querySelectorAll('table.observations-table tbody tr, .obs-row').length;
      });
      if (obsCount >= 2) { opened = true; break; }
    }
    if (!opened) {
      const skipErr = new Error('SKIP: no multi-observation packet found in first 10 group rows');
      skipErr.skip = true;
      throw skipErr;
    }

    async function snapshot() {
      return page.evaluate(() => {
        const dump = document.querySelector('.hex-dump');
        const fieldTable = document.querySelector('table.field-table');
        if (!dump || !fieldTable) return null;
        const pathSpan = dump.querySelector('span.hex-byte.hex-path');
        const pathBytes = pathSpan ? pathSpan.textContent.trim().split(/\s+/).filter(Boolean).length : 0;
        const hopRows = [];
        for (const tr of fieldTable.querySelectorAll('tr')) {
          const cells = [...tr.cells].map(c => c.textContent.trim());
          if (cells.length >= 2 && /^Hop\s+\d+/.test(cells[1])) hopRows.push(cells[2]);
        }
        const rawHexParts = [...dump.querySelectorAll('span.hex-byte')].map(s => s.textContent.trim());
        return { pathBytes, hopCount: hopRows.length, rawHexJoined: rawHexParts.join('|') };
      });
    }

    const snapA = await snapshot();
    assert(snapA, 'first snapshot must have hex dump + field table');
    assert(snapA.hopCount === 0 || snapA.pathBytes >= snapA.hopCount,
      `obs A inconsistent: hex-path ${snapA.pathBytes} bytes vs ${snapA.hopCount} hop rows`);

    const switched = await page.evaluate(() => {
      const obsRows = [...document.querySelectorAll('table.observations-table tbody tr, .obs-row')];
      if (obsRows.length < 2) return false;
      obsRows[1].click();
      return true;
    });
    assert(switched, 'should click second observation row');
    await page.waitForTimeout(500);

    const snapB = await snapshot();
    assert(snapB, 'second snapshot must have hex dump + field table');
    assert(snapB.hopCount === 0 || snapB.pathBytes >= snapB.hopCount,
      `obs B inconsistent: hex-path ${snapB.pathBytes} bytes vs ${snapB.hopCount} hop rows`);
    console.log(`    ✓ obs A: ${snapA.pathBytes} path bytes / ${snapA.hopCount} hops; obs B: ${snapB.pathBytes} / ${snapB.hopCount}`);
  });

  // Test: clicking the 🔍 Details button in the nodes side panel navigates to
  // the full-screen node detail view. Regression: hash already === target,
  // so location.hash assignment was a no-op and the panel stayed open.
  await test('Nodes side panel Details button opens full-screen view', async () => {
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('table tbody tr[data-action]', { timeout: 15000 });
    await page.waitForTimeout(500);
    // Open side panel
    await page.click('table tbody tr[data-action]');
    await page.waitForSelector('#nodesRight .node-detail-btn', { timeout: 5000 });
    // Click Details
    await page.click('#nodesRight .node-detail-btn');
    // Wait for full-screen view to appear
    await page.waitForSelector('.node-fullscreen', { timeout: 5000 });
    const isFullScreen = await page.evaluate(() => !!document.querySelector('.node-fullscreen'));
    assert(isFullScreen, 'Details button should open full-screen node view');
  });

  // === Hash color toggle E2E tests (#946) ===

  await test('Color-by-hash toggle present on Live page, defaults ON', async () => {
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    // Wait until live.js has initialized the toggle (checked = true by default)
    await page.waitForFunction(() => {
      const el = document.getElementById('liveColorHashToggle');
      return el && el.checked === true;
    }, { timeout: 10000 });
    const checked = await page.$eval('#liveColorHashToggle', el => el.checked);
    assert(checked, 'Color by hash toggle should default to ON');
  });

  await test('Color-by-hash toggle persists across reload', async () => {
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveColorHashToggle', { timeout: 10000 });
    // Uncheck toggle
    await page.click('#liveColorHashToggle');
    const unchecked = await page.$eval('#liveColorHashToggle', el => !el.checked);
    assert(unchecked, 'Toggle should be OFF after click');
    // Reload
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveColorHashToggle', { timeout: 10000 });
    const afterReload = await page.$eval('#liveColorHashToggle', el => !el.checked);
    assert(afterReload, 'Toggle OFF state should persist after reload');
    // Reset to ON for other tests
    await page.click('#liveColorHashToggle');
  });

  await test('Packets table rows have border-left stripe when toggle ON', async () => {
    // Set toggle before gotoPackets so the SPA picks it up on the reload.
    await page.evaluate(() => localStorage.setItem('meshcore-color-packets-by-hash', 'true'));
    await gotoPackets(page);  // full reload from scratch; waits for visible rows
    // Diagnostic: capture actual DOM/LS state before asserting.
    const stripeDebug = await page.evaluate(() => {
      const rows = [...document.querySelectorAll('table tbody tr[data-hash]')];
      return {
        rowCount: rows.length,
        hashColorDefined: !!window.HashColor,
        colorLS: localStorage.getItem('meshcore-color-packets-by-hash'),
        timeWindowLS: localStorage.getItem('meshcore-time-window'),
        sampleRows: rows.slice(0, 3).map(r => ({
          dataHash: r.getAttribute('data-hash'),
          styleAttr: r.getAttribute('style') || '',
          borderLeftWidth: r.style.borderLeftWidth,
        })),
      };
    });
    console.log('  [stripe-debug]', JSON.stringify(stripeDebug));
    // Wait for hash stripe to be applied (inline style set during render).
    // Use style.borderLeftWidth (parsed value) not getAttribute('style') — Chromium
    // normalizes the raw attribute string (e.g. adds spaces) making string-match unreliable.
    // Check ALL rows, not just the first, since a row with empty data-hash has no stripe.
    const hasStripe = await page.waitForFunction(() => {
      const rows = document.querySelectorAll('table tbody tr[data-hash]');
      return Array.from(rows).some(r => r.style.borderLeftWidth === '4px');
    }, { timeout: 5000 }).then(() => true).catch(() => false);
    assert(hasStripe, 'At least one <tr> should have hash-color border-left:4px stripe when toggle ON');
  });

  await test('Packets table rows have NO border-left stripe when toggle OFF', async () => {
    await page.evaluate(() => {
      localStorage.setItem('meshcore-color-packets-by-hash', 'false');
    });
    // Hard reload (page.goto with same hash URL no-ops — must reload to re-init
    // the page handler and re-render rows with the new toggle state).
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('table tbody tr[data-hash]', { timeout: 15000 });
    await page.waitForTimeout(500);
    const noStripe = await page.evaluate(() => {
      const rows = document.querySelectorAll('table tbody tr[data-hash]');
      // Hash stripe is 4px (per spec §2.10). Channel-color highlight uses
      // 3px and is independent of the hash-color toggle. Only assert no
      // 4px hash stripe is present. Use style.borderLeftWidth (parsed value)
      // not getAttribute('style') — Chromium normalizes the attribute string.
      return !Array.from(rows).some(r => r.style.borderLeftWidth === '4px');
    });
    assert(noStripe, 'No <tr> should have hash-color border-left:4px stripe when toggle OFF');
    // Reset
    await page.evaluate(() => localStorage.setItem('meshcore-color-packets-by-hash', 'true'));
  });

  // --- Live feed hash-color stripe ---
  await test('Live feed items have border-left stripe when toggle ON', async () => {
    await page.evaluate(() => localStorage.setItem('meshcore-color-packets-by-hash', 'true'));
    await page.goto(BASE + '/#/live');
    await page.waitForTimeout(3000); // allow feed to populate
    const hasStripe = await page.evaluate(() => {
      const items = document.querySelectorAll('.live-feed-item');
      for (const item of items) {
        if ((item.getAttribute('style') || item.style.cssText || '').includes('border-left')) return true;
      }
      return false;
    });
    // May not have live packets in fixture — skip if no feed items
    const itemCount = await page.evaluate(() => document.querySelectorAll('.live-feed-item').length);
    if (itemCount === 0) {
      console.log('    (skipped — no live feed items in fixture)');
      return;
    }
    assert(hasStripe, 'At least one .live-feed-item should have hash-color border-left stripe when toggle ON');
  });

  // --- Roles folded into Analytics (issue #1085) ---
  // Acceptance criteria:
  //   1. "Roles" link does NOT exist in top nav
  //   2. Analytics page has a "Roles" tab with the same content
  //   3. Old #/roles URL redirects to #/analytics?tab=roles
  await test('Roles fold-in (#1085): no "Roles" link in top nav', async () => {
    await page.goto(BASE + '/#/home', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('nav.top-nav .nav-links', { timeout: 10000 });
    var hasRolesLink = await page.evaluate(() => {
      var links = document.querySelectorAll('nav.top-nav .nav-links a.nav-link[data-route="roles"]');
      return links.length > 0;
    });
    assert(!hasRolesLink, 'Top nav must NOT contain a "Roles" link (data-route="roles")');
  });

  await test('Roles fold-in (#1085): Analytics page has a "Roles" tab', async () => {
    await page.goto(BASE + '/#/analytics', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#analyticsTabs', { timeout: 10000 });
    var rolesTab = await page.$('#analyticsTabs .tab-btn[data-tab="roles"]');
    assert(rolesTab, 'Analytics tabs must include a [data-tab="roles"] button');
    var label = await page.evaluate(el => el.textContent.trim(), rolesTab);
    assert(/roles/i.test(label), 'Roles tab label must say "Roles", got ' + JSON.stringify(label));
    // Click the tab and verify the same Roles content renders.
    await page.click('#analyticsTabs [data-tab="roles"]');
    // Wait for the tab to settle on real content: either the populated
    // table (#rolesTable) or the explicit empty-state. "Loading" and
    // "Failed to load" are NOT acceptable terminal states (#1085 polish).
    await page.waitForFunction(() => {
      var el = document.getElementById('analyticsContent');
      if (!el) return false;
      if (el.querySelector('#rolesTable')) return true;
      if (/No roles to show/i.test(el.textContent)) return true;
      return false;
    }, { timeout: 10000 });
    var bodyText = await page.evaluate(() => document.getElementById('analyticsContent').innerText);
    assert(!/Page not yet implemented/i.test(bodyText), 'Roles tab must not show SPA placeholder');
    assert(!/Failed to load/i.test(bodyText), 'Roles tab must not show "Failed to load" terminal state');
    assert(!/Loading…/.test(bodyText), 'Roles tab must not be stuck on "Loading…"');
  });

  await test('Roles fold-in (#1085): old #/roles URL redirects to #/analytics?tab=roles', async () => {
    await page.goto(BASE + '/#/roles', { waitUntil: 'domcontentloaded' });
    // Allow router to process the redirect.
    await page.waitForFunction(() => /^#\/analytics(\?|$)/.test(location.hash), { timeout: 5000 });
    var hash = await page.evaluate(() => location.hash);
    assert(/^#\/analytics\?/.test(hash), 'After visiting #/roles, hash must redirect to #/analytics?…, got ' + hash);
    assert(/[?&]tab=roles(&|$)/.test(hash), 'Redirect must carry tab=roles, got ' + hash);
  });

  // --- Geofilter draft: save/load/download buttons (issue #819, rule 18) ---
  await test('Geofilter draft: save → reload → load → download round-trip', async () => {
    // Open the geofilter builder page and clear any prior draft.
    await page.goto(BASE + '/geofilter-builder.html', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#map', { timeout: 10000 });
    await page.evaluate(() => localStorage.removeItem('geofilter-draft'));
    // Wait for leaflet to finish initial render so click handlers are bound.
    await page.waitForFunction(() => window.L && document.querySelector('#map.leaflet-container'), { timeout: 10000 });
    await page.waitForTimeout(300);

    // Click 3 distinct points on the map to form a polygon.
    const mapBox = await page.$eval('#map', el => {
      const r = el.getBoundingClientRect();
      return { x: r.x, y: r.y, w: r.width, h: r.height };
    });
    const clicks = [
      { x: mapBox.x + mapBox.w * 0.30, y: mapBox.y + mapBox.h * 0.30 },
      { x: mapBox.x + mapBox.w * 0.70, y: mapBox.y + mapBox.h * 0.30 },
      { x: mapBox.x + mapBox.w * 0.50, y: mapBox.y + mapBox.h * 0.70 },
    ];
    for (const c of clicks) {
      await page.mouse.click(c.x, c.y);
      await page.waitForTimeout(120);
    }
    // Verify the page registered 3 points before we save.
    await page.waitForFunction(() => {
      const txt = (document.getElementById('counter') || {}).textContent || '';
      return /^3 points?/.test(txt);
    }, { timeout: 5000 });

    // Save draft → assert localStorage populated with the polygon.
    await page.click('#btnSaveDraft');
    const draftRaw = await page.evaluate(() => localStorage.getItem('geofilter-draft'));
    assert(draftRaw, 'localStorage geofilter-draft should be populated after Save Draft click');
    const draft = JSON.parse(draftRaw);
    assert(Array.isArray(draft.polygon) && draft.polygon.length === 3,
      `draft.polygon should contain exactly 3 points, got ${draft.polygon && draft.polygon.length}`);
    assert(typeof draft.polygon[0][0] === 'number' && typeof draft.polygon[0][1] === 'number',
      'draft.polygon points should be [lat, lon] number pairs');

    // Reload the page (draft persists in localStorage), then Load Draft.
    await page.goto(BASE + '/geofilter-builder.html', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#btnLoadDraft', { timeout: 10000 });
    await page.waitForFunction(() => window.GeofilterDraft && typeof window.GeofilterDraft.loadDraft === 'function', { timeout: 5000 });
    // Counter should start at 0 after reload (before Load Draft click).
    const counterBefore = await page.$eval('#counter', el => el.textContent);
    assert(/^0 points?/.test(counterBefore),
      `Counter should be "0 points" right after reload, got "${counterBefore}"`);
    await page.click('#btnLoadDraft');
    await page.waitForFunction(() => {
      const txt = (document.getElementById('counter') || {}).textContent || '';
      return /^3 points?/.test(txt);
    }, { timeout: 5000 });
    // Output should now contain a populated geo_filter snippet (not the empty placeholder).
    const outputAfterLoad = await page.$eval('#output', el => el.textContent);
    assert(outputAfterLoad.includes('"geo_filter"') && outputAfterLoad.includes('"polygon"'),
      `#output should contain geo_filter+polygon after Load Draft, got: ${outputAfterLoad.slice(0, 120)}`);

    // Download → intercept the blob, parse it, assert valid geo_filter snippet.
    const [download] = await Promise.all([
      page.waitForEvent('download', { timeout: 5000 }),
      page.click('#btnDownload'),
    ]);
    const dlPath = await download.path();
    assert(dlPath, 'Download should produce a file path');
    const fs = require('fs');
    const downloaded = fs.readFileSync(dlPath, 'utf8');
    let parsed;
    try { parsed = JSON.parse(downloaded); }
    catch (e) { throw new Error('Downloaded file is not valid JSON: ' + e.message); }
    assert(parsed.geo_filter, 'Downloaded JSON must have a top-level "geo_filter" key');
    assert(Array.isArray(parsed.geo_filter.polygon) && parsed.geo_filter.polygon.length === 3,
      `Downloaded geo_filter.polygon should contain 3 points, got ${parsed.geo_filter.polygon && parsed.geo_filter.polygon.length}`);
    assert(typeof parsed.geo_filter.bufferKm === 'number',
      'Downloaded geo_filter.bufferKm should be a number');

    // Cleanup: remove the draft so we leave no test data behind.
    await page.evaluate(() => localStorage.removeItem('geofilter-draft'));
  });

  // --- Group: Fluid scaffolding (#1054) — no horizontal overflow at any viewport ---
  // Asserts document.documentElement.scrollWidth <= clientWidth across breakpoints.
  // Deterministic: pure layout assertion, no timing/network dependencies beyond domcontentloaded.
  {
    const viewports = [768, 1080, 1440, 1920, 2560];
    const HEIGHT = 900;

    async function assertNoHOverflow(page, label) {
      // Wait for layout to settle: ensure body is rendered and any web fonts/CSS applied.
      await page.waitForSelector('body', { timeout: 10000 });
      await page.evaluate(() => document.fonts && document.fonts.ready ? document.fonts.ready : null);
      const m = await page.evaluate(() => ({
        sw: document.documentElement.scrollWidth,
        cw: document.documentElement.clientWidth,
        bsw: document.body.scrollWidth,
        bcw: document.body.clientWidth,
      }));
      assert(m.sw <= m.cw,
        `${label}: documentElement horizontal overflow — scrollWidth=${m.sw} > clientWidth=${m.cw}`);
      assert(m.bsw <= m.cw,
        `${label}: body horizontal overflow — body.scrollWidth=${m.bsw} > documentElement.clientWidth=${m.cw}`);
    }

    for (const w of viewports) {
      await test(`No horizontal overflow at ${w}px (home)`, async () => {
        await page.setViewportSize({ width: w, height: HEIGHT });
        await page.goto(BASE, { waitUntil: 'domcontentloaded' });
        await assertNoHOverflow(page, `home @ ${w}x${HEIGHT}`);
      });
    }

    // ── #1034 PR3: QR generate + scan wiring (channel modal) ──
    await test('#1034 PR3: Generate & Show QR renders QR + Copy Key into #qr-output', async () => {
      await page.setViewportSize({ width: 1280, height: 800 });
      await page.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('#chAddChannelBtn', { timeout: 8000 });
      await page.click('#chAddChannelBtn');
      await page.waitForSelector('#chAddChannelModal:not(.hidden)', { timeout: 3000 });
      await page.fill('#chGenerateName', 'wiring-e2e');
      // Sanity: pre-click, qr-output should be empty.
      const before = await page.evaluate(() =>
        (document.getElementById('qr-output').innerHTML || '').trim()
      );
      assert(before === '', `#qr-output should start empty, got: ${before.slice(0,60)}`);
      await page.click('#chGenerateBtn');
      // ChannelQR.generate writes the meshcore:// URL line + a Copy Key
      // button regardless of whether QRCode renders as <canvas> or <img>.
      // Wait for the URL line which is always populated.
      await page.waitForFunction(() => {
        const el = document.getElementById('qr-output');
        return el && /meshcore:\/\/channel\/add/.test(el.textContent || '');
      }, { timeout: 4000 });
      const html = await page.innerHTML('#qr-output');
      assert(/meshcore:\/\/channel\/add/.test(html),
        '#qr-output must contain meshcore://channel/add URL');
      assert(/canvas|<img|qr/i.test(html),
        '#qr-output must contain a QR rendering (canvas/img/QR table)');
      assert(/Copy Key/.test(html),
        '#qr-output must contain a Copy Key button');
      // Close modal for next test.
      const close = await page.$('[data-action="ch-modal-close"], #chModalClose');
      if (close) await close.click().catch(() => {});
    });

    await test('#1034 PR3: scan-qr-btn is enabled (no longer placeholder)', async () => {
      await page.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('#chAddChannelBtn', { timeout: 8000 });
      await page.click('#chAddChannelBtn');
      await page.waitForSelector('#scan-qr-btn', { timeout: 3000 });
      const disabled = await page.$eval('#scan-qr-btn', (b) => b.hasAttribute('disabled'));
      assert(!disabled, '#scan-qr-btn must be enabled (wired to ChannelQR.scan)');
      await page.keyboard.press('Escape').catch(() => {});
    });

    await test('#1034 PR3: scan handler populates #chPskKey + #chPskName from result', async () => {
      // Stub ChannelQR.scan to return a deterministic result, then click
      // the scan button and assert the form fields are populated.
      await page.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.waitForSelector('#chAddChannelBtn', { timeout: 8000 });
      await page.click('#chAddChannelBtn');
      await page.waitForSelector('#scan-qr-btn', { timeout: 3000 });
      await page.evaluate(() => {
        window.ChannelQR = window.ChannelQR || {};
        window.ChannelQR.scan = function () {
          return Promise.resolve({
            name: 'scanned-e2e',
            secret: 'a'.repeat(32),
          });
        };
      });
      await page.click('#scan-qr-btn');
      // Give the async handler a tick.
      await page.waitForFunction(() => {
        const k = document.getElementById('chPskKey');
        return k && k.value && k.value.length === 32;
      }, { timeout: 3000 });
      const key = await page.$eval('#chPskKey', (el) => el.value);
      const name = await page.$eval('#chPskName', (el) => el.value);
      assert(key === 'a'.repeat(32), `#chPskKey populated, got: ${key}`);
      assert(name === 'scanned-e2e', `#chPskName populated, got: ${name}`);
    });

    // Spot-check a couple other pages at the smallest and largest viewports.
    const otherPages = [
      { name: 'packets', hash: '#/packets' },
      { name: 'nodes', hash: '#/nodes' },
      { name: 'analytics', hash: '#/analytics' },
    ];
    for (const w of [768, 2560]) {
      for (const p of otherPages) {
        await test(`No horizontal overflow at ${w}px (${p.name})`, async () => {
          await page.setViewportSize({ width: w, height: HEIGHT });
          await page.goto(BASE + '/' + p.hash, { waitUntil: 'domcontentloaded' });
          await assertNoHOverflow(page, `${p.name} @ ${w}x${HEIGHT}`);
        });
      }
    }
  }

  // === Live page node filter (#1110) ===
  // Bug: filter input was oversized, white background ignoring dark mode,
  // no autocomplete dropdown, required Enter to apply, and Enter triggered
  // a full page reload. Fix wires it to /api/nodes/search with a 200ms
  // debounce, prevents form submission, and styles via CSS variables.

  await test('#1110 Live node filter input matches toolbar styling (theme-aware bg)', async () => {
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    // Force dark theme so we catch the "ignored dark mode" regression.
    await page.evaluate(() => {
      document.documentElement.setAttribute('data-theme', 'dark');
    });
    const bg = await page.$eval('#liveNodeFilterInput', el => getComputedStyle(el).backgroundColor);
    // Bright white (255,255,255) is the bug. Anything else (transparent,
    // dark surface, or color-mix from CSS variables) is acceptable.
    assert(bg !== 'rgb(255, 255, 255)' && bg !== '#ffffff' && bg !== 'white',
      `Filter bg should not be hardcoded white in dark mode, got ${bg}`);
    // And it should not be vastly larger than the toolbar's label row
    // (the global a11y rule enforces 48px min-height on text inputs, so we
    // allow some slop and just guard against the "way too big" regression).
    const inputH = await page.$eval('#liveNodeFilterInput', el => el.getBoundingClientRect().height);
    const labelH = await page.$eval('.live-toggles label', el => el.getBoundingClientRect().height);
    assert(inputH > 0 && labelH > 0,
      `expected non-zero heights (input=${inputH}, label=${labelH})`);
    assert(inputH <= Math.max(labelH + 40, 56),
      `Filter input height (${inputH}) should not be vastly larger than toolbar label (${labelH})`);
  });

  await test('#1110 Live node filter shows autocomplete dropdown on input', async () => {
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    // Clear any persisted filter from prior runs.
    await page.evaluate(() => { try { localStorage.removeItem('live-node-filter'); } catch (_) {} });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    const input = await page.$('#liveNodeFilterInput');
    await input.click();
    await input.type('te', { delay: 30 });
    // Wait for dropdown of suggestions (the new feature).
    await page.waitForSelector('#liveNodeFilterDropdown:not(.hidden) .live-node-filter-option', { timeout: 5000 });
    const count = await page.$$eval('#liveNodeFilterDropdown .live-node-filter-option', els => els.length);
    assert(count >= 1, `Expected at least 1 suggestion, got ${count}`);
  });

  await test('#1110 Live node filter applies on suggestion click without page reload', async () => {
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    await page.evaluate(() => { try { localStorage.removeItem('live-node-filter'); } catch (_) {} });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    // Tag the window so we can detect a full page reload.
    await page.evaluate(() => { window.__live1110Marker = 'still-here'; });
    const urlBefore = page.url();
    await page.fill('#liveNodeFilterInput', '');
    await page.type('#liveNodeFilterInput', 'te', { delay: 30 });
    await page.waitForSelector('#liveNodeFilterDropdown:not(.hidden) .live-node-filter-option', { timeout: 5000 });
    await page.click('#liveNodeFilterDropdown .live-node-filter-option');
    // Window marker must survive (no reload).
    const marker = await page.evaluate(() => window.__live1110Marker);
    assert(marker === 'still-here', 'Page should not have reloaded after selecting a suggestion');
    // URL should not have navigated away from the live page.
    const urlAfter = page.url();
    assert(urlAfter.includes('#/live'), `URL should still target #/live, got ${urlAfter}`);
    // Filter should be active.
    const keys = await page.evaluate(() => (window._liveGetNodeFilterKeys ? window._liveGetNodeFilterKeys() : []));
    assert(Array.isArray(keys) && keys.length >= 1, `Expected an active filter key after click, got ${JSON.stringify(keys)}`);
  });

  await test('#1110 Live node filter does not navigate or reload on Enter', async () => {
    await page.goto(BASE + '#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    await page.evaluate(() => { try { localStorage.removeItem('live-node-filter'); } catch (_) {} });
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveNodeFilterInput', { timeout: 10000 });
    await page.evaluate(() => { window.__live1110Marker2 = 'still-here'; });
    const urlBefore = page.url();
    await page.fill('#liveNodeFilterInput', 'te');
    await page.focus('#liveNodeFilterInput');
    await page.keyboard.press('Enter');
    await page.waitForTimeout(200);
    const marker = await page.evaluate(() => window.__live1110Marker2);
    assert(marker === 'still-here', 'Enter on filter input must not reload the page');
    assert(page.url() === urlBefore || page.url().includes('#/live'),
      `URL should not navigate away, got ${page.url()} (was ${urlBefore})`);
  });

  // Issue #1221: VCR LED clock must sit in-row with VCR playback controls
  // (same flex container) and must be fully visible — not clipped — on a
  // 375x800 mobile viewport. It must also be visibly smaller than desktop.
  await test('#1221 VCR LED clock in-row with controls and unclipped on mobile', async () => {
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto(BASE + '/#/live', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#vcrBar', { timeout: 10000 });
    await page.waitForSelector('#vcrLcdCanvas', { timeout: 10000 });
    const m = await page.evaluate(() => {
      const bar  = document.getElementById('vcrBar');
      const lcd  = document.querySelector('.vcr-lcd');
      const ctrl = document.querySelector('.vcr-controls');
      const lcdR = lcd.getBoundingClientRect();
      const ctrlR = ctrl.getBoundingClientRect();
      return {
        lcdInBar: bar.contains(lcd),
        sharedParent: lcd.parentElement === ctrl.parentElement,
        lcd:  { left: lcdR.left, right: lcdR.right, top: lcdR.top, bottom: lcdR.bottom, width: lcdR.width },
        ctrl: { top: ctrlR.top, bottom: ctrlR.bottom },
        vw: window.innerWidth, vh: window.innerHeight,
      };
    });
    assert(m.lcdInBar, '#1221: LCD clock must live inside .vcr-bar');
    assert(m.sharedParent, '#1221: LCD clock and .vcr-controls must share a parent (one flex row container)');
    assert(m.lcd.left >= 0, `#1221: LCD clipped on left (left=${m.lcd.left})`);
    assert(m.lcd.right <= m.vw, `#1221: LCD clipped on right (right=${m.lcd.right}, vw=${m.vw})`);
    assert(m.lcd.top  >= 0, `#1221: LCD clipped on top (top=${m.lcd.top})`);
    assert(m.lcd.bottom <= m.vh, `#1221: LCD clipped on bottom (bottom=${m.lcd.bottom}, vh=${m.vh})`);
    // In-row check: LCD and controls must vertically overlap (same row in the flex layout).
    const overlaps = !(m.lcd.bottom <= m.ctrl.top || m.lcd.top >= m.ctrl.bottom);
    assert(overlaps, `#1221: LCD not in same row as controls (lcd y=[${m.lcd.top},${m.lcd.bottom}], ctrl y=[${m.ctrl.top},${m.ctrl.bottom}])`);
    // Mobile scale: LCD must be smaller than desktop baseline (.vcr-lcd min-width is 110px on desktop).
    assert(m.lcd.width < 100, `#1221: LCD should be scaled down on mobile (got ${m.lcd.width}px, expected <100)`);
    await page.setViewportSize({ width: 1280, height: 800 });
  });

  // Issue #1220: On mobile (≤640px), the MESH LIVE panel must NOT render
  // as ~200px of empty chrome. When the body+controls are collapsed it
  // should be a compact strip (≤ 60px tall) sharing one row with the
  // count badge + toggle buttons. When the body is expanded it must
  // contain actual feed/stat content (header ≥ 100px). The bug state
  // (panel 100–200px tall while both bodies are display:none) is what
  // we forbid.
  await test('#1220 Live header is not ~200px of empty chrome on mobile (collapsed = ≤60px)', async () => {
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#liveHeader', { timeout: 10000 });
    await page.waitForTimeout(600);
    const m = await page.evaluate(() => {
      const header = document.getElementById('liveHeader');
      const body = document.getElementById('liveHeaderBody');
      const ctrlsBody = document.getElementById('liveControlsBody');
      const r = header.getBoundingClientRect();
      const bodyVisible = body && getComputedStyle(body).display !== 'none';
      const ctrlsVisible = ctrlsBody && getComputedStyle(ctrlsBody).display !== 'none';
      return { height: r.height, bodyVisible, ctrlsVisible };
    });
    // Cleanup viewport for downstream tests.
    await page.setViewportSize({ width: 1280, height: 720 });
    const anyBodyOpen = m.bodyVisible || m.ctrlsVisible;
    if (anyBodyOpen) {
      // Expanded state: chrome is justified by visible content.
      assert(m.height >= 60,
        `#1220: when a panel body is expanded the header must show content (got ${m.height}px)`);
    } else {
      // Collapsed state: must NOT be the empty-chrome middle state.
      assert(m.height <= 60,
        `#1220: collapsed mobile header must be ≤60px (got ${m.height}px of empty chrome)`);
    }
  });

  // Issue #1243: On mobile (≤640px), the QR code on the node detail page must
  // overlay the map semi-transparently (matching desktop behavior), not render
  // as its own ~250px-tall panel below the map.
  await test('#1243 Node detail mobile QR overlays map semi-transparently (desktop parity)', async () => {
    await page.setViewportSize({ width: 375, height: 800 });
    // Find a node with location data so the map renders.
    await page.goto(BASE + '#/nodes', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#nodesBody tr[data-key]', { timeout: 10000 });
    // Fetch nodes JSON to pick one with lat/lon.
    const pubkey = await page.evaluate(async () => {
      const r = await fetch('/api/nodes');
      const j = await r.json();
      const arr = Array.isArray(j) ? j : (j.nodes || []);
      const withLoc = arr.find(n => n.lat != null && n.lon != null && n.public_key);
      return withLoc ? withLoc.public_key : null;
    });
    assert(pubkey, '#1243: need at least one node with lat/lon in fixture/api');
    await page.goto(BASE + '#/nodes/' + encodeURIComponent(pubkey), { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.node-fullscreen', { timeout: 10000 });
    await page.waitForSelector('#nodeFullQrCode svg', { timeout: 10000 });
    await page.waitForTimeout(400); // let leaflet + qr settle
    const m = await page.evaluate(() => {
      const qrWrap = document.querySelector('.node-qr-wrap');
      const mapWrap = document.querySelector('.node-map-wrap');
      if (!qrWrap || !mapWrap) return { err: 'missing wrap elements' };
      const qrR = qrWrap.getBoundingClientRect();
      const mapR = mapWrap.getBoundingClientRect();
      const cs = getComputedStyle(qrWrap);
      // Parse bg-color alpha (rgba(r,g,b,a) or rgb(r,g,b))
      let alpha = 1;
      const bg = cs.backgroundColor || '';
      const m1 = bg.match(/rgba?\(([^)]+)\)/);
      if (m1) {
        const parts = m1[1].split(',').map(s => s.trim());
        if (parts.length === 4) alpha = parseFloat(parts[3]);
        else if (parts.length === 3) alpha = 1;
      }
      const overlaps = !(qrR.right <= mapR.left || qrR.left >= mapR.right ||
                        qrR.bottom <= mapR.top || qrR.top >= mapR.bottom);
      return {
        position: cs.position,
        bg, alpha,
        qr: { l: qrR.left, t: qrR.top, r: qrR.right, b: qrR.bottom, w: qrR.width, h: qrR.height },
        map: { l: mapR.left, t: mapR.top, r: mapR.right, b: mapR.bottom, w: mapR.width, h: mapR.height },
        overlaps,
      };
    });
    assert(!m.err, '#1243: ' + m.err);
    assert(m.position === 'absolute' || m.position === 'fixed',
      `#1243: QR wrap must be position:absolute|fixed on mobile (got ${m.position}); qr=${JSON.stringify(m.qr)} map=${JSON.stringify(m.map)}`);
    assert(m.overlaps,
      `#1243: QR must overlap map canvas on mobile; qr=${JSON.stringify(m.qr)} map=${JSON.stringify(m.map)}`);
    assert(m.alpha < 1,
      `#1243: QR background must be semi-transparent (alpha<1) on mobile; bg=${m.bg}`);
    await page.setViewportSize({ width: 1280, height: 800 });
  });

  // Issue #1270: The Prefix Tool's Network Overview must report
  // CONFIGURED-hash-size repeater counts (the operational truth) as the
  // primary number for each tier, agreeing with the Hash Stats tab's
  // "By Repeaters" panel. The math-only "unique slices of every pubkey"
  // number is allowed only as a secondary/educational stat. Before the
  // fix, Prefix Tool showed "168 / 65536" for 2-byte while Hash Stats
  // showed only 20 repeaters actually configured for 2-byte hashing.
  await test('#1270 Prefix Tool primary counts match Hash Stats By Repeaters', async () => {
    // 1) Read configured-by-hash-size counts straight from the API
    //    (this is what the Hash Stats tab renders).
    const distByRepeaters = await page.evaluate(async () => {
      const r = await fetch('/api/analytics/hash-sizes');
      const j = await r.json();
      return j.distributionByRepeaters || {};
    });
    const expected = {
      1: Number(distByRepeaters['1'] || 0),
      2: Number(distByRepeaters['2'] || 0),
      3: Number(distByRepeaters['3'] || 0),
    };

    // 2) Visit the Prefix Tool tab, open Network Overview, scrape
    //    the primary stat values for each tier.
    await page.goto(`${BASE}/#/analytics?tab=prefix-tool`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#ptOverview', { timeout: 15000 });
    // Open the overview accordion if collapsed.
    await page.evaluate(() => {
      const body = document.getElementById('ptOverviewBody');
      if (body && getComputedStyle(body).display === 'none') {
        document.getElementById('ptOverviewToggle').click();
      }
    });
    await page.waitForSelector('[data-pt-configured="1"]', { timeout: 5000 });
    const got = await page.evaluate(() => {
      const read = (b) => {
        const el = document.querySelector(`[data-pt-configured="${b}"]`);
        return el ? Number(el.getAttribute('data-value')) : null;
      };
      return { 1: read(1), 2: read(2), 3: read(3) };
    });

    assert(got[1] === expected[1],
      `#1270 1-byte: prefix-tool shows ${got[1]}, hash-sizes API shows ${expected[1]}`);
    assert(got[2] === expected[2],
      `#1270 2-byte: prefix-tool shows ${got[2]}, hash-sizes API shows ${expected[2]}`);
    assert(got[3] === expected[3],
      `#1270 3-byte: prefix-tool shows ${got[3]}, hash-sizes API shows ${expected[3]}`);
  });

  await test('Live page: Area dropdown items have transparent background to prevent unreadable text', async () => {
    await page.goto(`${BASE}/#/live`);
    await page.waitForTimeout(1000);
    // Expand the cog menu first
    const cog = await page.$('#liveControlsToggle');
    if (cog) {
      const expanded = await page.$eval('#liveControlsToggle', el => el.getAttribute('aria-expanded') === 'true');
      if (!expanded) await cog.click();
      await page.waitForTimeout(500);
    }
    // Click the area filter dropdown trigger on the live page
    const trigger = await page.$('#liveAreaFilter .region-dropdown-trigger');
    if (trigger) {
      await trigger.click();
      await page.waitForSelector('.region-dropdown-item', { state: 'attached', timeout: 2000 });
      const bg = await page.evaluate(() => {
        const item = document.querySelector('.region-dropdown-item');
        return item ? window.getComputedStyle(item).backgroundColor : null;
      });
      assert(bg === 'rgba(0, 0, 0, 0)' || bg === 'transparent',
        `Expected dropdown item background to be transparent, got ${bg}`);
    }
  });

  // === Live page Fullscreen tests (#1532) ===
  await test('Live page: Fullscreen hides unpinned nav and live-header', async () => {
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1000);
    
    // Ensure we are not pinned
    await page.evaluate(() => localStorage.setItem('live-nav-pinned', 'false'));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1000);

    const isFullscreen = await page.evaluate(() => document.body.classList.contains('live-fullscreen'));
    if (isFullscreen) {
      await page.click('#liveFullscreenToggle');
      await page.waitForTimeout(500);
    }

    // Enter fullscreen
    await page.click('#liveFullscreenToggle');
    await page.waitForTimeout(500);

    // Verify fullscreen class is on body
    assert(await page.evaluate(() => document.body.classList.contains('live-fullscreen')), 'Body should have live-fullscreen class');

    // Verify top nav is hidden
    const navHidden = await page.evaluate(() => {
      const nav = document.querySelector('.top-nav');
      return window.getComputedStyle(nav).display === 'none';
    });
    assert(navHidden, 'Top nav should be hidden in fullscreen when unpinned');

    // Verify live header body is hidden
    const headerBodyHidden = await page.evaluate(() => {
      const headerBody = document.querySelector('.live-header-body');
      return !headerBody || window.getComputedStyle(headerBody).display === 'none';
    });
    assert(headerBodyHidden, 'Live header body should be hidden in fullscreen');

    // Verify stats row is visible
    const statsVisible = await page.evaluate(() => {
      const stats = document.querySelector('.live-stats-row');
      return stats && window.getComputedStyle(stats).display !== 'none';
    });
    assert(statsVisible, 'Live stats row should be visible in fullscreen');

    // Exit fullscreen
    await page.click('#liveFullscreenToggle');
    await page.waitForTimeout(500);
    
    const navVisible = await page.evaluate(() => {
      const nav = document.querySelector('.top-nav');
      return window.getComputedStyle(nav).display !== 'none';
    });
    assert(navVisible, 'Top nav should be visible again after exiting fullscreen');
  });

  // === Live page Controls Cog tests (#1532) ===
  await test('Live page: Controls cog persistence across reloads', async () => {
    // Clear state first
    await page.evaluate(() => localStorage.removeItem('live-controls-expanded'));
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(1000);

    // Expand the cog menu
    const cog = await page.$('#liveControlsToggle');
    if (cog) {
      let isExpanded = await page.$eval('#liveControls', el => el.classList.contains('is-expanded'));
      if (!isExpanded) {
        await cog.click();
        await page.waitForTimeout(500);
      }
      
      // Verify it's expanded
      isExpanded = await page.$eval('#liveControls', el => el.classList.contains('is-expanded'));
      assert(isExpanded, 'Controls should have is-expanded class after clicking cog');
      
      // Reload page and verify persistence
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(1000);
      
      // Should STILL be expanded
      isExpanded = await page.$eval('#liveControls', el => el.classList.contains('is-expanded'));
      assert(isExpanded, 'Controls should persist is-expanded class across reload');

      // Click it again, it should immediately close
      await page.click('#liveControlsToggle');
      await page.waitForTimeout(500);
      isExpanded = await page.$eval('#liveControls', el => el.classList.contains('is-expanded'));
      assert(!isExpanded, 'Controls should collapse on the first click after a reload');
    }
  });

  await test('#1528 .vcr-scope-btn.active background tracks --accent-strong (token swap, not blue literal)', async () => {
    // M4 #1668 swapped this rule from --accent-bg → --accent-strong to clear an
    // AA contrast BLOCKER (2.98:1 on the wash). Both background and border now
    // consume --accent-strong, so the test overrides that single token and
    // asserts both properties follow it. Intent is unchanged: prove the rule
    // tracks a token, not a hardcoded rgba(59,130,246,...) literal.
    await page.goto(`${BASE}/#/live`, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.vcr-scope-btn.active', { timeout: 8000 });
    const result = await page.evaluate(() => {
      const el = document.querySelector('.vcr-scope-btn.active');
      // Override --accent-strong with a clearly non-blue sentinel. Use !important
      // so we beat any customizer-injected :root override.
      document.documentElement.style.setProperty('--accent-strong', 'rgb(255, 0, 0)', 'important');
      const bg = window.getComputedStyle(el).backgroundColor;
      const border = window.getComputedStyle(el).borderColor;
      document.documentElement.style.removeProperty('--accent-strong');
      return { bg, border };
    });
    // Both background and border should reflect our sentinel red, not blue.
    assert(/^rgb\(255,\s*0,\s*0\)/.test(result.bg),
      `.vcr-scope-btn.active bg should track --accent-strong, got ${result.bg}`);
    assert(/^rgb\(255,\s*0,\s*0\)/.test(result.border),
      `.vcr-scope-btn.active border should track --accent-strong, got ${result.border}`);
  });

  await browser.close();

  // Summary
  const skipped = results.filter(r => r.skipped).length;
  const passed = results.filter(r => r.pass && !r.skipped).length;
  const failed = results.filter(r => !r.pass).length;
  console.log(`\n${passed}/${results.length} tests passed${skipped ? `, ${skipped} skipped` : ''}${failed ? `, ${failed} failed` : ''}`);
  process.exit(failed > 0 ? 1 : 0);
}

run().catch(err => {
  console.error('Fatal error:', err);
  process.exit(1);
});
