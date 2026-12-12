/* Tests for what the Perf page cards claim to measure.
 *
 * Each card must show what its value really is, and a value with no source
 * must not be shown at all.
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const assert = require('assert');
const { loadApiBase } = require('./api-base-sandbox');

let passed = 0, failed = 0;
const pending = [];
function test(name, fn) {
  pending.push(Promise.resolve().then(fn).then(
    () => { passed++; console.log(`  ✅ ${name}`); },
    (e) => { failed++; console.log(`  ❌ ${name}: ${e.message}`); }));
}

// renderPerf loads public/perf.js in a vm sandbox, answers /api/perf with
// perfData and /api/perf/sqlite with sqliteData, and returns the HTML.
async function renderPerf(perfData, sqliteData) {
  let html = '';
  const pages = {};
  const ctx = {
    window: { addEventListener: () => {}, apiPerf: null },
    document: {
      getElementById: (id) => {
        if (id === 'perfContent') return { set innerHTML(v) { html = v; } };
        if (id === 'perfReset' || id === 'perfRefresh') return { addEventListener: () => {} };
        return null;
      },
      addEventListener: () => {},
      removeEventListener: () => {},
      hidden: false,
    },
    console, Date, Math, Array, Object, String, Number, JSON, RegExp, Error, TypeError,
    parseInt, parseFloat, isNaN, isFinite, Map, Set, Promise,
    setTimeout, clearTimeout,
    setInterval: () => 1, clearInterval: () => {},
    performance: { now: () => Date.now() },
    registerPage: (name, handler) => { pages[name] = handler; },
    _apiCache: { size: 0 },
    fetch: (url) => {
      let body = null;
      if (url === '/api/perf') body = perfData;
      if (url === '/api/perf/sqlite') body = sqliteData || null;
      return Promise.resolve({ json: () => Promise.resolve(body) });
    },
  };
  ctx.window.document = ctx.document;
  ctx.globalThis = ctx;
  loadApiBase(ctx);
  vm.runInContext(fs.readFileSync('public/perf.js', 'utf8'), ctx);
  await pages.perf.init({ set innerHTML(v) {} });
  await new Promise(r => setTimeout(r, 20));
  return html;
}

function basePerf(extra) {
  return Object.assign({
    totalRequests: 10, avgMs: 5, uptime: 60, slowQueries: [], endpoints: {},
  }, extra || {});
}

test('no WAL Busy Pages card: its value came from a WAL checkpoint', async () => {
  const html = await renderPerf(basePerf({
    sqlite: { dbSizeMB: 1, walSizeMB: 0.1, freelistMB: 0, rows: {},
      walPages: { total: 0, checkpointed: 0, busy: 0 } },
  }));
  assert.ok(html.includes('DB Size'), 'SQLite section must render');
  assert.ok(!html.includes('WAL Busy Pages'), 'WAL Busy Pages card must not render');
});

test('Slow card shows the total, the list says it is the newest 20 of it', async () => {
  const slow = [];
  for (let i = 0; i < 20; i++) slow.push({ path: '/api/x', ms: 150, time: '2026-01-01T00:00:00Z', status: 503 });
  const html = await renderPerf(basePerf({ slowQueries: slow, slowQueriesTotal: 75 }));
  assert.ok(/<div class="perf-num">75<\/div><div class="perf-label">Slow \(&gt;100ms\)/.test(html),
    'Slow card must show slowQueriesTotal (75), not the list length (20)');
  assert.ok(html.includes('newest 20 of 75'), 'slow list heading must say newest 20 of 75');
  assert.ok(html.includes('<td>503</td>'), 'slow list must show the recorded status');
});

Promise.all(pending).then(() => {
  console.log(`\n${passed} passed, ${failed} failed\n`);
  process.exit(failed ? 1 : 0);
});
