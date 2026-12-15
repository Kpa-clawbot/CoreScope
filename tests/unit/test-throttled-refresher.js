/* Unit tests for app.js createThrottledRefresher() — the Map page's advert-triggered reload.
 *
 * Bug: map.js called loadNodes() on every WebSocket batch containing an ADVERT.
 * loadNodes() re-fetches every node (4 pages of 500, ~1.1 MB on the Spokane mesh), and adverts
 * arrive every few seconds, so one browser with Map tabs left open pulled ~6-7 GB/day from
 * production (34 GB in 5 days, 761k requests). Hidden tabs did the same.
 *
 * Fix: advert batches only call refresher.request(); the refresher merges requests, runs at
 * most once per minIntervalMs, never while the tab is hidden (onVisible() catches up), and
 * never overlaps a running refresh. These tests drive it with a fake clock and timers.
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const assert = require('assert');

let passed = 0, failed = 0;
const pending = [];
function test(name, fn) {
  const run = () => Promise.resolve().then(fn)
    .then(() => { passed++; console.log('  ✅ ' + name); })
    .catch(e => { failed++; console.log('  ❌ ' + name + ': ' + e.message); });
  pending.push(pending.length ? pending[pending.length - 1].then(run) : run());
}

function makeSandbox() {
  const ctx = {
    window: {},
    document: {
      readyState: 'complete',
      createElement: () => ({ id: '', textContent: '', innerHTML: '' }),
      head: { appendChild: () => {} },
      getElementById: () => null,
      addEventListener: () => {},
      querySelectorAll: () => [],
      querySelector: () => null,
    },
    console, Date, Infinity, Math, Array, Object, String, Number, JSON, RegExp, Error, TypeError,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    setTimeout: () => {}, clearTimeout: () => {}, setInterval: () => {}, clearInterval: () => {},
    performance: { now: () => Date.now() },
    localStorage: (() => { const s = {}; return { getItem: k => s[k] || null, setItem: (k, v) => { s[k] = String(v); }, removeItem: k => { delete s[k]; } }; })(),
    location: { hash: '' },
    CustomEvent: class CustomEvent {},
    Map, Set, Promise, URLSearchParams,
    addEventListener: () => {}, dispatchEvent: () => {},
    fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
  };
  ctx.window.addEventListener = () => {};
  ctx.window.dispatchEvent = () => {};
  vm.createContext(ctx);
  try { vm.runInContext(fs.readFileSync('public/app.js', 'utf8'), ctx); } catch (e) { /* DOM-only code past the helpers */ }
  return ctx;
}

const ctx = makeSandbox();
assert.strictEqual(typeof ctx.createThrottledRefresher, 'function', 'createThrottledRefresher is defined in app.js');

// Fake clock + timer queue.
function makeClock() {
  let t = 1000000;
  const timers = [];
  return {
    now: () => t,
    setTimeout: (fn, ms) => { const h = { fn, at: t + ms }; timers.push(h); return h; },
    clearTimeout: (h) => { const i = timers.indexOf(h); if (i >= 0) timers.splice(i, 1); },
    pendingTimers: () => timers.length,
    // advance time, firing due timers in order; await each so async refreshes settle
    advance: async (ms) => {
      const end = t + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at);
        if (!timers.length || timers[0].at > end) break;
        const h = timers.shift();
        t = h.at;
        await h.fn();
        await Promise.resolve();
      }
      t = end;
    },
  };
}
const flush = () => new Promise(r => setImmediate(r));
const MIN = 5 * 60 * 1000;

function setup({ hidden = false, refresh } = {}) {
  const clock = makeClock();
  const state = { hidden, calls: 0 };
  const r = ctx.createThrottledRefresher(refresh || (() => { state.calls++; }), {
    minIntervalMs: MIN, now: clock.now, isHidden: () => state.hidden,
    setTimeout: clock.setTimeout, clearTimeout: clock.clearTimeout,
  });
  return { r, clock, state };
}

console.log('createThrottledRefresher');

test('no request -> no refresh', async () => {
  const { clock, state } = setup();
  await clock.advance(60 * MIN);
  assert.strictEqual(state.calls, 0);
});

