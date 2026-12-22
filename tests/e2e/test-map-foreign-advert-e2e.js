/* #730: expose the stored foreign-advert flag without claiming a current location.
 * Uses the real map with synthetic API responses, like test-map-estimated-e2e.js.
 * Run against a local fixture server: BASE_URL=http://localhost:13581 node tests/e2e/test-map-foreign-advert-e2e.js
 */
'use strict';
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const path = require('node:path');
const fs = require('node:fs');
const BASE = process.env.BASE_URL || 'http://localhost:13581';
const keys = ['aa', 'bb', 'cc', 'dd'].map(prefix => prefix + '0'.repeat(62));
const explanation = 'An advert from this node was flagged outside the configured area at ingestion.';
const limitation = 'This historical flag does not indicate its current location.';
let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}

async function markerElement(page, key) {
  const handle = await page.evaluateHandle(key => window.fixtureMarker(key)?.getElement(), key);
  const element = handle.asElement();
  assert.ok(element, 'expected a rendered node marker');
  await element.evaluate((el, key) => { el.dataset.fixtureNode = key; }, key);
  await handle.dispose();
  return page.locator('[data-fixture-node="' + key + '"]');
}

async function checkFlags(page, expected) {
  for (let i = 0; i < 3; i++) {
    const marker = await markerElement(page, keys[i]);
    const actual = await marker.evaluate(el => ({
      warning: !!el.querySelector('.map-foreign-indicator'),
      title: el.title,
      role: el.getAttribute('role'),
      tabindex: el.getAttribute('tabindex'),
    }));
    assert.equal(actual.warning, expected[i], 'visible warning for fixture node ' + i);
    assert.equal(actual.title.includes(explanation), expected[i], 'historical marker title for fixture node ' + i);
    assert.equal(actual.role, 'button', 'marker keeps its keyboard role');
    assert.equal(actual.tabindex, '0', 'marker stays keyboard focusable');
    if (expected[i]) {
      assert.match(actual.title, /historical flag/i);
      assert.match(actual.title, /current location/i);
      assert.ok(actual.title.includes(limitation), 'marker title explicitly denies a current-location inference');
    }
  }
  assert.equal(await page.getByRole('button', { name: /Foreign advert flag/ }).count(), expected.filter(Boolean).length, 'flagged markers have accessible names');
  assert.equal(await page.evaluate(key => !!window.fixtureMarker(key), keys[3]), false, 'a flagged node without GPS must not acquire a marker');
}

async function toggle(page, id, checked) {
  await page.evaluate(({ id, checked }) => {
    const el = document.getElementById(id);
    if (el.checked !== checked) el.click();
  }, { id, checked });
}

async function revisitMap(page, navigate) {
  const oldMap = await page.locator('#leaflet-map').elementHandle();
  await navigate();
  await oldMap.waitForElementState('hidden');
  await page.waitForSelector('#leaflet-map[data-loaded="true"]');
}

