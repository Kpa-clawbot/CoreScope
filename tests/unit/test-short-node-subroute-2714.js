/* Issue #2714: the short node URL of #772 (#/nodes/<8+ hex prefix>) must
 * also work for the node subpages, #/nodes/<prefix>/reach and
 * #/nodes/<prefix>/analytics. Those pages call /api/nodes/<key>/<page>,
 * which only takes a full 64-hex key, so the router resolves the prefix
 * through /api/nodes/<prefix> first and rewrites the address.
 *
 * Runs the real app.js (after deployment.js + api-base.js) and drives the
 * real navigate(); only api() and the pages are stand-ins.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const vm = require('vm');
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const { loadApiBase } = require('./api-base-sandbox');

let passed = 0, failed = 0;
let chain = Promise.resolve();
// Sequential: the cases share one sandbox (location, history, app element).
function test(name, fn) {
  chain = chain.then(fn).then(
    () => { passed++; console.log('  ✅ ' + name); },
    (e) => { failed++; console.log('  ❌ ' + name + ': ' + e.message); });
}

const classList = () => ({ add() {}, remove() {}, toggle() {}, contains() { return false; } });
const appEl = { innerHTML: '', classList: classList(), querySelector: () => null, setAttribute() {}, focus() {} };
const ctx = {
  document: {
    readyState: 'complete',
    title: '',
    documentElement: { setAttribute: () => {}, getAttribute: () => null, classList: classList() },
    body: { classList: classList() },
    createElement: () => ({ id: '', textContent: '', innerHTML: '', classList: classList(), setAttribute: () => {}, appendChild: () => {} }),
    head: { appendChild: () => {} },
    getElementById: (id) => (id === 'app' ? appEl : null),
    addEventListener: () => {},
    querySelectorAll: () => [],
    querySelector: () => null,
  },
  console, Date, Math, JSON, RegExp, Error, TypeError, Map, Set, Promise,
  Array, Object, String, Number, Boolean, parseInt, parseFloat, isNaN, isFinite,
  encodeURIComponent, decodeURIComponent, URLSearchParams, URL,
  setTimeout: () => 0, clearTimeout: () => {}, setInterval: () => 0, clearInterval: () => {},
  fetch: () => new Promise(() => {}),
  performance: { now: () => Date.now() },
  localStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
  sessionStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
  location: { hash: '', search: '', origin: 'https://mesh.example', pathname: '/', href: 'https://mesh.example/' },
  history: { replaceState: () => {} },
  CustomEvent: class {},
  navigator: { language: 'en-US' },
  requestAnimationFrame: () => 0,
  addEventListener: () => {},
  removeEventListener: () => {},
  dispatchEvent: () => {},
  matchMedia: () => ({ matches: false, addEventListener() {} }),
};
ctx.window = ctx;
ctx.globalThis = ctx;
ctx.self = ctx;
vm.createContext(ctx);
loadApiBase(ctx);
vm.runInContext(fs.readFileSync(path.join(REPO_ROOT, 'public', 'app.js'), 'utf8'), ctx, { filename: 'app.js' });

const FULL = '48154de9d7a0a0c95b6962819b3321af8dc5287f9cb90054c098cc8e825b0f7b';

// Stand-in pages that record what the router did to them.
const log = [];
ctx.registerPage('old-page', { init: () => log.push('old:init'), destroy: () => log.push('old:destroy') });
ctx.registerPage('node-reach', { init: (_c, p) => log.push('reach:init:' + p), destroy: () => log.push('reach:destroy') });
ctx.registerPage('node-analytics', { init: (_c, p) => log.push('analytics:init:' + p), destroy: () => log.push('analytics:destroy') });

const tick = () => new Promise((r) => setImmediate(r));

// Mounts old-page, then opens `hash` through the real navigate() with api()
// answering from apiImpl. Returns the api calls made.
async function open(hash, apiImpl) {
  const apiCalls = [];
  ctx.api = () => Promise.reject(new Error('unexpected api call'));
  ctx.history.replaceState = (_s, _t, url) => { ctx.location.hash = url; };
  ctx.location.hash = '#/old-page';
  ctx.navigate();
  log.length = 0;
  appEl.innerHTML = '';
  ctx.api = (p) => { apiCalls.push(p); return apiImpl(p); };
  ctx.location.hash = '#/' + hash;
  ctx.navigate();
  await tick(); await tick();
  return apiCalls;
}
const httpError = (status) => () => { const e = new Error('API ' + status); e.status = status; return Promise.reject(e); };

console.log('issue #2714 — short node URLs for subpages');

test('shortNodeSubroute: prefix + reach / analytics match, case of the hex kept', () => {
  assert.deepStrictEqual(JSON.parse(JSON.stringify(ctx.shortNodeSubroute('48154de9/reach'))), { prefix: '48154de9', page: 'reach' });
  assert.strictEqual(ctx.shortNodeSubroute('48154DE9d7/analytics').page, 'analytics');
});
test('shortNodeSubroute: full key, short prefix, names, plain node page, other case of page do not match', () => {
  assert.strictEqual(ctx.shortNodeSubroute(FULL + '/reach'), null);
  assert.strictEqual(ctx.shortNodeSubroute('4815/reach'), null);
  assert.strictEqual(ctx.shortNodeSubroute('my-node/reach'), null);
  assert.strictEqual(ctx.shortNodeSubroute('48154de9'), null);
  assert.strictEqual(ctx.shortNodeSubroute('48154de9/REACH'), null);
  assert.strictEqual(ctx.shortNodeSubroute(null), null);
});
test('nodeShortUrl builds the node and subpage short URL', () => {
  assert.strictEqual(ctx.nodeShortUrl(FULL), 'https://mesh.example/#/nodes/48154de9');
  assert.strictEqual(ctx.nodeShortUrl(FULL, 'reach'), 'https://mesh.example/#/nodes/48154de9/reach');
});
test('the URL the Reach button copies is one the router resolves', () => {
  const hash = new URL(ctx.nodeShortUrl(FULL, 'reach')).hash; // #/nodes/48154de9/reach
  assert.ok(ctx.shortNodeSubroute(hash.slice('#/nodes/'.length)));
});

test('navigate: short reach link resolves, keeps the query, inits node-reach with the full key', async () => {
  const calls = await open('nodes/48154de9/reach?days=30', () => Promise.resolve({ node: { public_key: FULL } }));
  assert.deepStrictEqual(calls, ['/nodes/48154de9']);
  assert.strictEqual(ctx.location.hash, '#/nodes/' + FULL + '/reach?days=30');
  assert.deepStrictEqual(log, ['old:destroy', 'reach:init:' + FULL + '/reach']);
});
test('navigate: short analytics link inits node-analytics with the full key', async () => {
  await open('nodes/48154de9/analytics', () => Promise.resolve({ node: { public_key: FULL } }));
  assert.deepStrictEqual(log, ['old:destroy', 'analytics:init:' + FULL + '/analytics']);
});
test('navigate: full key goes straight to the page, no lookup', async () => {
  const calls = await open('nodes/' + FULL + '/reach', () => Promise.resolve({}));
  assert.deepStrictEqual(calls, []);
  assert.deepStrictEqual(log, ['old:destroy', 'reach:init:' + FULL + '/reach']);
});
test('navigate: ambiguous prefix (409) leaves the old page and asks for a longer prefix', async () => {
  await open('nodes/48154de9/analytics', httpError(409));
  assert.deepStrictEqual(log, ['old:destroy']);
  assert.strictEqual(ctx.location.hash, '#/nodes/48154de9/analytics');
  assert.ok(/longer prefix/i.test(appEl.innerHTML), appEl.innerHTML);
});
test('navigate: unknown prefix (404) says no node found', async () => {
  await open('nodes/deadbeef/reach', httpError(404));
  assert.ok(/No node found for deadbeef/.test(appEl.innerHTML), appEl.innerHTML);
});
test('navigate: server error is not reported as an unknown node', async () => {
  await open('nodes/48154de9/reach', httpError(500));
  assert.ok(!/No node found/.test(appEl.innerHTML), appEl.innerHTML);
  assert.ok(/Could not look up node 48154de9/.test(appEl.innerHTML), appEl.innerHTML);
});
test('navigate: shows a loading message while the prefix resolves', async () => {
  ctx.api = () => Promise.reject(new Error('unexpected'));
  ctx.location.hash = '#/old-page'; ctx.navigate();
  ctx.api = () => new Promise(() => {});
  ctx.location.hash = '#/nodes/48154de9/reach'; ctx.navigate();
  assert.ok(/Opening node 48154de9/.test(appEl.innerHTML), appEl.innerHTML);
});
test('navigate: user moved on before the lookup answered, nothing is rewritten', async () => {
  const calls = await open('nodes/48154de9/reach', () => { ctx.location.hash = '#/elsewhere'; return Promise.resolve({ node: { public_key: FULL } }); });
  assert.strictEqual(calls.length, 1);
  assert.strictEqual(ctx.location.hash, '#/elsewhere');
  assert.ok(!log.some((l) => l.startsWith('reach:init')), log.join(','));
});

chain.then(() => {
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
});
