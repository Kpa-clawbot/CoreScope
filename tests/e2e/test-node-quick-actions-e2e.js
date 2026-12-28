'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:3000';
assert.ok(['localhost', '127.0.0.1', '[::1]'].includes(new URL(BASE).hostname), 'Use a local fixture server');
const surfaces = [
  { name: 'desktop-full', width: 1400, selector: '#nodeFullBody', full: true },
  { name: 'desktop-side', width: 1400, selector: '#nodesRight' },
  { name: 'tablet-slide-over', width: 820, selector: '.slide-over-content' },
  { name: 'phone-full', width: 390, selector: '#nodeFullBody', full: true, touch: true },
];
let passed = 0, failed = 0;
async function test(name, run) {
  try { await run(); passed++; console.log('PASS ' + name); }
  catch (error) { failed++; console.error('FAIL ' + name + ': ' + error.message); }
}

(async () => {
  const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const requestContext = await browser.newContext();
    const response = await requestContext.request.get(BASE + '/api/nodes?limit=1');
    assert.ok(response.ok(), 'fixture nodes API succeeds');
    const node = (await response.json()).nodes[0];
    assert.ok(node && node.public_key, 'fixture must contain a node');
    const detailResponse = await requestContext.request.get(BASE + '/api/nodes/' + encodeURIComponent(node.public_key));
    assert.ok(detailResponse.ok(), 'fixture detail API succeeds');
    const detail = await detailResponse.json();
    assert.ok(detail.node, 'actual detail response has a node field');
    await requestContext.close();

    async function open(surface, overrides = {}, list = null) {
      const ctx = await browser.newContext({
        viewport: { width: surface.width, height: 900 },
        hasTouch: !!surface.touch, isMobile: surface.mobile == null ? !!surface.touch : surface.mobile,
      });
      await ctx.addInitScript(() => {
        localStorage.setItem('meshcore-time-window', '60');
        localStorage.setItem('map-view', JSON.stringify({ lat: 40, lng: -80, zoom: 3 }));
      });
      const page = await ctx.newPage();
      page.setDefaultTimeout(10000);
      page.setDefaultNavigationTimeout(30000); // index.html loads vendor scripts from a CDN
      const current = { ...detail.node, lat: 12.5, lon: 34.5, ...overrides };
      const nodes = list || [current];
      // Preserve the live API shape, replacing just the chosen node so edge
      // cases are deterministic; all application scripts and routing are real.
      await page.route(url => url.pathname === '/api/nodes', route => route.fulfill({ json: {
        nodes, total: nodes.length, has_more: false,
        counts: { repeaters: nodes.length, rooms: 0, companions: 0, sensors: 0 },
      } }));
      await page.route(url => url.pathname === '/api/nodes/' + encodeURIComponent(node.public_key),
        route => route.fulfill({ json: { ...detail, node: current } }));
      await page.goto(BASE + '/#/nodes' + (surface.full ? '/' + encodeURIComponent(node.public_key) : ''), { waitUntil: 'domcontentloaded' });
      // Let the startup theme settle before testing a specific interaction.
      await page.waitForFunction(() => window.SITE_CONFIG && window.SITE_CONFIG.timestamps && _themeRefreshTimer === null);
      if (list) return { ctx, page }; // Let the test choose the first row.
      if (!surface.full) await page.locator('#nodesBody tr[data-action="select"]').first().click();
      const host = page.locator(surface.selector);
      const existing = surface.name === 'tablet-slide-over'
        ? host.getByRole('link', { name: 'Open full detail →', exact: true })
        : host.getByRole('link', { name: 'Analytics', exact: true });
      await existing.waitFor({ state: 'visible' });
      return { ctx, page, host, current };
    }

    async function checkCopyFeedback(surface) {
      const { ctx, page, host, current } = await open(surface);
      try {
        const now = Date.now();
        await page.clock.install({ time: new Date(now - 60000) });
        await page.clock.pauseAt(new Date(now));
        const full = host.locator('#copyUrlBtn');
        const short = host.locator('#copyShortUrlBtn');
        const prefix = new URL(BASE).origin + '/#/nodes/';
        const click = button => button.evaluateHandle(btn => {
          let request;
          window.copyToClipboard = (url, success, fail) => { request = { url, success, fail }; };
          btn.click();
          return request;
        });
        const succeed = request => request.evaluate(copy => copy.success());
        const label = async button => (await button.innerText()).trim();

        for (const [button, other, original, key] of [
          [full, short, 'Copy URL', encodeURIComponent(current.public_key)],
          [short, full, 'Copy short URL', current.public_key.slice(0, 8)],
        ]) {
          const icon = button.locator('svg use');
          const originalIcon = await icon.getAttribute('href');
          const first = await click(button);
          assert.equal(await first.evaluate(copy => copy.url), prefix + key);
          await succeed(first);
          assert.equal(await label(button), 'Copied!');
          assert.match(await icon.getAttribute('href'), /#ph-check-circle$/);
          await page.clock.runFor(1200);
          const repeat = await click(button);
          await succeed(await click(other));
          await page.clock.runFor(100);
          await succeed(repeat);
          assert.equal(await label(other), 'Copied!', 'the two confirmations can overlap');
          await page.clock.runFor(1999);
          assert.equal(await label(button), 'Copied!', original + ' keeps its own confirmation');
          assert.notEqual(await label(other), 'Copied!');
          await page.clock.runFor(1);
          assert.equal(await label(button), original);
          assert.equal(await icon.getAttribute('href'), originalIcon, original + ' restores its own icon');

          const slow = await click(button);
          await succeed(await click(button));
          await page.clock.runFor(2000);
          await succeed(slow);
          assert.equal(await label(button), original, 'a late success cannot revive expired feedback');

          await succeed(await click(button));
          const pending = await click(button);
          assert.equal(await label(button), original, 'a pending attempt clears the previous success');
          const failed = await click(button);
          await failed.evaluate(copy => copy.fail?.());
          await succeed(pending);
          assert.equal(await label(button), original, 'an older success cannot mask a failed attempt');
        }
      } finally { await ctx.close(); }
    }

    for (const surface of surfaces.filter(s => s.full)) {
      await test('#2790 ' + surface.name + ' each URL button confirms only its latest copy for two seconds',
        () => checkCopyFeedback(surface));
    }

    for (const [issue, surface, delayed] of [
      ['#2707', surfaces[0], 'detail'],
      ['#2707', surfaces[0], 'paths'],
      ['#2707', surfaces[1], 'paths'],
      ['#2713', surfaces[0], 'neighbors'],
      ['#2713', surfaces[1], 'neighbors'],
    ]) {
      for (const fail of [false, true]) {
        await test(issue + ' ' + surface.name + ' ignores late ' + delayed + (fail ? ' failure' : ' success'), async () => {
          const previous = { ...detail.node, public_key: 'a'.repeat(64), name: 'Previous', lat: null, lon: null };
          const selected = { ...previous, public_key: 'b'.repeat(64), name: 'Selected' };
          const { ctx, page } = await open(surfaces[1], {}, [previous, selected]);
          try {
            await page.evaluate(({ previous, selected, delayed, fail }) => {
              const get = window.api;
              window.previousPathsRequested = false;
              window.api = (path, options) => {
                const node = [previous, selected].find(n => path.startsWith('/nodes/' + n.public_key));
                if (!node) return get(path, options);
                const kind = path === '/nodes/' + node.public_key ? 'detail' : path.split('/').pop();
                let data;
                if (kind === 'detail') {
                  data = { node };
                } else if (kind === 'paths') {
                  if (node === previous) window.previousPathsRequested = true;
                  const count = node === previous ? 3 : 7;
                  data = {
                    totalPaths: 1, totalTransmissions: count,
                    paths: [{ hops: [], count, lastSeen: node.last_seen, sampleHash: node.public_key }],
                  };
                } else if (kind === 'neighbors' && delayed === 'neighbors') {
                  const neighbor = (name, prefix, count, score) => ({
                    name, prefix, pubkey: prefix.repeat(32), role: 'repeater', count, score, last_seen: node.last_seen,
                  });
                  // Distinct row counts also expose a stale update to the heading.
                  const neighbors = node === previous
                    ? [neighbor('Previous neighbor', 'cc', 3, 0.6), neighbor('Other neighbor', 'dd', 2, 0.4)]
                    : [neighbor('Selected neighbor', 'ee', 7, 0.9)];
                  data = { node: node.public_key, neighbors };
                } else {
                  return Promise.resolve(null);
                }
                if (node !== previous || kind !== delayed) return Promise.resolve(data);
                return new Promise((resolve, reject) => {
                  window.finishPrevious = () => fail ? reject(new Error('Request failed')) : resolve(data);
                });
              };
            }, { previous, selected, delayed, fail });
            const select = key => surface.full
              ? page.evaluate(key => { location.hash = '#/nodes/' + key; }, key)
              : page.locator('#nodesBody tr[data-key="' + key + '"]').click();
            await select(previous.public_key);
            await page.waitForFunction(() => !!window.finishPrevious);
            await select(selected.public_key);
            const paths = page.locator(surface.full ? '#fullPathsSection' : '#pathsSection');
            const sample = paths.locator('a[href="#/packets/' + selected.public_key + '"]');
            await sample.waitFor();
            const neighbors = page.locator(surface.full ? '#node-neighbors' : '#panelNeighborsSection');
            if (delayed === 'neighbors') {
              await neighbors.getByRole('link', { name: 'Selected neighbor', exact: true }).waitFor();
            }
            await page.evaluate(() => {
              window.finishPrevious();
              return new Promise(requestAnimationFrame); // Drain the response and its promise handlers.
            });
            if (surface.full) assert.equal(await page.locator('.node-full-title').textContent(), selected.name);
            if (delayed === 'detail') assert.equal(await page.evaluate(() => window.previousPathsRequested), false);
            assert.match(await paths.locator('h4').textContent(), /7 transmissions/);
            assert.equal(await sample.count(), 1, 'the selected node keeps its example packet');
            if (delayed === 'neighbors') {
              assert.deepEqual(await neighbors.locator('tbody a').allTextContents(), ['Selected neighbor']);
              assert.equal(await neighbors.locator('h4').textContent(), 'Neighbors (1)');
            }
          } finally { await ctx.close(); }
        });
      }
    }

    for (const [surface, reading, expected] of [
      [surfaces[0], 0, '0 °C'],
      [surfaces[1], -12.5, '-12.5 °C'],
      [surfaces[2], 21.75, '21.75 °C'],
      [surfaces[3], 0, '0 °C'],
      [surfaces[0], null, null],
      [surfaces[1], 'invalid', null],
    ]) {
      await test('#2553 ' + surface.name + ' last reported temperature ' + reading, async () => {
        const { ctx, host } = await open(surface, { temperature_c: reading });
        try {
          const label = host.getByText('Last reported temperature', { exact: true });
          assert.equal(await label.count(), expected === null ? 0 : 1);
          if (expected !== null) {
            assert.equal(await label.evaluate(el => el.nextElementSibling.textContent.trim()), expected);
          }
        } finally { await ctx.close(); }
      });
    }

    async function importSettings(page, settings) {
      await page.evaluate(settings => {
        window._customizerV2.writeOverrides(settings);
        window._customizerV2.runPipeline();
      }, settings);
      await page.waitForFunction(() => _themeRefreshTimer === null);
    }

    for (const surface of [surfaces[0], surfaces[1]]) {
      await test('#2584 ' + surface.name + ' updates cached neighbor distances after Customize saves the unit', async () => {
        const { ctx, page } = await open(surfaces[1], {}, [detail.node]);
        try {
          await importSettings(page, { distanceUnit: 'km' });
          const key = detail.node.public_key;
          await page.route(url => url.pathname === '/api/nodes/' + key + '/neighbors', route => route.fulfill({ json: {
            node: key, neighbors: [{ name: 'Nearby', prefix: 'ee', pubkey: 'ee'.repeat(32), count: 7, score: 0.9, distance_km: 10 }],
          } }));
          if (surface.full) await page.evaluate(key => { location.hash = '#/nodes/' + key; }, key);
          else await page.locator('#nodesBody tr[data-key="' + key + '"]').click();
          const distance = page.locator(surface.selector + ' .neighbor-sort-table td[data-value="10"]');
          assert.equal(await distance.textContent(), '10.0 km');
          await page.locator('#customizeToggle').click();
          await page.locator('.cust-tab[data-tab="display"]').click();
          await page.locator('[data-cv2-select="distanceUnit"]').selectOption('mi');
          await page.waitForFunction(() => getDistanceUnit() === 'mi' && _themeRefreshTimer === null);
          assert.equal(await distance.textContent(), '6.2 mi');
        } finally { await ctx.close(); }
      });
    }

    await test('#2584 importing favorites and My Mesh updates stars, badges and pin order without replacing detail', async () => {
      const first = { ...detail.node, name: 'Selected' };
      const favorite = { ...first, name: 'Favorite', public_key: 'f'.repeat(64) };
      const mine = { ...first, name: 'Mine', public_key: 'e'.repeat(64) };
      const { ctx, page } = await open(surfaces[1], {}, [first, favorite, mine]);
      try {
        const rows = page.locator('#nodesBody tr[data-key]');
        await rows.first().click();
        const control = await page.locator('#nodesRight .node-packet-count-help').elementHandle();
        await control.focus();
        const names = () => rows.locator('strong').allTextContents();
        assert.deepEqual(await names(), ['Selected', 'Favorite', 'Mine']);
        await importSettings(page, { favorites: [favorite.public_key] });
        assert.deepEqual(await names(), ['Favorite', 'Selected', 'Mine']);
        assert.equal(await rows.first().locator('.fav-star').getAttribute('aria-pressed'), 'true');
        assert.ok(await control.evaluate(el => document.activeElement === el));
        const star = rows.locator('.fav-star[data-fav="' + favorite.public_key + '"]');
        await star.click();
        assert.equal(await star.getAttribute('aria-pressed'), 'false');
        await control.focus();
        await importSettings(page, { favorites: [favorite.public_key] });
        assert.equal(await star.getAttribute('aria-pressed'), 'true');
        await importSettings(page, { myNodes: [{ pubkey: mine.public_key }] });
        assert.deepEqual(await names(), ['Mine', 'Favorite', 'Selected']);
        assert.ok(await rows.first().locator('.claimed-badge').isVisible());
        assert.equal(await page.locator('#nodesBody tr.selected').getAttribute('data-key'), first.public_key);
        assert.ok(await control.evaluate(el => el.isConnected && document.activeElement === el));
      } finally { await ctx.close(); }
    });

    for (const surface of surfaces) {
      await test('#2584 ' + surface.name + ' applies role colors without replacing or refetching the selection', async () => {
        const { ctx, page, host, current } = await open(surface, { role: 'repeater' });
        try {
          const path = '/api/nodes/' + encodeURIComponent(current.public_key);
          const requests = [];
          page.on('request', request => {
            const url = new URL(request.url());
            if (url.pathname === path) requests.push('detail');
            if (url.pathname === path + '/health') requests.push('health');
          });
          // The tablet preview has a plain-text role and no packet count.
          const tablet = surface.name === 'tablet-slide-over';
          const target = host.locator(tablet ? '.node-detail-btn' : '.node-packet-count-help');
          await target.focus();
          const before = await target.evaluateHandle(control => {
            const row = document.querySelector('#nodesBody tr.selected');
            const badges = [...document.querySelectorAll('#nodeFullBody > .node-full-card:first-child .badge, .node-detail-role .badge, #nodesBody tr.selected .badge')]
              .filter(b => b.textContent === 'repeater');
            const style = document.createElement('span').style;
            window.ROLE_COLORS.repeater = '#cceeff';
            style.cssText = window.aaBadgeStyle(window.ROLE_COLORS.repeater);
            invalidateApiCache('/nodes');
            window.dispatchEvent(new Event('theme-refresh'));
            return { control, row, badges, bg: style.backgroundColor, fg: style.color };
          });
          // Full detail redraws asynchronously once its requests finish.
          await page.waitForFunction(({ control, badges, bg }) =>
            !control.isConnected || badges.every(b => getComputedStyle(b).backgroundColor === bg), before);
          if (surface.name === 'desktop-side') {
            const pill = page.locator('.node-count-pill').filter({ hasText: 'Repeaters' });
            assert.equal(await pill.evaluate(el => getComputedStyle(el).backgroundColor), 'rgb(204, 238, 255)');
          }
          // Server timestamp defaults can arrive after the selection is already visible.
          const heard = host.locator(':is(dt, td):text-is("Last Heard") + * .timestamp-text');
          assert.match(await heard.textContent(), / ago$/);
          const utc = await heard.evaluate(el => new Date(el.parentElement.dataset.nodeTime).toISOString());
          await page.evaluate(() => {
            window.SITE_CONFIG.timestamps = { defaultMode: 'absolute', timezone: 'utc', formatPreset: 'iso-seconds' };
            window.dispatchEvent(new Event('theme-refresh'));
          });
          assert.equal(await heard.textContent(), utc.replace('T', ' ').slice(0, -1));
          assert.match(await heard.getAttribute('title'), / ago$/);
          const state = await before.evaluate(({ control, row, badges, bg, fg }) => ({
            attached: control.isConnected,
            focused: document.activeElement === control,
            selected: row && row.isConnected && row.classList.contains('selected'),
            recolored: badges.filter(b => getComputedStyle(b).backgroundColor === bg && getComputedStyle(b).color === fg).length,
          }));
          assert.deepEqual({ ...state, requests }, {
            attached: true, focused: true, selected: surface.full ? null : true,
            recolored: surface.name === 'desktop-side' ? 2 : 1, requests: [],
          });
        } finally { await ctx.close(); }
      });

      await test('#2623 ' + surface.name + ' explains a past foreign advert', async () => {
        const { ctx, host } = await open(surface, { foreign: true });
        try {
          const label = host.getByText('Past foreign advert', { exact: true });
          assert.equal(await label.count(), 1, 'the historical flag appears once');
          assert.ok(await label.isVisible());
          assert.match(await label.evaluate(el => el.nextElementSibling.textContent), /outside the configured area/i);
        } finally { await ctx.close(); }
      });

      for (const destination of ['map', 'packets']) {
        await test(surface.name + ' opens ' + destination, async () => {
          const { ctx, page, host, current } = await open(surface);
          try {
            const label = destination === 'map' ? 'Open in Map' : 'View packets';
            const link = host.getByRole('link', { name: label, exact: true });
            assert.equal(await link.count(), 1, label + ' must be present');
            const rect = await link.boundingBox();
            assert.ok(rect && rect.width > 0 && rect.x >= 0 && rect.x + rect.width <= surface.width,
              label + ' fits within the viewport');
            if (surface.touch) assert.ok(rect.height >= 44 && rect.width >= 44, 'phone actions have a 44px touch target');
            if (process.env.SCREENSHOT_DIR && destination === 'map') {
              fs.mkdirSync(process.env.SCREENSHOT_DIR, { recursive: true });
              await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, surface.name + '.png'), animations: 'disabled' });
            }
            const regionBefore = await page.evaluate(() => localStorage.getItem('meshcore-region-filter'));
            const packetRequest = destination === 'packets'
              ? page.waitForRequest(request => {
                const url = new URL(request.url());
                return url.pathname === '/api/packets' && url.searchParams.get('node') === current.public_key;
              }) : null;
            // Native anchor keyboard behavior on desktop; actual tap on phone.
            const activate = async () => {
              if (surface.touch) await link.tap();
              else if (surface.name === 'desktop-full') { await link.focus(); await page.keyboard.press('Enter'); }
              else await link.click();
            };
            if (packetRequest) await Promise.all([packetRequest, activate()]);
            else await activate();
            await page.waitForURL(url => url.hash.startsWith('#/' + destination + '?'));
            const params = new URLSearchParams(new URL(page.url()).hash.split('?')[1]);
            assert.equal(params.get('node'), current.public_key);
            if (destination === 'map') {
              await page.locator('.leaflet-popup-content .map-popup').waitFor({ state: 'visible' });
              assert.ok((await page.locator('.leaflet-popup-content').innerText()).includes(current.name), 'selected node popup opens');
              const viewport = await page.evaluate(() => ({ center: window.__mc_map.getCenter(), zoom: window.__mc_map.getZoom() }));
              assert.ok(Math.abs(viewport.center.lat - current.lat) < .001 && Math.abs(viewport.center.lng - current.lon) < .001);
              assert.equal(viewport.zoom, 14);
            } else {
              await packetRequest;
              await page.locator('#fNode').waitFor({ state: 'attached' });
              if (surface.touch) await page.getByRole('button', { name: 'Filters ▾', exact: true }).tap();
              await page.locator('#fNode').waitFor({ state: 'visible' });
              assert.equal(await page.locator('#fNode').inputValue(), current.public_key.slice(0, 8));
              assert.equal(await page.evaluate(() => localStorage.getItem('meshcore-time-window')), '60');
            }
            assert.equal(new URL(page.url()).hash.split('?')[0], '#/' + destination, 'closing the detail must preserve the destination');
            assert.equal(await page.evaluate(() => localStorage.getItem('meshcore-region-filter')), regionBefore);
          } finally { await ctx.close(); }
        });
      }
    }

    for (const surface of [surfaces[0], surfaces[1]]) {
      for (const label of ['Analytics', 'Reach']) {
        await test(surface.name + ' preserves ' + label, async () => {
          const { ctx, page, host, current } = await open(surface);
          try {
            await host.getByRole('link', { name: label, exact: true }).click();
            const destination = '#/nodes/' + encodeURIComponent(current.public_key) + '/' + label.toLowerCase();
            await page.waitForURL(url => url.hash === destination);
            await page.waitForFunction(expected => currentPage === expected, 'node-' + label.toLowerCase());
            assert.equal(new URL(page.url()).hash, destination);
          } finally { await ctx.close(); }
        });
      }
    }
    for (const method of ['Escape', 'backdrop']) {
      await test('tablet preview ' + method + ' returns to the list', async () => {
        const { ctx, page } = await open(surfaces[2]);
        try {
          if (method === 'Escape') await page.keyboard.press('Escape');
          else await page.locator('.slide-over-backdrop').click({ position: { x: 20, y: 400 } });
          await page.locator('.slide-over-panel').waitFor({ state: 'detached' });
          assert.equal(new URL(page.url()).hash, '#/nodes');
          assert.ok(await page.locator('#nodesBody tr[data-action="select"]').count());
        } finally { await ctx.close(); }
      });
    }
    await test('desktop preview Details still opens full detail', async () => {
      const { ctx, page, host, current } = await open(surfaces[1]);
      try {
        await host.locator('.node-detail-btn').click();
        await page.locator('#nodeFullBody').getByRole('link', { name: 'Analytics', exact: true }).waitFor();
        assert.equal(new URL(page.url()).hash, '#/nodes/' + encodeURIComponent(current.public_key));
      } finally { await ctx.close(); }
    });
    await test('tablet preview opens full detail without losing its hash', async () => {
      const { ctx, page, host, current } = await open(surfaces[2]);
      try {
        await host.getByRole('link', { name: 'Open full detail →', exact: true }).click();
        await page.locator('.slide-over-panel').waitFor({ state: 'detached' });
        await page.locator('#nodeFullBody').getByRole('link', { name: 'Analytics', exact: true }).waitFor();
        assert.equal(new URL(page.url()).hash, '#/nodes/' + encodeURIComponent(current.public_key));
        await page.getByRole('button', { name: 'Back to nodes', exact: true }).click();
        await page.locator('#nodesBody tr[data-action="select"]').waitFor();
        assert.equal(new URL(page.url()).hash, '#/nodes');
      } finally { await ctx.close(); }
    });
    await test('touch tablet actions have separate 44px targets', async () => {
      const { ctx, page, host } = await open({ ...surfaces[2], touch: true, mobile: false });
      try {
        assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), true);
        await host.evaluate(element => Promise.all(element.closest('.slide-over-panel').getAnimations().map(animation => animation.finished)));
        const labels = ['Open full detail →', 'Open in Map', 'View packets'];
        const bounds = [];
        for (const label of labels) {
          const rect = await host.getByRole('link', { name: label, exact: true }).boundingBox();
          assert.ok(rect, label + ' must be visible');
          bounds.push({ label, ...rect });
        }
        console.log('TABLET_ACTION_BOUNDS ' + JSON.stringify(bounds));
        if (process.env.SCREENSHOT_DIR) {
          fs.mkdirSync(process.env.SCREENSHOT_DIR, { recursive: true });
          await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, 'tablet-touch-actions.png'), animations: 'disabled' });
        }
        for (let i = 0; i < bounds.length; i++) {
          for (let j = i + 1; j < bounds.length; j++) {
            const a = bounds[i], b = bounds[j];
            const overlap = Math.max(0, Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x)) *
              Math.max(0, Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y));
            assert.equal(overlap, 0, a.label + ' overlaps ' + b.label + ' by ' + overlap + 'px²');
          }
        }
        for (const rect of bounds) assert.ok(rect.width >= 44 && rect.height >= 44, rect.label + ' must have a 44px touch target');
      } finally { await ctx.close(); }
    });
    for (const surface of [surfaces[0], surfaces[1], surfaces[2], surfaces[3]]) {
      for (const coords of [{ lat: null }, { lat: '12north' }, { lon: 181 }]) {
        await test(surface.name + ' suppresses Map for ' + JSON.stringify(coords), async () => {
          const { ctx, host } = await open(surface, coords);
          try {
            assert.equal(await host.getByRole('link', { name: 'Open in Map', exact: true }).count(), 0);
            assert.equal(await host.getByRole('link', { name: 'View packets', exact: true }).count(), 1);
          } finally { await ctx.close(); }
        });
      }
    }
    await test('zero coordinates override the saved map viewport', async () => {
      const { ctx, page, host } = await open(surfaces[3], { lat: 0, lon: 0 });
      try {
        const link = host.getByRole('link', { name: 'Open in Map', exact: true });
        assert.equal(await link.count(), 1);
        await link.tap();
        await page.waitForFunction(() => window.__mc_map && document.getElementById('leaflet-map'));
        const viewport = await page.evaluate(() => ({ center: window.__mc_map.getCenter(), zoom: window.__mc_map.getZoom() }));
        assert.ok(Math.abs(viewport.center.lat) < .001 && Math.abs(viewport.center.lng) < .001);
        assert.equal(viewport.zoom, 14);
      } finally { await ctx.close(); }
    });
    await test('hostile identifiers stay inside the node query parameter', async () => {
      const key = 'node" onfocus="bad &/?#%\'<value>';
      const { ctx, page, host } = await open(surfaces[0], { public_key: key });
      try {
        for (const label of ['Open in Map', 'View packets']) {
          const link = host.getByRole('link', { name: label, exact: true });
          assert.equal(await link.count(), 1);
          const attrs = await link.evaluate(element => ({ href: element.getAttribute('href'), injected: element.hasAttribute('onfocus') }));
          assert.equal(new URLSearchParams(attrs.href.split('?')[1]).get('node'), key);
          assert.equal(attrs.injected, false);
        }
        await host.getByRole('link', { name: 'View packets', exact: true }).click();
        await page.waitForURL(url => url.hash.startsWith('#/packets?'));
        assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('node'), key);
      } finally { await ctx.close(); }
    });
  } finally { await browser.close(); }
  console.log(`${passed} passed, ${failed} failed`);
  process.exitCode = failed ? 1 : 0;
})().catch(error => { console.error(error); process.exitCode = 1; });