async function scenario(browser, width, theme) {
  const context = await browser.newContext({ viewport: { width, height: 900 }, colorScheme: theme });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  const errors = [], requests = [];
  page.on('pageerror', error => errors.push(error.message));
  let nodes = keys.map((public_key, i) => ({
    public_key, name: i ? 'Fixture ' + i : 'Flagged <b>fixture</b>', role: 'repeater',
    lat: i === 3 ? 0 : 51 + i * 0.0001, lon: i === 3 ? 0 : 5 + i * 0.0001,
    last_seen: new Date().toISOString(), hash_size: 1, advert_count: i + 2,
    scope_config_state: 'full', multi_byte_status: 'confirmed',
    ...(i === 2 ? {} : { foreign: i !== 1 }),
  }));
  const recent = nodes[0].last_seen;
  const old = new Date(Date.now() - 45 * 86400000).toISOString();
  nodes[0].last_seen = old;
  const mapHash = '#/map?theme=' + theme;
  const sharedHash = mapHash + '&foreign=true';
  const west = 'West & River';
  let testingFilter = true;
  let includeObserver = true;
  let socket;
  await page.routeWebSocket('**', ws => { socket = ws; });
  await page.addInitScript(() => {
    if (location.protocol === 'about:') return;
    localStorage.setItem('meshcore-map-clustering', 'false');
    localStorage.setItem('meshcore-map-heatmap', 'true');
    // Live refresh is throttled to one per 5 minutes; refresh at once so each ADVERT below
    // still has to cause exactly one bulk node fetch.
    window.__mc_advertRefreshMs = 0;
    window.addEventListener('theme-refresh', () => { window.fixtureThemeReady = true; });
  });
  // Map tiles are unrelated to the flag and must not require an external API key.
  await page.route('https://*.basemaps.cartocdn.com/**', route => route.fulfill({
    contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256"/>',
  }));
  function serveApi(route) {
    const url = new URL(route.request().url());
    requests.push(url.pathname);
    const json = body => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
    if (url.pathname === '/api/nodes') {
      const codes = url.searchParams.get('region')?.split(',');
      const area = url.searchParams.get('area');
      const age = /^(\d+)([hd])$/.exec(url.searchParams.get('lastHeard'));
      const since = age ? Date.now() - Number(age[1]) * (age[2] === 'd' ? 86400000 : 3600000) : -Infinity;
      const rows = nodes.filter((n, i) => Date.parse(n.last_seen) > since &&
        (!codes || codes.includes(['OAK', 'SJC', 'SJC', 'SFO'][i])) &&
        (area === west ? [1, 3].includes(i) : area !== 'east' || i === 2));
      return json({ nodes: rows, total: rows.length, has_more: false, counts: { repeaters: rows.length } });
    }
    if (url.pathname === '/api/config/regions') return json({ SJC: 'South', SFO: 'North', OAK: 'East' });
    if (url.pathname === '/api/config/areas') return json([{ key: west, label: 'West river' }, { key: 'east', label: 'East' }]);
    if (url.pathname === '/api/nodes/bulk-health') return json([]);
    // Let a WS advert exercise loadNodes immediately, without the normal list TTL.
    if (url.pathname === '/api/config/cache') return json({ nodeList: 0, observers: 0 });
    if (url.pathname === '/api/stats') return json({ totalPackets: 0, totalNodes: nodes.length, totalObservers: 1 });
    if (url.pathname === '/api/observers') {
      const observers = includeObserver ? [{ id: keys[0], name: 'Fixture observer', lat: 51, lon: 5 }] : [];
      if (testingFilter) observers.push({ id: 'observer-only', name: 'Observer only', lat: 51, lon: 5 });
      return json({ observers });
    }
    if (url.pathname === '/api/nodes/reported') return json({ nodes: [{
      pubkey: 'ee'.repeat(32), name: 'Reported only', estimate: { lat: 51, lon: 5, radius_m: 500 },
    }] });
    if (url.pathname === '/api/config/map') return json({ center: [51, 5], zoom: 16 });
    return json({});
  }
  await page.route('**/api/**', serveApi);
  await page.goto(BASE + '/#/analytics?tab=nodes&theme=' + theme, { waitUntil: 'domcontentloaded', timeout: 30000 });
  await page.waitForFunction(() => window.fixtureThemeReady);
  await step(width + 'px ' + theme + ': analytics lists flagged nodes even without GPS', async () => {
    await page.getByRole('heading', { name: 'Network Status' }).waitFor();
    const card = page.locator('.analytics-stat-card', { hasText: 'Nodes with a past foreign advert' });
    const preview = card.locator('details');
    assert.equal(await preview.locator('li a').count(), 2, 'both flagged nodes need a link, including the one without GPS');
    assert.equal(await preview.getAttribute('open'), null, 'the preview starts collapsed');
    const reads = requests.filter(p => p === '/api/nodes').length;
    await preview.locator('summary').press('Enter');
    const rows = preview.getByRole('listitem');
    assert.equal(await rows.count(), 2);
    for (const i of [0, 3]) {
      const row = rows.filter({ has: page.locator('a[href="#/nodes/' + keys[i] + '/analytics"]') });
      assert.equal(await row.count(), 1, 'link to analytics for fixture ' + i);
      assert.equal(await row.getByRole('link').innerText(), nodes[i].name);
      assert.ok((await row.innerText()).toLowerCase().includes(keys[i].slice(0, 8)), 'show the matching key prefix');
    }
    assert.equal(await preview.locator('b').count(), 0, 'the node name must be plain text');
    assert.ok(await preview.evaluate(el => el.scrollWidth <= el.clientWidth), 'expanded preview fits the card');
    assert.equal(requests.filter(p => p === '/api/nodes').length, reads, 'expanding uses the loaded nodes');
  });
  await step(width + 'px ' + theme + ': analytics counts both flagged nodes and opens the positioned one on the map', async () => {
    await page.getByRole('heading', { name: 'Network Status' }).waitFor();
    const card = page.locator('.analytics-stat-card').filter({ hasText: 'Nodes with a past foreign advert' });
    assert.equal(await card.count(), 1, 'the Nodes dashboard must show historical foreign adverts');
    assert.equal(await card.getByText('2', { exact: true }).count(), 1, 'count flagged nodes, including one without GPS');
    const link = card.getByRole('link', { name: /map/i });
    const params = new URLSearchParams((await link.getAttribute('href')).split('?')[1]);
    assert.equal(params.get('area'), '__all__');
    if (process.env.SCREENSHOT_DIR) {
      fs.mkdirSync(process.env.SCREENSHOT_DIR, { recursive: true });
      await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, 'foreign-card-' + width + '-' + theme + '.png'), fullPage: true });
    }
    await link.focus();
    await link.press('Enter');
    await page.waitForSelector('#leaflet-map[data-loaded="true"]');
    assert.equal(await page.locator('#mcForeignOnly').isChecked(), true);
    const flagged = page.getByRole('button', { name: /Foreign advert flag/ });
    assert.equal(await flagged.count(), 1, 'the mapped flag was last seen 45 days ago');
    assert.equal(params.get('lastHeard'), 'all');
    const time = page.getByLabel('Filter by last heard time');
    assert.equal(await time.inputValue(), 'all');
    const gear = page.getByRole('button', { name: 'Toggle map controls' });
    if (await gear.getAttribute('aria-expanded') === 'false') await gear.click();
    const section = page.getByRole('button', { name: /^Last Heard\b/i });
    if (await section.getAttribute('aria-expanded') === 'false') await section.click();
    await time.selectOption('7d');
    await flagged.waitFor({ state: 'hidden' });
    assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('lastHeard'), '7d');
    await page.reload({ waitUntil: 'domcontentloaded', timeout: 30000 });
    await page.waitForSelector('#leaflet-map[data-loaded="true"]');
    assert.equal(await time.inputValue(), '7d', 'the selected window survives a reload');
    assert.equal(await flagged.count(), 0);
    await revisitMap(page, () => page.goto(BASE + '/#/map?foreign=true', { waitUntil: 'domcontentloaded' }));
    assert.equal(await time.inputValue(), '30d', 'an ordinary map starts at 30 days');
    assert.equal(await flagged.count(), 0);
  });
  // The remaining marker, cluster and overlay scenarios use recently heard nodes.
  nodes[0].last_seen = recent;
  await step(width + 'px ' + theme + ': the card maps and heats flags on either zero axis', async () => {
    const original = nodes;
    const positioned = [[51.48, 0], [0, -78.5], [51.48, 0.01]];
    const coords = positioned.concat([[0, 0], [null, null], [null, 5]], Array(15).fill([0, 0]));
    nodes = coords.map(([lat, lon], i) => ({ ...original[0], public_key: (32 + i).toString(16).repeat(32),
      name: 'Coordinate fixture ' + i, lat, lon, last_seen: i === 0 ? old : recent, foreign: true }));
    try {
      await page.goto('about:blank');
      await page.goto(BASE + '/#/analytics?tab=nodes', { waitUntil: 'domcontentloaded', timeout: 30000 });
      const card = page.locator('.analytics-stat-card', { hasText: 'Nodes with a past foreign advert' });
      await card.getByText(String(coords.length), { exact: true }).waitFor();
      await step(width + 'px ' + theme + ': analytics bounds the preview and shows the full total', async () => {
        assert.equal(await card.locator('details li a').count(), 20, 'preview at most 20 flagged nodes');
        assert.match(await card.locator('summary').innerText(), /\b20 of 21\b/);
      });
      await card.getByRole('link', { name: /map/i }).click();
      await page.waitForSelector('#leaflet-map[data-loaded="true"]');
      const labels = await page.getByRole('button', { name: /Foreign advert flag/ }).evaluateAll(els => els.map(el => el.title));
      assert.deepEqual(labels.map(label => label.split(' (')[0]).sort(), nodes.slice(0, 3).map(n => n.name));
      const heat = () => page.evaluate(() => window._meshcoreHeatLayer._latlngs.map(([lat, lon]) => [lat, lon]));
      assert.deepEqual(await heat(), positioned, 'the historical heat layer uses the same positions as the markers');
      await toggle(page, 'mcForeignOnly', false);
      assert.deepEqual(await heat(), positioned, 'ordinary heat also excludes the missing-fix sentinel');
    } finally { nodes = original; }
  });
  if (theme === 'light') {
    const nav = await browser.newPage({ viewport: { width, height: 900 } });
    const rows = [[51.48, 0], [0, -78.5], [0, 0], [91, 20]].map(([lat, lon], i) => ({
      ...nodes[i], lat, lon, observer_id: i === 0 ? 'axis-rx' : null,
    }));
    const receivers = [
      { id: 'axis-rx', iata: 'AAA', lat: 10, lon: 10 },
      { id: 'equator-rx', iata: 'BBB', lat: 0, lon: -20 },
      { id: 'unknown-rx', iata: 'CCC', lat: 0, lon: 0 },
    ];
    try {
      await nav.addInitScript(() => localStorage.setItem('meshcore-map-clustering', 'false'));
      await nav.route('**/api/**', route => {
        const path = new URL(route.request().url()).pathname;
        if (path === '/api/nodes') return route.fulfill({ json: { nodes: rows, total: rows.length, has_more: false } });
        if (path === '/api/observers') return route.fulfill({ json: { observers: receivers } });
        return serveApi(route);
      });
      await nav.goto(BASE + '/#/map?node=' + keys[0], { waitUntil: 'domcontentloaded' });
      await nav.waitForSelector('#leaflet-map[data-loaded="true"]');
      await step(width + 'px: a shared prime-meridian node opens its popup', async () => {
        await nav.locator('.leaflet-popup h3', { hasText: rows[0].name }).waitFor({ timeout: 4000 });
        assert.equal(await nav.evaluate(() => window.__mc_map.getZoom()), 14);
      });
      await step(width + 'px: region jumps use valid node and observer positions on either axis', async () => {
        const bounds = await nav.evaluate(() => {
          const map = window.__mc_map, result = [];
          const original = map.fitBounds;
          map.fitBounds = function (b, options) {
            result.push([b.getSouth(), b.getWest(), b.getNorth(), b.getEast()]);
            return original.call(this, b, { ...options, animate: false });
          };
          try {
            for (const button of document.querySelectorAll('#mcJumps button')) button.click();
          } finally { map.fitBounds = original; }
          return result;
        });
        assert.deepEqual(bounds, [[51.48, 0, 51.48, 0], [0, -20, 0, -20], [0, -78.5, 51.48, 0]]);
        assert.match(await nav.locator('label[for="mcRole_observer"]').innerText(), /\(2\)/);
        assert.equal(await nav.evaluate(() => Object.values(window.__mc_map._layers)
          .some(layer => layer._nodeKey === 'equator-rx')), true);
      });
    } finally { await nav.close(); }
  }
  if (width === 1280 && theme === 'light') {
    const card = page.locator('.analytics-stat-card').filter({ hasText: 'Nodes with a past foreign advert' });
    const link = card.getByRole('link', { name: /map/i });
    const dashboard = () => page.goto(BASE + '/#/analytics?tab=nodes', { waitUntil: 'domcontentloaded' });
    const mapLoaded = () => page.waitForSelector('#leaflet-map[data-loaded="true"]');
    const markers = page.getByRole('button', { name: /Foreign advert flag/ });
    for (const outcome of ['success', 'error']) {
      await step('a late Nodes ' + outcome + ' for OAK keeps the SJC map link', async () => {
        await dashboard();
        try {
          await page.waitForFunction(() => window.fixtureThemeReady);
          await card.waitFor();
          const held = await page.evaluateHandle(({ node, outcome }) => {
            const read = window.fetchAllNodes, get = window.api;
            let finish;
            window.fetchAllNodes = () => new Promise((resolve, reject) => {
              finish = () => outcome === 'error' ? reject(new Error('late OAK failure')) : resolve({ nodes: [node] });
            });
            // Only the OAK node list should still be pending when SJC renders.
            window.api = (path, opts) => path.startsWith('/nodes/bulk-health?') ? Promise.resolve([]) : get(path, opts);
            RegionFilter.setSelected(['OAK']);
            window.fetchAllNodes = read;
            window.api = get;
            RegionFilter.setSelected(['SJC']);
            return finish;
          }, { node: nodes[0], outcome });
          await card.getByText('0', { exact: true }).waitFor();
          const regions = () => link.evaluateAll(links => links.map(a => new URLSearchParams(a.hash.split('?')[1]).get('iata')));
          assert.deepEqual(await regions(), ['SJC']);
          await held.evaluate(finish => finish());
          assert.deepEqual(await regions(), ['SJC']);
          assert.equal(await card.getByText('0', { exact: true }).count(), 1, 'the SJC count survives the late OAK response');
        } finally {
          await page.evaluate(() => localStorage.removeItem('meshcore-region-filter'));
          await page.goto('about:blank');
        }
      });
    }
    await step('All areas draws immediately while a named selection waits for the catalogue', async () => {
      for (const [hash, saved, expected] of [
        ['#/map', null, null], ['#/map?area=__all__', 'east', null],
        ['#/map?area=' + encodeURIComponent(west), 'east', west], ['#/map', 'east', 'east'],
      ]) {
        const probe = await browser.newPage({ storageState: { cookies: [], origins: [{ origin: new URL(BASE).origin,
          localStorage: saved ? [{ name: 'meshcore-area-filter', value: saved }] : [],
        }] } });
        let release;
        const held = new Promise(resolve => { release = resolve; });
        const lists = [];
        await probe.route('**/api/**', async route => {
          const url = new URL(route.request().url());
          if (url.pathname === '/api/config/areas') await held;
          if (url.pathname === '/api/nodes') lists.push(url.searchParams.get('area'));
          await serveApi(route);
        });
        try {
          const catalogue = probe.waitForRequest(req => new URL(req.url()).pathname === '/api/config/areas');
          await probe.goto(BASE + '/' + hash, { waitUntil: 'domcontentloaded' });
          await catalogue;
          await probe.waitForFunction(() => !!window.__mc_map);
          const loaded = probe.locator('#leaflet-map[data-loaded="true"]');
          let drew = false;
          if (!expected) {
            try {
              await loaded.waitFor({ timeout: 5000 });
              drew = await probe.locator('.leaflet-marker-icon').count() > 0;
            }
            catch (e) { if (e.name !== 'TimeoutError') throw e; }
          }
          const before = lists.slice();
          release();
          await probe.locator('#mapAreaFilter .region-dropdown-trigger').waitFor({ state: 'attached' });
          await loaded.waitFor();
          if (!expected) assert.ok(drew, hash + ' must draw markers while the area catalogue is pending');
          assert.deepEqual(before, expected ? [] : [null], hash + ' requests before the area catalogue');
          assert.deepEqual(lists, [expected], hash + ' makes exactly one correctly scoped list request');
        } finally { release(); await probe.close(); }
      }
    });
    await step('an All-areas dashboard link keeps its positioned flag for a recipient who saved East', async () => {
      await dashboard();
      await card.getByText('2', { exact: true }).waitFor();
      const href = await link.getAttribute('href');
      const recipient = await browser.newContext({ storageState: { cookies: [], origins: [{ origin: new URL(BASE).origin,
        localStorage: [{ name: 'meshcore-area-filter', value: 'east' }, { name: 'meshcore-map-clustering', value: 'false' }],
      }] } });
      try {
        const mapPage = await recipient.newPage();
        await mapPage.route('**/api/**', serveApi);
        await mapPage.goto(BASE + '/' + href, { waitUntil: 'domcontentloaded', timeout: 30000 });
        await mapPage.waitForSelector('#leaflet-map[data-loaded="true"]');
        const flagged = mapPage.getByRole('button', { name: /Foreign advert flag/ });
        assert.equal(await flagged.count(), 1, 'the recipient must see the globally positioned flag');
        assert.equal(await mapPage.evaluate(() => window.__mc_nodes.length), 4);
        assert.equal(await mapPage.evaluate(() => localStorage.getItem('meshcore-area-filter')), 'east');
        const areaQueries = [];
        mapPage.on('request', req => {
          const url = new URL(req.url());
          if (url.pathname === '/api/nodes') areaQueries.push(url.searchParams.get('area'));
        });
        await mapPage.goto('about:blank');
        await mapPage.goto(BASE + '/#/map?foreign=true&area=renamed', { waitUntil: 'domcontentloaded' });
        await mapPage.waitForSelector('#leaflet-map[data-loaded="true"]');
        const trigger = mapPage.locator('#mapAreaFilter .region-dropdown-trigger');
        assert.match(await trigger.textContent(), /Area: All/);
        assert.deepEqual(areaQueries, [null], 'the first and only list request uses the validated area');
        assert.equal(new URLSearchParams(new URL(mapPage.url()).hash.split('?')[1]).get('area'), '__all__');
        assert.equal(await flagged.count(), 1);
        assert.equal(await mapPage.evaluate(() => localStorage.getItem('meshcore-area-filter')), 'east');
        await mapPage.goto(BASE + '/#/map?foreign=true', { waitUntil: 'domcontentloaded' });
        await mapPage.waitForFunction(key => window.__mc_nodes?.length === 1 && window.__mc_nodes[0].public_key === key, keys[2]);
        assert.equal(await flagged.count(), 0, 'a legacy bare link still uses the saved East area');
      } finally { await recipient.close(); }
    });
    await step('a dashboard region with zero flags opens a map with zero flagged markers', async () => {
      await dashboard();
      await card.waitFor();
      await page.evaluate(() => RegionFilter.setSelected(['SJC']));
      await card.getByText('0', { exact: true }).waitFor();
      assert.equal(await card.locator('details').count(), 0, 'no empty preview in a region with no flags');
      await link.click();
      await mapLoaded();
      assert.equal(await markers.count(), 0, 'a zero-region drill-down must not show the global flagged marker');
      assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('iata'), 'SJC');
    });
    await step('shared observer regions and area survive a fresh load without changing saved map preferences', async () => {
      await dashboard();
      await card.waitFor();
      await page.evaluate(() => RegionFilter.setSelected(['OAK', 'SFO']));
      await page.locator('#analyticsAreaFilter .region-dropdown-trigger').click();
      await page.locator('#analyticsAreaFilter [data-area="' + west + '"]').click();
      await card.getByText('1', { exact: true }).waitFor(); // Only the unpositioned SFO node matches.
      await step('the preview respects both region and area filters', async () => {
        const links = await card.locator('details li a').evaluateAll(els => els.map(el => el.hash));
        assert.deepEqual(links, ['#/nodes/' + keys[3] + '/analytics']);
      });
      const href = await link.getAttribute('href');
      const params = new URLSearchParams(href.split('?')[1]);
      assert.equal(params.get('iata'), 'OAK,SFO');
      assert.equal(params.get('area'), west);
      await page.evaluate(() => {
        localStorage.setItem('meshcore-region-filter', JSON.stringify(['SJC']));
        localStorage.setItem('meshcore-area-filter', 'east');
      });
      await page.goto('about:blank');
      const before = requests.filter(p => p === '/api/nodes').length;
      await page.goto(BASE + '/' + href, { waitUntil: 'domcontentloaded', timeout: 30000 });
      await mapLoaded();
      assert.equal(requests.filter(p => p === '/api/nodes').length - before, 1, 'one scoped node-list request on entry');
      assert.deepEqual(await page.evaluate(() => window.__mc_nodes.map(n => n.public_key)), [keys[3]]);
      assert.equal(await markers.count(), 0);
      assert.deepEqual(await page.evaluate(() => [localStorage.getItem('meshcore-region-filter'), localStorage.getItem('meshcore-area-filter')]), ['["SJC"]', 'east']);
      const gear = page.getByRole('button', { name: 'Toggle map controls' });
      if (await gear.getAttribute('aria-expanded') === 'false') await gear.click();
      const area = page.locator('#mapAreaFilter .region-dropdown-trigger');
      assert.match(await area.innerText(), /West river/);
      await area.click();
      await page.locator('#mapAreaFilter [data-area="__all__"]').click();
      await page.waitForFunction(() => window.__mc_nodes.length === 2);
      assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('iata'), 'OAK,SFO');
      assert.equal(await page.evaluate(() => localStorage.getItem('meshcore-area-filter')), 'east');
      await page.getByRole('button', { name: 'Clear linked filters' }).click();
      await page.waitForFunction(key => window.__mc_nodes?.length === 1 && window.__mc_nodes[0].public_key === key, keys[2]);
      assert.equal(new URL(page.url()).hash, '#/map?foreign=true', 'clearing the linked filters restores the map area preference');
      await page.goto(BASE + '/#/map?foreign=true&area=' + encodeURIComponent(west), { waitUntil: 'domcontentloaded' });
      await page.waitForFunction(() => window.__mc_nodes?.length === 2);
      assert.deepEqual(await page.evaluate(() => window.__mc_nodes.map(n => n.public_key)), [keys[1], keys[3]]);
      if (await gear.getAttribute('aria-expanded') === 'false') await gear.click();
      await area.click();
      await page.locator('#mapAreaFilter [data-area="__all__"]').click();
      await page.waitForFunction(() => window.__mc_nodes.length === 4);
      await page.reload({ waitUntil: 'domcontentloaded', timeout: 30000 });
      await mapLoaded();
      assert.equal(await page.evaluate(() => window.__mc_nodes.length), 4, 'All areas survives reloading an area-only link');
      assert.equal(await page.evaluate(() => localStorage.getItem('meshcore-area-filter')), 'east');
      await page.goto(BASE + '/#/map', { waitUntil: 'domcontentloaded' });
      await page.waitForFunction(key => window.__mc_nodes?.length === 1 && window.__mc_nodes[0].public_key === key, keys[2]);
      assert.equal(await page.locator('#mcForeignOnly').isChecked(), false);
    });
    await page.evaluate(() => { localStorage.removeItem('meshcore-region-filter'); localStorage.removeItem('meshcore-area-filter'); });
    await page.goto('about:blank');
  }
  await page.goto(BASE + '/' + sharedHash, { waitUntil: 'load' });
  await page.waitForSelector('#leaflet-map[data-loaded="true"]');
  // Initial theme application rebuilds the markers after its debounce.
  await page.waitForFunction(() => window.fixtureThemeReady);
  await page.evaluate(() => {
    // Existing map test seam; inspect real Leaflet layers, not copied rendering code.
    window.fixtureMarker = key => {
      let found;
      const visit = layer => {
        if (layer._nodeKey === key) found = layer;
        else if (layer.eachLayer) layer.eachLayer(visit);
      };
      window.__mc_map.eachLayer(visit);
      return found;
    };
  });
  assert.ok(socket, 'the application WebSocket connected');
  const refresh = async () => {
    const previous = requests.filter(p => p === '/api/nodes').length;
    socket.send(JSON.stringify({ type: 'packet', data: { decoded: { header: { payloadTypeName: 'ADVERT' } } } }));
    await page.waitForFunction(expected => JSON.stringify(window.__mc_nodes) === expected, JSON.stringify(nodes));
    assert.equal(requests.filter(p => p === '/api/nodes').length, previous + 1, 'one bulk node fetch per live refresh');
  };

  await step(width + 'px ' + theme + ': heat follows the historical filter on load, toggle and live refresh', async () => {
    const heatPoints = () => page.evaluate(() => {
      const layer = window._meshcoreHeatLayer;
      return layer && window.__mc_map.hasLayer(layer) ? layer._latlngs : [];
    });
    const positioned = nodes.slice(0, 3).map(n => [n.lat, n.lon, n.advert_count]);
    assert.deepEqual(await heatPoints(), [positioned[0]], 'saved heat on a shared link shows only positioned, flagged nodes');
    await toggle(page, 'mcHeatmap', false);
    assert.deepEqual(await heatPoints(), [], 'switching off heat removes the overlay');
    await toggle(page, 'mcHeatmap', true);
    assert.deepEqual(await heatPoints(), [positioned[0]], 'freshly enabled heat respects the flag');
    nodes[0].foreign = false;
    try {
      await refresh();
      assert.deepEqual(await heatPoints(), [], 'an empty live result clears previously visible heat');
      assert.ok(await page.locator('#mcHeatmap').isChecked(), 'the heat preference survives an empty result');
      await toggle(page, 'mcForeignOnly', false);
      assert.deepEqual(await heatPoints(), positioned, 'clearing restores ordinary weighted points');
      await toggle(page, 'mcForeignOnly', true);
      assert.deepEqual(await heatPoints(), [], 'enabling the filter clears unflagged heat');
    } finally {
      nodes[0].foreign = true;
      await refresh();
    }
    assert.deepEqual(await heatPoints(), [positioned[0]], 'a new match restores heat on live refresh');
  });
  await toggle(page, 'mcHeatmap', false);
  await toggle(page, 'mcForeignOnly', true);

  await step(width + 'px ' + theme + ': share, clear and revisit the historical advert filter', async () => {
    const drawn = () => page.evaluate(ids => ids.filter(id => !!window.fixtureMarker(id)), [...keys, 'observer-only']);
    assert.deepEqual(await drawn(), [keys[0]], 'the fresh shared link must draw only positioned nodes with a past foreign advert');
    const filter = page.getByLabel('Only nodes with a past foreign advert', { exact: true });
    const gear = page.getByRole('button', { name: 'Toggle map controls' });
    if (await gear.getAttribute('aria-expanded') === 'false') await gear.click();
    const section = page.getByRole('button', { name: /^Filters\b/i });
    if (await section.getAttribute('aria-expanded') === 'false') await section.click();
    assert.ok(await filter.isChecked());
    const bulkReads = requests.filter(p => p === '/api/nodes').length;
    await filter.uncheck();
    assert.equal(new URL(page.url()).hash, mapHash, 'clearing the flag preserves the other shared parameters');
    assert.deepEqual(await drawn(), [...keys.slice(0, 3), 'observer-only']);
    await page.locator('.mc-est-marker').waitFor();
    await filter.check();
    assert.equal(new URL(page.url()).hash, sharedHash);
    assert.deepEqual(await drawn(), [keys[0]]);
    assert.equal(await page.locator('.mc-est-marker, .mc-est-area').count(), 0, 'repeaters without adverts cannot match the flag');
    if (process.env.SCREENSHOT_DIR) {
      fs.mkdirSync(process.env.SCREENSHOT_DIR, { recursive: true });
      await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, 'map-foreign-filter-' + width + '-' + theme + '.png') });
    }
    await toggle(page, 'mcRole_repeater', false);
    assert.deepEqual(await drawn(), [], 'a role-filtered repeater must not reappear as a plain observer');
    await toggle(page, 'mcRole_repeater', true);
    await toggle(page, 'mcClusters', true);
    assert.deepEqual(await drawn(), [keys[0]], 'the cluster layer receives the same filtered markers');
    await toggle(page, 'mcClusters', false);
    assert.equal(requests.filter(p => p === '/api/nodes').length, bulkReads, 'checkbox changes use the loaded node list');
    await revisitMap(page, () => page.goto(BASE + '/#/map'));
    assert.deepEqual(await drawn(), [...keys.slice(0, 3), 'observer-only'], 'the ordinary map clears the shared filter');
    assert.equal(await filter.isChecked(), false);
    await revisitMap(page, () => page.goBack());
    assert.equal(new URL(page.url()).hash, sharedHash);
    assert.ok(await filter.isChecked());
    assert.deepEqual(await drawn(), [keys[0]], 'Back restores the shared filter');
  });
  testingFilter = false;
  await toggle(page, 'mcEstimated', false);
  await revisitMap(page, () => page.goto(BASE + '/' + mapHash));

  for (const labels of [true, false]) {
    const label = width + 'px ' + theme + ' ' + (labels ? 'hash labels' : 'dots');
    await toggle(page, 'mcHashLabels', labels);
    await step(label + ': true warns, false/missing and no-GPS do not', () => checkFlags(page, [true, false, false]));
    await step(label + ': keyboard popup explains the historical flag and escapes the node name', async () => {
      const marker = await markerElement(page, keys[0]);
      await marker.hover();
      await marker.focus();
      await marker.press('Enter');
      const popup = page.locator('.map-popup');
      await popup.waitFor();
      await page.waitForFunction(() => getComputedStyle(document.querySelector('.leaflet-popup')).opacity === '1');
      if (process.env.SCREENSHOT_DIR) {
        fs.mkdirSync(process.env.SCREENSHOT_DIR, { recursive: true });
        await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, 'map-foreign-' + width + '-' + theme + '-' + (labels ? 'labels' : 'dots') + '.png') });
      }
      assert.match(await popup.innerText(), /Foreign advert flag/);
      assert.ok((await popup.innerText()).includes(explanation));
      assert.match(await popup.innerText(), /historical flag.*current location/i);
      assert.ok((await popup.innerText()).includes(limitation), 'popup explicitly denies a current-location inference');
      assert.equal(await popup.locator('h3').innerText(), nodes[0].name);
      assert.equal(await popup.locator('h3 b').count(), 0, 'node name is text, not HTML');
      const obscured = await popup.evaluate(el => {
        const controls = Array.from(document.querySelectorAll('.leaflet-control-zoom, .leaflet-control-layers'));
        return Array.from(el.querySelectorAll('h3, .map-foreign-notice')).some(content => {
          const a = content.getBoundingClientRect();
          return controls.some(control => {
            const b = control.getBoundingClientRect();
            return a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top;
          });
        });
      });
      assert.equal(obscured, false, 'the note must not widen the popup underneath the map controls');
      if (labels) assert.ok((await marker.locator('[role="img"]').getAttribute('aria-label')).includes(explanation), 'label accessible name includes the flag meaning');
      if (labels) assert.ok((await marker.locator('[role="img"]').getAttribute('aria-label')).includes(limitation), 'label accessible name explicitly denies a current-location inference');
      await page.evaluate(() => window.__mc_map.closePopup());
      await popup.waitFor({ state: 'detached' }); // Leaflet fades the old popup out.
      const unflagged = await markerElement(page, keys[1]);
      await unflagged.press('Enter');
      assert.ok(!(await popup.innerText()).includes('Foreign advert flag'), 'unflagged popup has no warning');
      await page.evaluate(() => window.__mc_map.closePopup());
      await popup.waitFor({ state: 'detached' });
    });
    await step(label + ': warning uses the theme token and coexists with observer/scope/multi-byte markers', async () => {
      await toggle(page, 'mcScopeOverlay', true);
      const scopeMarker = await markerElement(page, keys[0]);
      if (labels) {
        assert.equal(await scopeMarker.locator('.scope-full').count(), 1);
        assert.ok((await scopeMarker.locator('.mc-mb-label').getAttribute('title')).includes(explanation), 'scope title also preserves the foreign-advert explanation');
        assert.ok((await scopeMarker.locator('.mc-mb-label').getAttribute('title')).includes(limitation), 'scope title explicitly denies a current-location inference');
      }
      else assert.equal(await scopeMarker.locator('svg > [fill]').first().getAttribute('fill'), 'var(--mc-scope-full)');
      await toggle(page, 'mcMultiByte', true);
      await checkFlags(page, [true, false, false]);
      const marker = await markerElement(page, keys[0]);
      if (labels) assert.equal(await marker.locator('.status-confirmed').count(), 1, 'multi-byte overlay keeps precedence');
      const visual = await marker.evaluate(el => {
        const warning = el.querySelector('.map-foreign-indicator');
        const obs = el.querySelector('[title="Also an observer"]') || el.querySelector('svg > g');
        const probe = document.createElement('span');
        probe.style.color = 'var(--warning)';
        document.body.appendChild(probe);
        const expected = getComputedStyle(probe).color;
        probe.remove();
        if (!warning || !obs) return { missing: true };
        const a = warning.getBoundingClientRect(), b = obs.getBoundingClientRect();
        return { color: getComputedStyle(warning).color, expected, width: a.width, height: a.height,
          overlap: a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top };
      });
      assert.equal(visual.color, visual.expected, 'warning follows --warning in ' + theme);
      assert.ok(visual.width >= 12 && visual.height >= 12, 'warning is visibly sized');
      assert.equal(visual.overlap, false, 'observer star and warning remain distinct');
      await toggle(page, 'mcScopeOverlay', false);
      await toggle(page, 'mcMultiByte', false);
    });
    await step(label + ': existing markers pick up and clear a flag on live refresh', async () => {
      nodes[0].foreign = false;
      nodes[1].foreign = true;
      await refresh();
      await checkFlags(page, [false, true, false]);
      nodes[0].foreign = true;
      nodes[1].foreign = false;
      await refresh();
      await checkFlags(page, [true, false, false]);
    });
    // Restore fixture data even after an assertion failure so later cases stay independent.
    if (!nodes[0].foreign || nodes[1].foreign) {
      nodes[0].foreign = true; nodes[1].foreign = false;
      await refresh();
    }
    await toggle(page, 'mcScopeOverlay', false);
    await toggle(page, 'mcMultiByte', false);
    await step(label + ': clustering retains all nodes and the warning after expansion', async () => {
      await toggle(page, 'mcClusters', true);
      await page.evaluate(() => window.__mc_map.setZoom(12, { animate: false }));
      await page.locator('.mc-cluster').waitFor();
      assert.match(await page.locator('.mc-cluster').getAttribute('aria-label'), /3/);
      await page.evaluate(() => window.__mc_map.setZoom(16, { animate: false }));
      await page.waitForFunction(() => document.querySelectorAll('.meshcore-marker').length === 3);
      await checkFlags(page, [true, false, false]);
      await toggle(page, 'mcClusters', false);
    });
    await toggle(page, 'mcClusters', false);
  }
  await step(width + 'px ' + theme + ': normal role filter hides warnings with their nodes', async () => {
    await toggle(page, 'mcRole_repeater', false);
    assert.equal(await page.locator('.map-foreign-indicator').count(), 0);
    await toggle(page, 'mcRole_repeater', true);
    await checkFlags(page, [true, false, false]);
  });
  if (width === 1280 && theme === 'light') {
    await page.evaluate(() => document.fonts.ready);
    // The first case was separate before the warning added 17px to the label;
    // the second covers a nearby combined node/observer at the review's spacing.
    for (const fixture of [
      { name: 'colocated-two-byte', hashSize: 2, longitudes: [5, 5, 0], observer: false },
      { name: 'nearby-observer', hashSize: 1, longitudes: [5, 5.00112, 5.00224], observer: true },
    ]) {
      includeObserver = fixture.observer;
      for (let i = 0; i < 3; i++) {
        nodes[i].lat = fixture.longitudes[i] ? 51 : 0;
        nodes[i].lon = fixture.longitudes[i];
        nodes[i].hash_size = fixture.hashSize;
      }
      await refresh();
      for (const labels of [true, false]) for (const overlay of ['off', 'scope', 'multi-byte']) {
        const name = fixture.name + '-' + (labels ? 'labels' : 'dots') + '-' + overlay;
        await toggle(page, 'mcHashLabels', labels);
        await toggle(page, 'mcScopeOverlay', overlay !== 'off');
        await toggle(page, 'mcMultiByte', overlay === 'multi-byte');
        const checkWarning = async () => {
          const result = await page.evaluate(({ keys, labels }) => {
            const marker = window.fixtureMarker(keys[0]).getElement();
            const a = marker.querySelector('.map-foreign-indicator').getBoundingClientRect();
            const coveredBy = keys.slice(1, 3).filter(key => {
              const el = window.fixtureMarker(key)?.getElement();
              if (!el) return false;
              const b = (labels ? el.querySelector('.mc-mb-label') : el).getBoundingClientRect();
              return a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top;
            });
            // The warning must remain associated with its own clickable node,
            // including its edges, not merely exist in the DOM underneath it.
            const hits = [0.15, 0.5, 0.85].flatMap(x => [0.15, 0.5, 0.85].map(y => {
              const hit = document.elementFromPoint(a.left + a.width * x, a.top + a.height * y);
              return hit?.closest('.meshcore-marker') === marker;
            }));
            return { coveredBy, hits, warning: { x: a.x, y: a.y, width: a.width, height: a.height } };
          }, { keys, labels });
          assert.deepEqual(result.coveredBy, [], name + ': neighboring marker covers warning: ' + JSON.stringify(result));
          assert.ok(result.hits.every(Boolean), name + ': warning hit-test resolves to another node: ' + JSON.stringify(result));
        };
        await step(name + ': neighboring markers do not cover or intercept the warning', async () => {
          if (process.env.SCREENSHOT_DIR && labels && overlay === 'off') {
            await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, name + '.png') });
          }
          await checkWarning();
        });
        if (labels && overlay === 'off') {
          // Watch the existing marker update, without replacing its positioning
          // logic or sleeping through the zoom/resize debounce.
          const watchReposition = () => page.evaluate(key => {
            window.fixtureRepositioned = false;
            const marker = window.fixtureMarker(key);
            const original = marker.setLatLng;
            marker.setLatLng = function () {
              marker.setLatLng = original;
              window.fixtureRepositioned = true;
              return original.apply(this, arguments);
            };
          }, keys[0]);
          for (const zoom of [17, 16]) {
            await watchReposition();
            await page.evaluate(zoom => window.__mc_map.setZoom(zoom, { animate: false }), zoom);
            await page.waitForFunction(() => window.fixtureRepositioned);
            await step(name + ': warning stays clear after zoom ' + zoom, checkWarning);
          }
          await watchReposition();
          await page.setViewportSize({ width: 1200, height: 900 });
          await page.waitForFunction(() => window.fixtureRepositioned);
          await step(name + ': warning stays clear after resize', checkWarning);
          await watchReposition();
          await page.setViewportSize({ width: 1280, height: 900 });
          await page.waitForFunction(() => window.fixtureRepositioned);
        }
      }
    }
    includeObserver = false;
    await toggle(page, 'mcClusters', true);
    const fixture = nodes[0];
    nodes.splice(0, nodes.length, ...Array.from({ length: 220 }, (_, i) => ({
      ...fixture, public_key: (i + 1).toString(16).padStart(64, '0'), role: 'companion',
    })));
    await page.evaluate(() => {
      window.fixtureClusterGroup = () => Object.values(window.__mc_map._layers).find(l => l instanceof L.MarkerClusterGroup);
      window.fixtureHoldClusterChunk = () => {
        const group = window.fixtureClusterGroup(), add = group._addLayer;
        group._addLayer = function (...args) {
          group._addLayer = add;
          // Exhaust the real plugin's time budget after its first marker.
          // Hold its continuation so a filter change or WS reload can finish first.
          const time = Date.prototype.getTime, schedule = window.setTimeout;
          Date.prototype.getTime = function () { return time.call(this) + group.options.chunkInterval + 1; };
          window.setTimeout = (fn, delay, ...args) => {
            if (delay !== group.options.chunkDelay) return schedule(fn, delay, ...args);
            Date.prototype.getTime = time;
            window.setTimeout = schedule;
            window.fixtureResumeChunk = fn;
            return 0;
          };
          return add.apply(this, args);
        };
      };
    });
    for (const change of ['enable', 'live refresh', 'clear']) {
      await step('an unfinished cluster batch cannot overwrite the historical filter on ' + change, async () => {
        nodes.forEach((node, i) => { node.foreign = change === 'enable' ? i === 0 : i < nodes.length - 1; });
        await page.evaluate(() => window.fixtureHoldClusterChunk());
        await refresh();
        assert.equal(await page.evaluate(() => window.fixtureClusterGroup().getLayers().length), 200, 'first chunk yielded');
        if (change === 'live refresh') {
          nodes.forEach((node, i) => { node.foreign = i === 0; });
          await refresh();
        } else await toggle(page, 'mcForeignOnly', change === 'enable');
        const expected = (change === 'clear' ? nodes : nodes.slice(0, 1)).map(n => n.public_key);
        await page.waitForFunction(n => window.fixtureClusterGroup().getLayers().length >= n, expected.length);
        const actual = await page.evaluate(() => {
          window.fixtureResumeChunk();
          return window.fixtureClusterGroup().getLayers().map(m => m._nodeKey).sort();
        });
        assert.equal(actual.length, expected.length, 'superseded chunks must not add extra markers');
        assert.deepEqual(actual, expected);
      });
    }
  }
  await step(width + 'px ' + theme + ': no per-node requests or page errors', async () => {
    assert.equal(requests.filter(p => /^\/api\/nodes\/[a-f0-9]{64}/.test(p)).length, 0);
    assert.deepEqual(errors, []);
  });
  await context.close();
}

(async () => {
  const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'] });
  try {
    for (const width of [1280, 375]) for (const theme of ['light', 'dark']) await scenario(browser, width, theme);
  } finally { await browser.close(); }
  console.log('\n' + passed + ' passed, ' + failed + ' failed');
  process.exitCode = failed ? 1 : 0;
})().catch(error => { console.error(error); process.exitCode = 1; });