test('a burst of adverts right after page load -> one refresh, after the interval', async () => {
  const { r, clock, state } = setup();
  for (let i = 0; i < 50; i++) { r.request(); await clock.advance(2000); }   // 50 adverts in 100 s
  assert.strictEqual(state.calls, 0, 'not before the 5-minute interval');
  await clock.advance(MIN);
  assert.strictEqual(state.calls, 1, 'exactly one merged refresh');
});

test('steady adverts every 3 s for an hour -> at most one refresh per 5 minutes', async () => {
  const { r, clock, state } = setup();
  for (let i = 0; i < 1200; i++) { r.request(); await clock.advance(3000); }  // 60 min
  assert.ok(state.calls <= 12 && state.calls >= 11, 'got ' + state.calls + ' refreshes in 60 min (old code: 1200)');
});

test('hidden tab never fetches; showing it again catches up once', async () => {
  const { r, clock, state } = setup({ hidden: true });
  for (let i = 0; i < 100; i++) { r.request(); await clock.advance(10000); }
  assert.strictEqual(state.calls, 0, 'nothing fetched while hidden');
  state.hidden = false;
  r.onVisible();
  await clock.advance(0);
  await flush();
  assert.strictEqual(state.calls, 1, 'one refresh when shown');
});

test('tab hidden while a refresh is waiting -> it waits for onVisible', async () => {
  const { r, clock, state } = setup();
  r.request();
  state.hidden = true;
  await clock.advance(2 * MIN);
  assert.strictEqual(state.calls, 0);
  state.hidden = false;
  r.onVisible();
  await clock.advance(0);
  await flush();
  assert.strictEqual(state.calls, 1);
});

test('onVisible with nothing pending does nothing', async () => {
  const { r, clock, state } = setup();
  r.onVisible();
  await clock.advance(10 * MIN);
  assert.strictEqual(state.calls, 0);
});

test('a request during a slow refresh waits for it and the next interval (no overlap)', async () => {
  let release, running = 0, maxRunning = 0, calls = 0;
  const slow = () => { calls++; running++; maxRunning = Math.max(maxRunning, running);
    if (calls > 1) { running--; return Promise.resolve(); }      // only the first one is slow
    return new Promise(res => { release = () => { running--; res(); }; }); };
  const { r, clock } = setup({ refresh: slow });
  r.request();
  const p = clock.advance(MIN);                  // starts the refresh, which hangs
  await flush();
  r.request(); r.request();                      // arrive mid-refresh
  release(); await p; await flush();
  assert.strictEqual(calls, 1);
  await clock.advance(MIN); await flush();
  assert.strictEqual(calls, 2, 'queued request ran once after the interval');
  assert.strictEqual(maxRunning, 1, 'never two at once');
});

test('a failing refresh is logged and later requests still work', async () => {
  let calls = 0;
  const origWarn = console.warn; console.warn = () => {};
  const { r, clock } = setup({ refresh: () => { calls++; if (calls === 1) throw new Error('network'); } });
  r.request(); await clock.advance(MIN); await flush();
  r.request(); await clock.advance(MIN); await flush();
  console.warn = origWarn;
  assert.strictEqual(calls, 2);
});

test('cancel() drops a pending refresh and ignores later requests (page left)', async () => {
  const { r, clock, state } = setup();
  r.request();
  r.cancel();
  r.request();
  await clock.advance(10 * MIN);
  assert.strictEqual(state.calls, 0);
  assert.strictEqual(clock.pendingTimers(), 0);
});

test('map.js uses the refresher for adverts, not loadNodes()', () => {
  const src = fs.readFileSync('public/map.js', 'utf8');
  const start = src.indexOf('wsHandler = debouncedOnWS');
  const ws = src.slice(start, src.indexOf('});', start) + 3);   // just the advert handler
  assert.ok(/advertRefresher\.request\(\)/.test(ws), 'advert handler calls advertRefresher.request()');
  assert.ok(!/loadNodes\(\)/.test(ws), 'advert handler no longer calls loadNodes()');
  assert.ok(/advertRefresher\.cancel\(\)/.test(src), 'destroy() cancels the refresher');
  assert.ok(/removeEventListener\('visibilitychange', onMapVisibilityChange\)/.test(src), 'destroy() removes the visibility listener');
});

Promise.all(pending).then(() => {
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
});
