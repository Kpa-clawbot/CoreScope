/* Map node-list requests answering out of order (PR #2559 review)
 *
 * The advert refresh and loadNodes() (filter or area change) both fetch the
 * node list. A slow request started with the old filter must not overwrite
 * the result of a newer one when it finally answers. Each test starts two
 * requests, answers the newer first, then the older, and checks which nodes
 * the page draws.
 *
 * Same page harness as test-issue-1862-map-region-filter.js: the registered
 * map page in a vm sandbox with a small fake DOM.
 */
'use strict';
const vm = require('vm');
const { loadApiBase } = require('./api-base-sandbox');
const fs = require('fs');
const assert = require('assert');

let passed = 0, failed = 0;
async function atest(name, fn) {
  try { await fn(); passed++; console.log(`  ✅ ${name}`); }
  catch (e) { failed++; console.log(`  ❌ ${name}: ${e.message}`); }
}
const settle = async () => { for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r)); };

function makeFakeEl(id) {
  const classes = new Set();
  const el = {
    id, innerHTML: '', textContent: '', value: '', checked: false, hidden: false,
    style: {}, dataset: {}, attrs: {}, listeners: {},
    classList: {
      add(c) { classes.add(c); }, remove(c) { classes.delete(c); }, contains(c) { return classes.has(c); },
      toggle(c, on) { if (on === undefined) on = !classes.has(c); if (on) classes.add(c); else classes.delete(c); return on; },
    },
    setAttribute(k, v) { this.attrs[k] = String(v); }, getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; },
    removeAttribute(k) { delete this.attrs[k]; },
    addEventListener(type, fn) { (this.listeners[type] = this.listeners[type] || []).push(fn); },
    removeEventListener() {},
    fire(type, extra) {
      for (const fn of this.listeners[type] || []) fn(Object.assign({ type, target: this, preventDefault() {} }, extra || {}));
    },
    querySelector() { return null; }, querySelectorAll() { return []; },
    appendChild() {}, remove() {}, closest() { return null; },
  };
  return el;
}

