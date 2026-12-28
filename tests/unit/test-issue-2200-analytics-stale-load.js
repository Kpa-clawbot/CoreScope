/**
 * #2200: the Analytics bulk load must only render for the current page visit
 * and the current filter selection. Loads the real public/analytics.js in a
 * vm sandbox with a held api() so every race runs deterministically.
 * Also: the Prefix Tool's hash-sizes request carries region and area.
 *
 * Usage: node tests/unit/test-issue-2200-analytics-stale-load.js
 */
'use strict';
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const { EventEmitter } = require('events');
const { loadApiBase } = require('./api-base-sandbox');

const SRC = fs.readFileSync(path.join(__dirname, '..', '..', 'public/analytics.js'), 'utf8');
const RANK_SRC = fs.readFileSync(path.join(__dirname, '..', '..', 'public/neighbor-rank.js'), 'utf8');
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
function load(hash, timers = {}) {
  const els = {};
  const calls = [];
  const events = new EventEmitter();
  const nav = { gen: 0 };
  const t = { region: '', area: '', zone: 'local' };
  const ctx = {
    console, Math, JSON, Date, Number, String, Array, Object, Set, Map, RegExp, URLSearchParams, Promise,
    setTimeout, clearTimeout, ...timers, requestAnimationFrame: () => 0,
    getComputedStyle: () => ({ getPropertyValue: () => '' }),
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { hash: hash || '#/analytics?tab=hashsizes' },
    addEventListener(type, fn) { events.on(type, fn); },
    removeEventListener(type, fn) { events.off(type, fn); },
    initTabBar() {}, CLIENT_TTL: {},
    viewGeneration: () => nav.gen,
    api: (url) => new Promise((resolve, reject) => calls.push({ url, resolve, reject })),
    fetchAllNodes: () => ctx.api('/nodes'),
    formatAbsoluteTimestamp: iso => t.zone + ' ' + iso,
    RegionFilter: { init() {}, onChange: (fn) => fn, offChange() {}, regionQueryString: () => t.region },
    AreaFilter: { init() {}, onChange: (fn) => fn, offChange() {}, areaQueryString: () => t.area },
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
  ctx.fetch = ctx.api; // Hold CSApi.fetch responses alongside api() calls.
  loadApiBase(ctx);
  vm.runInContext(RANK_SRC, ctx);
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
  Object.assign(t, { page, els, calls, events, nav, content, batch, answer, fail, changeWindow, clickTab });
  return t;
}

(async () => {
  console.log('Analytics: Overview counts for each window (#2605)');
  {
    const t = load('#/analytics?tab=overview');
    await t.page.init(el());
    const cases = [
      ['', { totalTransmissions: 2, totalAllPackets: 7, totalPackets: 5 }, '2', 'Distinct packet hashes', '5'],
      ['1h', { totalTransmissions: 0, totalAllPackets: 4, totalPackets: 3 }, '0', 'Distinct packet hashes', '3'],
      ['24h', { totalAllPackets: 6, totalPackets: 0 }, '6', 'Observer reports', '0'],
      ['7d', { totalPackets: 4 }, '—', 'Distinct packet hashes', '4'],
    ];
    for (const [i, [window, counts, value, label, snr]] of cases.entries()) {
      if (window) t.changeWindow(window);
      for (const c of t.batch(i)) {
        if (c.url.startsWith('/analytics/rf')) c.resolve({ ...counts, packetsPerHour: [], payloadTypes: [], snr: {}, rssi: {} });
        else if (c.url.startsWith('/analytics/topology')) c.resolve({ hopDistribution: [] });
        else c.resolve({});
      }
      await flush();
      const cards = [...t.content().matchAll(/class="stat-value">([^<]+)<\/div>\s*<div class="stat-label">([^<]+)/g)];
      assert(cards[0]?.[1] === value && cards[0]?.[2] === label, (window || 'all') + ' shows ' + value + ' ' + label + ', got ' + cards[0]?.slice(1));
      assert(cards[1]?.[1] === snr && cards[1]?.[2] === 'Reports with SNR', 'counts only reports with SNR');
      assert(t.calls.length === 6 * (i + 1), 'reuses the existing batch');
    }
  }

  // #2731: Hash Stats' packet counts follow the window; Hash Collisions is
  // about node identity and spans all data.
  console.log('Analytics: the window reaches hash-sizes but not hash-collisions');
  {
    const t = load();
    await t.page.init(el());
    t.changeWindow('7d');
    const urls = t.batch(1).map((c) => c.url);
    const hs = urls.find((u) => u.startsWith('/analytics/hash-sizes'));
    const hc = urls.find((u) => u.startsWith('/analytics/hash-collisions'));
    assert(hs === '/analytics/hash-sizes?window=7d', 'hash-sizes carries the window (got ' + hs + ')');
    assert(hc === '/analytics/hash-collisions', 'hash-collisions carries no window (got ' + hc + ')');
  }

  console.log('Analytics: a newer selection beats an older one');
  {
    const t = load();
    await t.page.init(el());
    t.changeWindow('7d');
    assert(t.batch(1).length === 6 && t.batch(1)[1].url.includes('window=7d'), 'the window change starts a second bulk load');
    t.answer(1, 222);
    await flush();
    assert(t.content().includes('222 packets'), 'the newer selection renders when it lands first');
    t.answer(0, 111);
    await flush();
    assert(t.content().includes('222 packets') && !t.content().includes('111 packets'),
      'the older selection landing last does not replace it');
  }

  console.log('Analytics: a late rejection of an older selection');
  {
    const t = load();
    await t.page.init(el());
    t.changeWindow('24h');
    t.answer(1, 333);
    await flush();
    t.fail(0, 'old batch failed');
    await flush();
    assert(t.content().includes('333 packets') && !t.content().includes('Failed to load'),
      'does not replace the newer results with an error');
  }

  console.log('Analytics: leaving and re-entering');
  {
    const t = load();
    await t.page.init(el());
    t.page.destroy();
    t.nav.gen++;
    t.els.analyticsContent.innerHTML = 'NEXT PAGE';
    t.answer(0, 444);
    await flush();
    assert(t.content() === 'NEXT PAGE', 'a load from a left visit does not render');
    t.nav.gen++;
    await t.page.init(el());
    t.fail(0, 'late');
    t.answer(1, 555);
    await flush();
    assert(t.content().includes('555 packets'), 'the re-entered visit renders its own load');
  }
  {
    const t = load();
    await t.page.init(el());
    t.page.destroy();
    t.nav.gen++;
    t.els.analyticsContent.innerHTML = 'NEXT PAGE';
    t.fail(0, 'network down');
    await flush();
    assert(t.content() === 'NEXT PAGE', 'an error from a left visit does not render');
  }

  console.log('Analytics: the current load still renders its error');
  {
    const t = load();
    await t.page.init(el());
    t.fail(0, 'server <down>');
    await flush();
    assert(t.content().includes('Failed to load: server &lt;down&gt;'), 'the current rejection renders, escaped');
    t.clickTab('overview');
    await flush();
    assert(t.content().includes('Failed to load'), 'a data tab clicked after the error keeps the error');
  }

  console.log('Analytics: a tab click before the bulk load lands');
  {
    const t = load('#/analytics');
    await t.page.init(el());
    const before = rejections.length;
    t.clickTab('overview');
    await flush();
    t.clickTab('rf');
    await flush();
    assert(rejections.length === before, 'Overview/RF do not throw on missing data (' + (rejections[before] || 'ok') + ')');
    assert(t.content().includes('Loading analytics'), 'and keep the loading state');
    t.clickTab('hashsizes');
    t.answer(0, 666);
    await flush();
    assert(t.content().includes('666 packets'), 'the load renders the active tab once it lands');
  }

  console.log('Analytics: load the bulk data on first use (#1778)');
  {
    const t = load('#/analytics?tab=roles');
    await t.page.init(el());
    assert(t.calls.length === 1 && t.calls[0].url === '/analytics/roles', 'a Roles link requests only Roles');
    t.region = '&region=BRU';
    t.area = '&area=BE-ANT';
    t.changeWindow('1h');
    assert(t.calls.every(c => c.url === '/analytics/roles'), 'changing the window on Roles still defers the bulk load');
    const start = t.calls.length;
    t.clickTab('overview');
    t.clickTab('hashsizes');
    const urls = t.calls.slice(start).map(c => c.url);
    const expected = ['rf', 'topology', 'hash-sizes', 'relay-airtime-share']
      .map(name => '/analytics/' + name + '?region=BRU&area=BE-ANT&window=1h');
    expected.push('/analytics/channels?region=BRU&window=1h', '/analytics/hash-collisions?region=BRU&area=BE-ANT');
    assert(urls.length === 6 && expected.every(url => urls.includes(url)),
      'Overview and Hash Stats share one batch with the latest filters (got ' + JSON.stringify(urls) + ')');
  }
  {
    const t = load();
    await t.page.init(el());
    t.clickTab('roles');
    t.changeWindow('24h');
    t.answer(0, 111);
    await flush();
    const start = t.calls.length;
    t.clickTab('hashsizes');
    assert(t.calls.length === start + 6 && t.content().includes('Loading analytics'),
      'a stale batch that landed on Roles cannot supply Hash Stats after a window change');
  }

  console.log('Analytics: theme refresh while a tab loads its own data (#1778)');
  {
    const t = load('#/analytics?tab=neighbor-graph');
    await t.page.init(el());
    const controls = t.els.ngRoleChecks;
    const selection = controls.innerHTML.replace(' checked', '');
    controls.innerHTML = selection;
    t.events.emit('theme-refresh');
    assert(controls.innerHTML === selection && t.calls.length === 1,
      'Neighbor Graph keeps the changed role selection and its pending request');
  }
  {
    const t = load('#/analytics?tab=neighbor-rank');
    const content = t.els.analyticsContent = el();
    content.querySelector = selector => {
      const id = selector.slice(1);
      return t.els[id] || (t.els[id] = el());
    };
    t.els.nrRows = Object.assign(el(), { isConnected: true });
    await t.page.init(el());
    const iso = '2026-12-22T16:29:25Z';
    t.calls[0].resolve({ entries: [], snapshot_at: iso });
    await flush();
    const snap = t.els.nrSnap;
    assert(snap.textContent.includes('local ' + iso), 'Neighbor Rank formats the original snapshot');
    t.zone = 'UTC';
    t.events.emit('theme-refresh');
    assert(snap.textContent.includes('local ' + iso) && t.calls.length === 1,
      'a theme or unit change leaves Neighbor Rank search controls intact');
    t.events.emit('theme-refresh', { detail: { timestampsChanged: true } });
    assert(snap.textContent.includes('UTC ' + iso), 'a timestamp change reformats the snapshot in place');
    assert(t.calls.length === 1, 'reformatting does not restart the search or load Overview');
  }
  {
    const retries = [];
    const t = load('#/analytics?tab=distance', {
      setTimeout: (fn, ms) => retries.push({ fn, ms }), clearTimeout() {},
    });
    await t.page.init(el());
    t.events.emit('theme-refresh');
    for (const c of t.calls) c.resolve({ status: 'building', retry_after_seconds: 5 });
    await flush();
    assert(retries.length === 1 && retries[0].ms === 5000,
      'one Distance 202 schedules one retry (got ' + retries.length + ')');
    retries.shift()?.fn();
    const before = t.calls.length;
    t.events.emit('theme-refresh');
    assert(t.calls.length === before, 'a pending Distance retry is not duplicated');
  }
  {
    const t = load('#/analytics?tab=clock-health');
    await t.page.init(el());
    t.events.emit('theme-refresh');
    assert(t.calls.length === 1 && t.calls[0].url === '/api/nodes/clock-skew',
      'Clock Health keeps a single pending fetch (got ' + t.calls.length + ')');
  }

  console.log('Analytics: a tab with its own data and the bulk load');
  {
    const t = load('#/analytics?tab=prefix-tool');
    await t.page.init(el());
    assert(t.content().includes('Loading prefix data'), 'a deep-linked own-data tab renders right away');
    const prefixOnly = start => {
      const urls = t.calls.slice(start).map(c => c.url);
      return urls.length === 2 && urls.includes('/nodes') && urls.includes('/analytics/hash-sizes');
    };
    assert(prefixOnly(0), 'Prefix Tool requests only nodes and its own hash sizes');
    t.events.emit('theme-refresh');
    assert(prefixOnly(0), 'a pending Prefix Tool load is not duplicated');
    for (const c of t.calls) c.resolve(c.url === '/nodes' ? [] : {});
    await flush();
    assert(t.content().includes('No repeaters loaded'), 'Prefix Tool has finished loading');
    const beforeTheme = t.calls.length;
    t.events.emit('theme-refresh');
    assert(prefixOnly(beforeTheme), 'a theme change still refreshes Prefix Tool without bulk data');
    const beforeWindow = t.calls.length;
    t.changeWindow('7d');
    assert(prefixOnly(beforeWindow), 'a window change refreshes only Prefix Tool');
  }
  {
    const t = load('#/analytics');
    await t.page.init(el());
    t.clickTab('prefix-tool');
    t.fail(0, 'bulk failed');
    await flush();
    assert(t.content().includes('Loading prefix data'), 'a failed bulk load does not replace Prefix Tool with an error');
  }
  {
    const t = load('#/analytics');
    await t.page.init(el());
    t.clickTab('prefix-tool');
    const start = t.calls.length;
    t.answer(0, 8);
    await flush();
    assert(t.calls.length === start && t.content().includes('Loading prefix data'), 'a successful bulk load leaves Prefix Tool alone');
    t.clickTab('hashsizes');
    assert(t.calls.length === start && t.content().includes('8 packets'), 'Hash Stats reuses the completed batch');
  }

  console.log('Analytics: one click after three Route Patterns renders (#2465)');
  {
    const t = load();
    await t.page.init(el());
    t.region = '&region=BRU';
    t.els.analyticsTimeWindow.value = '7d';
    const scope = '&region=BRU&window=7d';
    const content = t.els.analyticsContent;
    content.querySelector = (selector) => selector === '#subpathList' ? t.els.subpathList : null;
    for (const lastHop of ['b001', 'b002', 'b003']) {
      // Replacing the contents gives each render a fresh list under the same tab container.
      const list = t.els.subpathList = el();
      list.parentNode = content;
      t.clickTab('subpaths');
      const pair = { path: 'Relay A → Relay B', rawHops: ['a001', lastHop], count: 1, pct: 100 };
      const empty = { subpaths: [], totalPaths: 1 };
      t.calls.at(-1).resolve({ results: [{ subpaths: [pair], totalPaths: 1, uncertainPaths: 4321 }, empty, empty, empty] });
      await flush();
      assert(t.content().includes(`data-hops="a001,${lastHop}"`), `rendered the route ending in ${lastHop}`);
      assert(t.content().includes(`${(4321).toLocaleString()} paths with an uncertain hop are left out`), 'states how many paths it leaves out');
    }
    const row = el();
    row.parentNode = t.els.subpathList;
    row.dataset.hops = 'a001,b003';
    row.closest = (selector) => selector === 'tr[data-hops]' ? row : null;
    row.dispatchEvent({ type: 'click', target: row });
    const calls = t.calls.filter((c) => c.url.startsWith('/analytics/subpath-detail?'));
    assert(calls.length === 1 && calls[0].url.endsWith('hops=a001%2Cb003' + scope),
      `one click loads the current route exactly once, in the list's region and window (got ${calls.map((c) => c.url)})`);
  }

  // The filter strings start with '&' (they are also appended to the node
  // list query), so the Prefix Tool's hash-sizes path needs its own '?';
  // /analytics/hash-sizes&region=... is no API route and the configured
  // counts read 0.
  console.log('Prefix Tool: hash-sizes request carries region and area as a query');
  for (const [region, area, want] of [
    ['&region=BRU', '', '/analytics/hash-sizes?region=BRU'],
    ['', '&area=BE-ANT', '/analytics/hash-sizes?area=BE-ANT'],
    ['&region=BRU', '&area=BE-ANT', '/analytics/hash-sizes?region=BRU&area=BE-ANT'],
    ['', '', '/analytics/hash-sizes'],
  ]) {
    const t = load('#/analytics?tab=prefix-tool');
    t.region = region;
    t.area = area;
    await t.page.init(el());
    await flush();
    const urls = t.calls.map((c) => c.url).filter((u) => u.indexOf('/analytics/hash-sizes') === 0);
    assert(urls.length > 0 && urls.every((u) => u === want),
      JSON.stringify(region + area) + ': every hash-sizes request is ' + want + ' (got ' + JSON.stringify(urls) + ')');
  }
  assert(!/requires reflashing/.test(SRC) && /set path\.hash\.mode 1<\/code> for 2-byte/.test(SRC),
    'the Prefix Tool hash size note names the CLI command and its 2-byte value (firmware docs/cli_commands.md)');

  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed > 0 ? 1 : 0);
})();
