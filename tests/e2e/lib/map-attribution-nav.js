/* map-attribution-nav.js — how to reach each of the seven Leaflet maps that
 * #2441 gave a tile credit, on the e2e fixture. Used by
 * tests/e2e/test-map-attribution-2441-e2e.js.
 *
 * Each entry: { name, small, sel, storage?, open(page, base) }. `sel` is the
 * map's container; open() resolves once its first tiles are loaded. `small`
 * maps use the compact (collapsed "i") credit. `storage` is localStorage to
 * preset (MH.presetStorage extra) before the page loads.
 */
'use strict';

// A node of the e2e fixture with a location (also the "my node" of the home map).
const PK = '988396af0ff369c2178a8c2a303661bf26193257136ed4452b6eadd9547011e9';
// One with links in its reach report: the page draws no map without any.
const REACH_PK = '1000009e310d729534b70faa33a1abe5cd5e45d594f72f786febccbb770b7e74';

const HOME_STORAGE = {
  'meshcore-user-level': 'experienced',
  'meshcore-my-nodes': JSON.stringify([{ pubkey: PK, name: 'Fixture node', addedAt: '2026-01-01T00:00:00.000Z' }]),
};

async function tilesLoaded(page, sel) {
  await page.waitForSelector(sel + ' .leaflet-tile-loaded', { timeout: 20000 });
}

const MAPS = [
  { name: 'live', small: false, sel: '#liveMap',
    async open(page, base) { await page.goto(base + '/#/live'); await tilesLoaded(page, '#liveMap'); } },
  { name: 'node-full', small: false, sel: '#nodeFullMap',
    async open(page, base) { await page.goto(base + '/#/nodes/' + PK); await tilesLoaded(page, '#nodeFullMap'); } },
  { name: 'node-pane', small: true, sel: '#nodeMap',
    async open(page, base) {
      await page.goto(base + '/#/nodes');
      await page.click('tr[data-action="select"][data-key="' + PK + '"]');
      await tilesLoaded(page, '#nodeMap');
    } },
  { name: 'node-reach', small: false, sel: '#nqMap',
    async open(page, base) { await page.goto(base + '/#/nodes/' + REACH_PK + '/reach'); await tilesLoaded(page, '#nqMap'); } },
  { name: 'home-mini', small: true, sel: '#healthMap', storage: HOME_STORAGE,
    async open(page, base) {
      await page.goto(base + '/#/home');
      await page.click('.my-node-card');
      await tilesLoaded(page, '#healthMap');
    } },
  { name: 'rx-coverage', small: false, sel: '#rxMap',
    async open(page, base) {
      // The page is off unless the server's client config enables it.
      await page.route('**/api/config/client', async (route) => {
        const res = await route.fetch();
        await route.fulfill({ response: res, json: { ...await res.json(), clientRxCoverage: true } });
      });
      await page.goto(base + '/#/rx-coverage');
      await tilesLoaded(page, '#rxMap');
    } },
  { name: 'subpath', small: true, sel: '#subpathMap',
    async open(page, base) {
      await page.goto(base + '/#/analytics?tab=subpaths');
      // The first subpath with located nodes draws the minimap.
      await page.waitForSelector('#subpathList tr[data-hops]', { timeout: 20000 });
      const rows = await page.$$('#subpathList tr[data-hops]');
      for (const row of rows.slice(0, 30)) {
        await row.click();
        try { await page.waitForSelector('#subpathMap .leaflet-tile-loaded', { timeout: 2500 }); return; } catch (_) { /* next row */ }
      }
      throw new Error('no subpath row drew a map');
    } },
];

module.exports = { MAPS, PK, HOME_STORAGE };