async function makePage(opts) {
  const stored = Object.assign({}, opts.stored || {});
  const els = new Map();
  const getEl = (id) => { if (!els.has(id)) els.set(id, makeFakeEl(id)); return els.get(id); };
  const markers = [];
  const errors = [];
  let page = null;
  const hooks = { loaded: false, requests: [], advertRefresh: null, refresherOpts: null, onVisible: 0, visibilityChange: null, wsBatch: null, areaChange: null, area: '' };
  const obsList = { current: opts.observers || [] };

  const L = {};
  const group = () => ({ addLayer() { return this; }, addLayers() { return this; }, removeLayer() { return this; }, clearLayers() { return this; }, eachLayer() {}, addTo() { return this; }, hasLayer() { return false; } });
  L.point = (x, y) => ({ x, y });
  L.latLng = (a, b) => ({ lat: a, lng: b });
  L.divIcon = (o) => ({ _isDivIcon: true, options: o, html: o.html, className: o.className });
  L.layerGroup = group;
  L.markerClusterGroup = group;
  L.tileLayer = () => ({ addTo() { return this; }, setUrl() {}, options: {} });
  L.map = () => ({
    setView() { return this; }, on() {}, invalidateSize() {}, getCenter() { return { lat: 0, lng: 0 }; }, getZoom() { return 9; },
    hasLayer() { return false; }, addLayer() {}, removeLayer() {}, fitBounds() {}, remove() {},
  });
  L.marker = (latlng, o) => {
    const mk = { _latlng: latlng, options: o || {}, popup: null, bindPopup(html) { this.popup = html; return this; }, bindTooltip() { return this; } };
    markers.push(mk);
    return mk;
  };
  if (opts.extendL) opts.extendL(L);

  const ctx = {
    window: { addEventListener() {}, removeEventListener() {}, matchMedia: () => ({ matches: false }) },
    document: {
      hidden: false,
      addEventListener(type, fn) { if (type === 'visibilitychange') hooks.visibilityChange = fn; },
      removeEventListener(type, fn) { if (type === 'visibilitychange' && hooks.visibilityChange === fn) hooks.visibilityChange = null; }, getElementById: getEl, querySelector() { return null; }, querySelectorAll() { return []; },
      createElement() { const e = makeFakeEl(''); e.querySelector = () => makeFakeEl(''); return e; }, head: { appendChild() {} }, body: { appendChild() {} },
      documentElement: { getAttribute() { return null; }, style: {} },
    },
    console: { log() {}, warn() {}, info() {}, error: (...a) => errors.push(a.map(x => (x && x.stack) || String(x)).join(' ')) },
    Date, Math, Array, Object, String, Number, JSON, RegExp, Error, Map, Set, Promise, URLSearchParams,
    parseInt, parseFloat, isFinite, isNaN,
    setTimeout: () => 0, clearTimeout: () => {}, setInterval: () => 0, clearInterval: () => {},
    location: { hash: opts.hash || '#/map' },
    history: { replaceState() {}, pushState() {} },
    MutationObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
    getComputedStyle: () => ({ getPropertyValue: () => '' }),
    registerPage: (name, handlers) => { if (name === 'map') page = handlers; },
    escapeHtml: (s) => (s == null ? '' : String(s)).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;'),
    timeAgo: () => 'now', truncate: (s) => s,
    onWS: () => {}, offWS: () => {}, debouncedOnWS: (fn) => { hooks.wsBatch = fn; return fn; },
    // Hand the advert refresh (and the options map.js passes) to the test instead of throttling it.
    createThrottledRefresher: (fn, o) => {
      hooks.advertRefresh = fn; hooks.refresherOpts = o;
      return { request() { hooks.requested = (hooks.requested || 0) + 1; }, onVisible() { hooks.onVisible++; }, cancel() {} };
    },
    localStorage: { getItem: k => (k in stored ? stored[k] : null), setItem: (k, v) => { stored[k] = String(v); }, removeItem: k => { delete stored[k]; } },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
    api: (path) => Promise.resolve(path === '/observers' ? { observers: obsList.current } : {}),
    // The first call (init's loadNodes) answers at once; later ones wait for the test.
    fetchAllNodes: (qs) => {
      if (!hooks.loaded) return Promise.resolve({ nodes: opts.nodes, counts: {} });
      return new Promise((resolve) => hooks.requests.push({ qs, answer: (nodes) => resolve({ nodes, counts: {} }) }));
    },
    CLIENT_TTL: { nodeList: 0, observers: 0 },
    AreaFilter: { init() {}, onChange(fn) { hooks.areaChange = fn; return fn; }, offChange() {}, areaQueryString: () => hooks.area },
    addEventListener() {}, dispatchEvent() {},
    L,
  };
  ctx.window.L = L;
  if ('advertRefreshMs' in opts) ctx.window.__mc_advertRefreshMs = opts.advertRefreshMs;
  vm.createContext(ctx);
  loadApiBase(ctx);
  vm.runInContext(fs.readFileSync('public/roles.js', 'utf8'), ctx);
  vm.runInContext(fs.readFileSync('public/url-state.js', 'utf8'), ctx);
  for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];
  // Same tile-provider stubs as the first harness above — map.js page render
  // depends on them (index.html load order).
  ctx.window.MC_isDarkTheme = () => false;
  ctx.window.MC_resolveTile = () => ({ type: 'light', id: null, url: 'https://tiles.example/{z}/{x}/{y}.png', attribution: 'test', maxZoom: 19, refUrl: null, invertFilter: null });
  ctx.window.MC_attachAutoTiles = () => ({ group: {}, sync() {}, destroy() {} });
  for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];
  vm.runInContext(fs.readFileSync('public/map.js', 'utf8'), ctx);
  for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];

  await page.init({ innerHTML: '' });
  // loadNodes() is started, not awaited, by init: let its promise chain settle.
  for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r));
  if (getEl('leaflet-map').getAttribute('data-loaded') !== 'true') throw new Error('loadNodes did not finish');
  if (errors.length) throw new Error('page logged errors: ' + errors.join(' | '));

  hooks.loaded = true;
  return {
    hooks, page, obsList, doc: ctx.document,
    stored, el: getEl, internals: ctx.window.__meshcoreMapInternals,
    // Markers created since load, or since the last markRender().
    markers: () => markers.slice(),
    markRender: () => { markers.length = 0; },
  };
}

