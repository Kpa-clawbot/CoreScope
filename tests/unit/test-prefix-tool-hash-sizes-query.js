/**
 * Prefix Tool: the configured hash-size counts come from
 * /api/analytics/hash-sizes with the selected region and area. The filter
 * strings start with '&', so the path needs its own '?'; without it the
 * request went to /analytics/hash-sizes&region=... and the counts were 0.
 * Same vm sandbox as test-issue-2200-analytics-stale-load.js.
 *
 * Usage: node tests/unit/test-prefix-tool-hash-sizes-query.js
 */
'use strict';
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const { EventEmitter } = require('events');

const SRC = fs.readFileSync(path.join(__dirname, '..', '..', 'public/analytics.js'), 'utf8');
let passed = 0, failed = 0;
function assert(cond, msg) {
  if (cond) { passed++; console.log('  ✓ ' + msg); }
  else { failed++; console.error('  ✗ ' + msg); }
}
const rejections = [];
process.on('unhandledRejection', (e) => rejections.push(e));
const flush = () => new Promise((r) => setTimeout(r, 10));

function el() {
  const events = new EventEmitter();
  const e = {
    style: {}, dataset: {}, value: '', innerHTML: '',
    classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
    addEventListener(type, fn) { events.on(type, fn); },
    removeEventListener(type, fn) { events.off(type, fn); },
    dispatchEvent(event) {
      events.emit(event.type, { ...event, currentTarget: e });
      if (e.parentNode) e.parentNode.dispatchEvent(event);
    },
    querySelector: () => null, querySelectorAll: () => [],
  };
  return e;
}

// One page module per case, so module state never leaks between cases.
function load(hash) {
  const els = {};
  const calls = [];
  const nav = { gen: 0 };
  const t = { region: '' };
  const ctx = {
    console, Math, JSON, Date, Number, String, Array, Object, Set, Map, RegExp, URLSearchParams, Promise,
    setTimeout, clearTimeout, requestAnimationFrame: () => 0,
    getComputedStyle: () => ({ getPropertyValue: () => '' }),
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { hash: hash || '#/analytics?tab=hashsizes' },
    addEventListener() {}, removeEventListener() {},
    initTabBar() {}, CLIENT_TTL: {},
    viewGeneration: () => nav.gen,
    api: (url) => new Promise((resolve, reject) => calls.push({ url, resolve, reject })),
    fetchAllNodes: () => ctx.api('/nodes'),
    RegionFilter: { init() {}, onChange: (fn) => fn, offChange() {}, regionQueryString: () => t.region },
    AreaFilter: { init() {}, onChange: (fn) => fn, offChange() {}, areaQueryString: () => '' },
  };
  let page = null;
  ctx.registerPage = (name, p) => { if (name === 'analytics') page = p; };
  ctx.window = ctx;
  ctx.document = {
    documentElement: {}, createElement: el,
    addEventListener() {}, removeEventListener() {}, querySelector: () => null, querySelectorAll: () => [],
    getElementById: (id) => els[id] || (els[id] = el()),
  };
  // The deep-linked tab button, so ?tab= selects the tab as in the browser.
  els.analyticsTabs = el();
  els.analyticsTabs.querySelector = () => ({ classList: { add() {}, remove() {} } });
  vm.createContext(ctx);
  vm.runInContext(SRC, ctx);
  const content = () => els.analyticsContent.innerHTML;
  // The six requests of bulk load k (0-based).
  const batch = (k) => calls.slice(k * 6, k * 6 + 6);
  function answer(k, total) {
    for (const c of batch(k)) {
      if (c.url.startsWith('/analytics/hash-sizes')) c.resolve({ distribution: { 1: total }, total, hourly: [], topHops: [], multiByteNodes: [] });
      else c.resolve({});
    }
  }
  function fail(k, msg) { batch(k)[0].reject(new Error(msg)); }
  function changeWindow(v) { els.analyticsTimeWindow.value = v; els.analyticsTimeWindow.dispatchEvent({ type: 'change' }); }
  function clickTab(tab) {
    const btn = { dataset: { tab }, classList: { add() {}, remove() {} } };
    els.analyticsTabs.dispatchEvent({ type: 'click', target: { closest: () => btn } });
  }
  Object.assign(t, { page, els, calls, nav, content, batch, answer, fail, changeWindow, clickTab });
  return t;
}

(async () => {
  console.log('Prefix Tool: hash-sizes request carries region and area as a query');
  for (const [region, want] of [['&region=BRU', '/analytics/hash-sizes?region=BRU'], ['', '/analytics/hash-sizes']]) {
    const t = load('#/analytics?tab=prefix-tool');
    t.region = region;
    await t.page.init(el());
    await flush();
    const urls = t.calls.map((c) => c.url).filter((u) => u.indexOf('/analytics/hash-sizes') === 0);
    assert(urls.length > 0 && urls.every((u) => u === want),
      'region ' + JSON.stringify(region) + ': every hash-sizes request is ' + want + ' (got ' + JSON.stringify(urls) + ')');
  }
  {
    const src = fs.readFileSync(path.join(__dirname, '..', '..', 'public/analytics.js'), 'utf8');
    assert(!/requires reflashing/.test(src) && src.includes('set path.hash.mode'),
      'the hash size note names the CLI command (firmware docs/cli_commands.md), not a reflash');
  }
  if (rejections.length) { failed++; console.error('  ✗ unhandled rejections: ' + rejections.map(String).join('; ')); }
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})();
