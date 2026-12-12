/**
 * #1563 — Round-1 review must-fix tests:
 *
 *  A. ObserversSummary aggregate counts MUST come from the SAME
 *     classifier used to render per-row dots (window.observerHealthStatus),
 *     not a parallel hardcoded threshold ladder. Regression pin for #1562:
 *     if anyone re-introduces hardcoded thresholds in the summary, this
 *     test breaks because the per-row tally and the aggregate counts
 *     disagree.
 *
 *  B. loadObservers() must guard against in-flight races: if a slow call
 *     resolves AFTER a newer call, the newer call's data wins (and the
 *     "Last updated" pill reflects the latest fetch, not the stale one).
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const { loadApiBase } = require('./api-base-sandbox');

const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');

let passed = 0, failed = 0;
function t(name, fn) {
  try {
    const r = fn();
    if (r && typeof r.then === 'function') {
      return r.then(
        () => { passed++; console.log('  ✓ ' + name); },
        (e) => { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
      );
    }
    passed++; console.log('  ✓ ' + name);
  } catch (e) {
    failed++; console.error('  ✗ ' + name + ': ' + e.message);
  }
}

function makeSandbox() {
  const ctx = {
    window: { addEventListener: () => {}, dispatchEvent: () => {} },
    document: {
      readyState: 'complete',
      createElement: () => ({ id: '', textContent: '', innerHTML: '' }),
      head: { appendChild: () => {} },
      getElementById: () => ({ innerHTML: '' }),
      addEventListener: () => {},
      querySelectorAll: () => [],
      querySelector: () => null,
    },
    console,
    Date, Math, Array, Object, Number, String, Boolean, RegExp, JSON,
    Promise, Map, Set, Symbol, Error,
    setTimeout, clearTimeout, setInterval, clearInterval,
    performance: { now: () => Date.now() },
    fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
    localStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    location: { hash: '#/observers', search: '' },
    history: { pushState: () => {} },
    navigator: { userAgent: 'node' },
    requestAnimationFrame: (cb) => setTimeout(cb, 0),
    URL,
    URLSearchParams,
  };
  ctx.window.location = ctx.location;
  ctx.window.localStorage = ctx.localStorage;
  vm.createContext(ctx);
  loadApiBase(ctx);
  return ctx;
}
function load(ctx, file) {
  vm.runInContext(fs.readFileSync(path.join(REPO_ROOT, file), 'utf8'), ctx);
  for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];
}

console.log('\n=== #1563 A. Aggregate uses same classifier as per-row dots ===');

(function runAggregateTests() {
  const ctx = makeSandbox();
  load(ctx, 'public/roles.js');
  load(ctx, 'public/app.js');
  ctx.RegionFilter = { init: () => {}, onChange: () => () => {}, offChange: () => {}, getSelected: () => null };
  ctx.registerPage = () => {};
  ctx.debouncedOnWS = () => () => {};
  ctx.offWS = () => {};
  ctx.CLIENT_TTL = { observers: 120000 };
  ctx.api = () => Promise.resolve({ observers: [] });
  ctx.makeColumnsResizable = () => {};
  ctx.TableResponsive = { register: () => {} };
  ctx.SlideOver = null;
  ctx.observerSkewSeverity = () => 'ok';
  ctx.renderSkewBadge = () => '';
  load(ctx, 'public/observers.js');

  const Summary = ctx.window.ObserversSummary;
  const healthStatus = ctx.window.observerHealthStatus;

  t('window.observerHealthStatus is exposed by observers.js', () => {
    assert.strictEqual(typeof healthStatus, 'function',
      'observers.js must expose window.observerHealthStatus so ObserversSummary can call it');
  });

  t('REGRESSION PIN: aggregate counts equal per-row tally for 10 mixed observers', () => {
    const now = Date.now();
    const obs = [
      { id: '1',  last_seen: new Date(now - 5 * 1000).toISOString() },        // green
      { id: '2',  last_seen: new Date(now - 60 * 1000).toISOString() },       // green
      { id: '3',  last_seen: new Date(now - 4 * 60 * 1000).toISOString() },   // green
      { id: '4',  last_seen: new Date(now - 9 * 60 * 1000).toISOString() },   // green
      { id: '5',  last_seen: new Date(now - 15 * 60 * 1000).toISOString() },  // yellow
      { id: '6',  last_seen: new Date(now - 30 * 60 * 1000).toISOString() },  // yellow
      { id: '7',  last_seen: new Date(now - 59 * 60 * 1000).toISOString() },  // yellow
      { id: '8',  last_seen: new Date(now - 2 * 3600 * 1000).toISOString() }, // red
      { id: '9',  last_seen: new Date(now - 24 * 3600 * 1000).toISOString() },// red
      { id: '10', last_seen: null },                                           // red
    ];
    // Per-row tally (same classifier used by the table renderer)
    let rowGreen = 0, rowYellow = 0, rowRed = 0;
    for (const o of obs) {
      const h = healthStatus(o.last_seen);
      if (h.cls === 'health-green') rowGreen++;
      else if (h.cls === 'health-yellow') rowYellow++;
      else rowRed++;
    }
    const agg = Summary.computeCounts(obs);
    assert.strictEqual(agg.online,  rowGreen,  'online ' + agg.online  + ' != per-row green ' + rowGreen);
    assert.strictEqual(agg.stale,   rowYellow, 'stale '  + agg.stale   + ' != per-row yellow ' + rowYellow);
    assert.strictEqual(agg.offline, rowRed,    'offline '+ agg.offline + ' != per-row red '   + rowRed);
    assert.strictEqual(agg.total,   obs.length);
  });

  t('source: observers.js no longer contains the old standalone `classify()` ladder', () => {
    // Defense in depth — make sure the parallel ladder isn't re-introduced.
    const src = fs.readFileSync(path.join(REPO_ROOT, 'public', 'observers.js'), 'utf8');
    // Old code had `function classify(lastSeen)` returning string 'online'/'stale'/'offline'
    // The new defaultClassify() returns { cls: 'health-*' } objects.
    assert.ok(!/function\s+classify\s*\(\s*lastSeen\s*\)\s*\{[\s\S]*?return\s+'online'/.test(src),
      'observers.js still has the legacy `classify()` returning string buckets — must be removed');
  });
})();

console.log('\n=== #1563 B. loadObservers in-flight guard ===');

(async function runInflightTests() {
  const ctx = makeSandbox();
  load(ctx, 'public/roles.js');
  load(ctx, 'public/app.js');
  ctx.RegionFilter = { init: () => {}, onChange: () => () => {}, offChange: () => {}, getSelected: () => null };
  ctx.registerPage = (name, page) => { ctx.__page = page; };
  ctx.debouncedOnWS = () => () => {};
  ctx.offWS = () => {};
  ctx.CLIENT_TTL = { observers: 120000 };
  ctx.makeColumnsResizable = () => {};
  ctx.TableResponsive = { register: () => {} };
  ctx.SlideOver = null;
  ctx.observerSkewSeverity = () => 'ok';
  ctx.renderSkewBadge = () => '';

  const cachedApi = ctx.api;
  load(ctx, 'public/observers.js');

  await t('source: loadObservers tracks a monotonic request id', () => {
    const src = fs.readFileSync(path.join(REPO_ROOT, 'public', 'observers.js'), 'utf8');
    assert.ok(/_loadObserversReqId|loadObserversReqId/.test(src),
      'observers.js must track a monotonic request id on loadObservers');
    assert.ok(/myId\s*!==\s*_loadObserversReqId/.test(src) || /myId\s*!==\s*loadObserversReqId/.test(src),
      'observers.js must compare per-call id against the latest before applying data');
  });

  await t('source: stale resolutions return early before assigning observers/_fetchedAt', () => {
    const src = fs.readFileSync(path.join(REPO_ROOT, 'public', 'observers.js'), 'utf8');
    // The guard must appear BEFORE `observers = data.observers` to actually drop stale data.
    const guardIdx = src.search(/if\s*\(\s*myId\s*!==\s*_loadObserversReqId\s*\)\s*return/);
    const assignIdx = src.search(/observers\s*=\s*data\.observers/);
    assert.ok(guardIdx > -1 && assignIdx > -1, 'both guard and assignment must exist');
    assert.ok(guardIdx < assignIdx, 'guard must come BEFORE observers assignment, else stale data still lands');
  });

  // Runtime race test: fire two calls back-to-back, resolve slow LAST,
  // assert _fetchedAt + observers reflect the SECOND (fast) call's data,
  // not the late-resolving first call.
  await t('runtime: 2nd loadObservers wins even when 1st resolves later', async () => {
    // We need a handle on loadObservers. Re-instantiate a fresh sandbox with
    // a tiny seam injected via post-load eval.
    const ctx2 = makeSandbox();
    load(ctx2, 'public/roles.js');
    load(ctx2, 'public/app.js');
    ctx2.RegionFilter = { init: () => {}, onChange: () => () => {}, offChange: () => {}, getSelected: () => null };
    ctx2.registerPage = () => {};
    ctx2.debouncedOnWS = () => () => {};
    ctx2.offWS = () => {};
    ctx2.CLIENT_TTL = { observers: 120000 };
    ctx2.makeColumnsResizable = () => {};
    ctx2.TableResponsive = { register: () => {} };
    ctx2.SlideOver = null;
    ctx2.observerSkewSeverity = () => 'ok';
    ctx2.renderSkewBadge = () => '';

    const handles = { slow: null, fast: null };
    let n = 0;
    ctx2.api = function (url) {
      if (url === '/observers') {
        n++;
        return new Promise((resolve) => {
          if (n === 1) handles.slow = () => resolve({ observers: [{ id: 'SLOW', last_seen: new Date().toISOString() }] });
          else if (n === 2) handles.fast = () => resolve({ observers: [{ id: 'FAST', last_seen: new Date().toISOString() }] });
          else resolve({ observers: [] });
        });
      }
      return Promise.resolve([]);
    };

    // Inject a seam: re-exec observers.js with a trailing line that
    // exposes loadObservers + the `observers` local + `_fetchedAt` for
    // inspection. We patch the source on the fly.
    const src = fs.readFileSync(path.join(REPO_ROOT, 'public', 'observers.js'), 'utf8');
    // Append exposure inside the IIFE by replacing the closing `})();` of
    // the second IIFE with seam code then re-closing.
    const seam =
      "\n  window.__test_loadObservers = loadObservers;\n" +
      "  window.__test_getState = function () { return { observers: observers, fetchedAt: _fetchedAt }; };\n" +
      "})();\n";
    const lastClose = src.lastIndexOf('})();');
    const patched = src.slice(0, lastClose) + seam;
    vm.runInContext(patched, ctx2);

    const load1 = ctx2.window.__test_loadObservers();
    const load2 = ctx2.window.__test_loadObservers();

    // Resolve in reverse order: fast (2nd call) first, then slow (1st call).
    handles.fast();
    await load2;
    const afterFast = ctx2.window.__test_getState();
    assert.strictEqual(afterFast.observers[0].id, 'FAST',
      'after 2nd call resolves, observers should be FAST, got ' + JSON.stringify(afterFast.observers));
    const fetchedAtAfterFast = afterFast.fetchedAt;

    handles.slow();
    await load1;
    const afterSlow = ctx2.window.__test_getState();
    assert.strictEqual(afterSlow.observers[0].id, 'FAST',
      'stale SLOW resolve must NOT clobber FAST data, got ' + JSON.stringify(afterSlow.observers));
    assert.strictEqual(afterSlow.fetchedAt, fetchedAtAfterFast,
      '_fetchedAt must NOT be updated by stale SLOW resolve (would mislead the "Last updated" pill)');
  });

  // #2683: drive the registered page with controlled timers and requests.
  const settled = () => new Promise(resolve => setImmediate(resolve));
  function mountedList(initiallyHidden = false) {
    const events = new EventTarget();
    const content = { innerHTML: 'untouched' };
    const app = { addEventListener() {}, querySelector: () => app };
    const requests = [];
    const timers = new Set();
    const subscriptions = new Set();
    ctx.document.addEventListener = events.addEventListener.bind(events);
    ctx.document.removeEventListener = events.removeEventListener.bind(events);
    ctx.document.getElementById = id => id === 'obsContent' ? content : null;
    ctx.document.hidden = initiallyHidden;
    ctx.api = url => url === '/observers'
      ? new Promise((resolve, reject) => requests.push({ resolve, reject }))
      : Promise.resolve([]);
    ctx.setInterval = cb => { timers.add(cb); return cb; };
    ctx.clearInterval = cb => timers.delete(cb);
    ctx.debouncedOnWS = cb => { subscriptions.add(cb); return cb; };
    ctx.offWS = cb => subscriptions.delete(cb);
    const visit = () => ctx.__page.init(app);
    const registrations = () => [timers.size, subscriptions.size];
    function capture() {
      // A cleared timer or a removed WS handler can already have a callback queued.
      assert.deepStrictEqual(registrations(), [1, 1], 'one active timer and packet subscription');
      const [tick] = timers;
      const [packet] = subscriptions;
      return () => { tick(); packet([{ type: 'packet' }]); };
    }
    function hide(hidden) {
      ctx.document.hidden = hidden;
      events.dispatchEvent(new Event('visibilitychange'));
    }
    return { visit, hide, requests, content, registrations, capture };
  }

  await t('an initially hidden observer page starts one timer, subscription and load only when shown', () => {
    const { visit, hide, requests, registrations } = mountedList(true);
    visit();
    assert.deepStrictEqual([...registrations(), requests.length], [0, 0, 0]);
    hide(false);
    hide(false);
    assert.deepStrictEqual([...registrations(), requests.length], [1, 1, 1]);
    hide(true);
    assert.deepStrictEqual(registrations(), [0, 0]);
    ctx.__page.destroy();
    hide(false);
    assert.deepStrictEqual([...registrations(), requests.length], [0, 0, 1]);
  });

  await t('observer timer and packets pause while hidden, catch up once and ignore past visits', () => {
    const { visit, hide, requests, registrations, capture } = mountedList();
    visit();
    const queued = capture();
    hide(true);
    queued();
    assert.strictEqual(requests.length, 1, 'only the initial load');
    hide(false);
    queued();
    assert.strictEqual(requests.length, 2, 'only the catch-up, despite both queued callbacks');
    const current = capture();
    current();
    assert.strictEqual(requests.length, 4, 'the new timer and packet handler both refresh');
    ctx.__page.destroy();
    visit();
    current();
    assert.strictEqual(requests.length, 5, 'callbacks from the old visit are inactive');
    const revisited = capture();
    revisited();
    ctx.__page.destroy();
    assert.strictEqual(requests.length, 7);
    assert.deepStrictEqual(registrations(), [0, 0]);
  });

  await t('resume fetches one fresh observer list despite a warm cache and reuses auxiliary data', async () => {
    const { visit, hide, content, capture } = mountedList();
    ctx.api = cachedApi;
    const network = [];
    let id = 'cached-list';
    ctx.window.ObserverAirtime = { badge: () => '' };
    ctx.fetch = async path => {
      network.push(path);
      const data = path === '/api/observers' ? { observers: [{ id }] } : [];
      return { ok: true, status: 200, json: () => data };
    };
    await cachedApi('/observers', { ttl: 120000 });
    id = 'fresh-list';
    visit();
    await settled();
    assert.match(content.innerHTML, /cached-list/);
    network.length = 0;
    hide(true);
    hide(false);
    await settled();
    assert.deepStrictEqual(network, ['/api/observers']);
    assert.match(content.innerHTML, /fresh-list/);
    const automatic = capture();
    automatic();
    await settled();
    ctx.__page.destroy();
    assert.deepStrictEqual(network, ['/api/observers'], 'regular refreshes keep using the cache');
  });

  for (const result of ['resolve', 'reject']) {
    for (const when of ['while hidden', 'after teardown']) {
      await t('a late observer ' + result + ' cannot render ' + when, async () => {
        const { visit, hide, requests, content } = mountedList();
        visit();
        if (when === 'while hidden') hide(true);
        else ctx.__page.destroy();
        requests[0][result](result === 'resolve' ? { observers: [] } : new Error('offline'));
        await settled();
        assert.strictEqual(content.innerHTML, 'untouched');
        if (when === 'while hidden') ctx.__page.destroy();
      });
    }
  }
})().then(() => {
  console.log('\n' + '='.repeat(40));
  console.log('  #1563 round-1: ' + passed + ' passed, ' + failed + ' failed');
  console.log('='.repeat(40));
  if (failed > 0) process.exit(1);
});