const nodeMarkers = (ms) => ms.filter(mk => !/\(observer\)$/.test(mk.options.alt || ''));

const node = (key, name) => ({ public_key: key, name, role: 'repeater', lat: 47.6, lon: -117.4 });
const OLD = [node('a1', 'old-1'), node('a2', 'old-2'), node('a3', 'old-3'), node('a4', 'old-4')];
const NEW = [node('b1', 'new-1')];
const names = (ms) => ms.filter(mk => !/\(observer\)$/.test(mk.options.alt || '')).map(mk => mk.options.alt.split(' (')[0]).sort();

(async () => {
  console.log('\n=== map.js: node-list requests answering out of order ===');

  await atest('a slow advert refresh does not overwrite a newer last-heard change', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    p.hooks.advertRefresh();                                  // 1: started with lastHeard=30d
    p.el('mcLastHeard').value = '1h';                          // 2: the new filter
    p.el('mcLastHeard').fire('change');
    await settle();
    assert.strictEqual(p.hooks.requests.length, 2, 'expected two node-list requests');
    assert.ok(/lastHeard=30d/.test(p.hooks.requests[0].qs) && /lastHeard=1h/.test(p.hooks.requests[1].qs));
    p.markRender();
    p.hooks.requests[1].answer(NEW); await settle();
    assert.deepStrictEqual(names(p.markers()), ['new-1'], 'newer result not drawn');
    p.markRender();
    p.hooks.requests[0].answer(OLD); await settle();
    assert.deepStrictEqual(names(p.markers()), [], 'older advert result redrew the map');
  });

  await atest('a slow advert refresh does not overwrite a newer area change', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    p.hooks.advertRefresh();
    p.hooks.area = '&area=north';
    p.hooks.areaChange();
    await settle();
    assert.strictEqual(p.hooks.requests.length, 2);
    p.markRender();
    p.hooks.requests[1].answer(NEW); await settle();
    p.hooks.requests[0].answer(OLD); await settle();
    assert.deepStrictEqual(names(p.markers()), ['new-1']);
  });

  await atest('an older filter change does not overwrite a newer one', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    const lh = p.el('mcLastHeard');
    lh.value = '7d'; lh.fire('change'); await settle();   // its request is out with 7d
    lh.value = '1h'; lh.fire('change');
    await settle();
    assert.strictEqual(p.hooks.requests.length, 2);
    assert.ok(/lastHeard=7d/.test(p.hooks.requests[0].qs) && /lastHeard=1h/.test(p.hooks.requests[1].qs));
    p.markRender();
    p.hooks.requests[1].answer(NEW); await settle();
    assert.deepStrictEqual(names(p.markers()), ['new-1'], 'newer result not drawn');
    // The stale load stops once it sees the filter changed (the newer load did the setup).
    p.markRender();
    p.hooks.requests[0].answer(OLD); await settle();
    assert.deepStrictEqual(names(p.markers()), [], 'the stale load redrew the map');
  });

  await atest('an advert refresh also updates an enabled heatmap', async () => {
    const heat = [];   // point count of every heatmap draw
    const extendL = (L) => {
      L.heatLayer = (points) => {
        heat.push(points.length);
        return { _heat: true, on() { return this; }, addTo() { return this; }, remove() {}, setLatLngs(pts) { heat.push(pts.length); } };
      };
      const makeMap = L.map;   // the heat layer is on the map, as in a browser
      L.map = () => Object.assign(makeMap(), { hasLayer: (layer) => !!(layer && layer._heat) });
    };
    const p = await makePage({ nodes: OLD, observers: [], stored: { 'meshcore-map-heatmap': 'true' }, extendL });
    heat.length = 0;
    p.hooks.advertRefresh(); await settle();
    p.hooks.requests[0].answer(NEW); await settle();
    assert.deepStrictEqual(heat, [NEW.length], 'heatmap not updated with the refreshed nodes');
  });

  await atest('in order, the advert refresh result is drawn', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    p.hooks.advertRefresh(); await settle();
    p.markRender();
    p.hooks.requests[0].answer(NEW); await settle();
    assert.deepStrictEqual(names(p.markers()), ['new-1']);
  });

  // Review 2026-12-07 (@efiten): the 250 ms debounce timer of debouncedOnWS is not cleared by
  // offWS(), so an ADVERT batch can arrive after destroy() set the refresher to null.
  await atest('an ADVERT batch landing after destroy() does not throw', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    const advert = { type: 'packet', data: { decoded: { header: { payloadTypeName: 'ADVERT' } } } };
    p.hooks.wsBatch([advert]);
    assert.strictEqual(p.hooks.requested, 1, 'an ADVERT batch should request a refresh');
    p.page.destroy();
    assert.doesNotThrow(() => p.hooks.wsBatch([advert]));
  });

  // Review 2026-12-07 (@efiten): observer pins follow the throttled refresh too.
  await atest('the advert refresh also re-reads observers', async () => {
    const obs = (id, name) => ({ id, name, lat: 47.6, lon: -117.4 });
    const p = await makePage({ nodes: OLD, observers: [obs('o1', 'obs-1')] });
    p.obsList.current = [obs('o1', 'obs-1'), obs('o2', 'obs-2')];
    p.hooks.advertRefresh(); await settle();
    p.markRender();
    p.hooks.requests[0].answer(OLD); await settle();
    const pins = p.markers().filter(mk => /\(observer\)$/.test(mk.options.alt || '')).map(mk => mk.options.alt).sort();
    assert.deepStrictEqual(pins, ['obs-1 (observer)', 'obs-2 (observer)']);
  });

  await atest('with All time selected, the advert refresh asks without lastHeard (same as loadNodes)', async () => {
    const p = await makePage({ nodes: OLD, observers: [], hash: '#/map?lastHeard=all' });
    p.hooks.advertRefresh(); await settle();
    assert.ok(!/lastHeard/.test(p.hooks.requests[0].qs), 'query was ' + p.hooks.requests[0].qs);
  });

  // Review 2026-12-09 (@efiten): pin the interval map.js passes, so a change to advertRefreshMs()
  // can't bring back one full node reload per advert batch with every suite green.
  await atest('the advert refresher is throttled to 5 minutes by default', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    assert.strictEqual(p.hooks.refresherOpts && p.hooks.refresherOpts.minIntervalMs, 300000);
  });

  await atest('window.__mc_advertRefreshMs = 0 set before init makes it 0', async () => {
    const p = await makePage({ nodes: OLD, observers: [], advertRefreshMs: 0 });
    assert.strictEqual(p.hooks.refresherOpts.minIntervalMs, 0);
  });

  for (const [label, bad] of [["'0'", '0'], ['-1', -1], ['null', null], ['{}', {}]]) {
    await atest(`__mc_advertRefreshMs = ${label} falls back to 5 minutes`, async () => {
      const p = await makePage({ nodes: OLD, observers: [], advertRefreshMs: bad });
      assert.strictEqual(p.hooks.refresherOpts.minIntervalMs, 300000);
    });
  }

  await atest('the tab becoming visible tells the refresher; a hidden-tab event does not', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    assert.strictEqual(typeof p.hooks.visibilityChange, 'function', 'no visibilitychange listener on document');
    p.doc.hidden = true;
    p.hooks.visibilityChange();
    assert.strictEqual(p.hooks.onVisible, 0, 'onVisible() ran while the tab was hidden');
    p.doc.hidden = false;
    p.hooks.visibilityChange();
    assert.strictEqual(p.hooks.onVisible, 1, 'onVisible() did not run when the tab became visible');
  });

  await atest('destroy() removes the visibilitychange listener', async () => {
    const p = await makePage({ nodes: OLD, observers: [] });
    p.page.destroy();
    assert.strictEqual(p.hooks.visibilityChange, null);
  });

  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})();
