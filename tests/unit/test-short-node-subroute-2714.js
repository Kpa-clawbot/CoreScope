/* Issue #2714: the short node URL of #772 (#/nodes/<8+ hex prefix>) must
 * also work for the node subpages, #/nodes/<prefix>/reach and
 * #/nodes/<prefix>/analytics. Those pages call /api/nodes/<key>/<page>,
 * which only takes a full 64-hex key, so the router resolves the prefix
 * through /api/nodes/<prefix> first and rewrites the address.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const vm = require('vm');
const fs = require('fs');
const path = require('path');
const assert = require('assert');

let passed = 0, failed = 0;
let chain = Promise.resolve();
// Sequential: the cases share one sandbox (location, history, app element).
function test(name, fn) {
  chain = chain.then(fn).then(
    () => { passed++; console.log('  ✅ ' + name); },
    (e) => { failed++; console.log('  ❌ ' + name + ': ' + e.message); });
}

const appSrc = fs.readFileSync(path.join(REPO_ROOT, 'public', 'app.js'), 'utf8');
const appEl = { innerHTML: '', classList: { add() {}, remove() {}, toggle() {} } };
const ctx = {
  window: { addEventListener: () => {}, dispatchEvent: () => {}, matchMedia: () => ({ matches: false }) },
  document: {
    readyState: 'complete',
    documentElement: { setAttribute: () => {}, getAttribute: () => null, classList: { add: () => {}, remove: () => {}, toggle: () => {} } },
    body: { classList: { add: () => {}, remove: () => {}, toggle: () => {} } },
    createElement: () => ({ id: '', textContent: '', innerHTML: '', classList: { add: () => {}, remove: () => {} }, setAttribute: () => {}, appendChild: () => {} }),
    head: { appendChild: () => {} },
    getElementById: (id) => (id === 'app' ? appEl : null),
    addEventListener: () => {},
    querySelectorAll: () => [],
    querySelector: () => null,
  },
  console, Date, Math, JSON, RegExp, Error, TypeError, Map, Set, Promise,
  Array, Object, String, Number, Boolean, parseInt, parseFloat, isNaN, isFinite,
  encodeURIComponent, decodeURIComponent, URLSearchParams,
  setTimeout: () => 0, clearTimeout: () => {}, setInterval: () => 0, clearInterval: () => {},
  fetch: () => Promise.resolve({ json: () => Promise.resolve({}) }),
  performance: { now: () => Date.now() },
  localStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
  location: { hash: '', search: '' },
  history: { replaceState: () => {} },
  CustomEvent: class {},
  navigator: { language: 'en-US' },
  requestAnimationFrame: () => 0,
};
ctx.globalThis = ctx;
ctx.self = ctx;
try {
  vm.createContext(ctx);
  vm.runInContext(appSrc, ctx, { filename: 'app.js' });
} catch (e) {
  console.log('  (app.js init threw: ' + e.message + ' — proceeding)');
}

const FULL = '48154de9d7a0a0c95b6962819b3321af8dc5287f9cb90054c098cc8e825b0f7b';

// Runs the resolver with a stubbed api(); returns what it did.
async function resolve(hash, apiImpl) {
  const calls = { api: [], replaced: null, navigated: 0 };
  ctx.location.hash = '#/' + hash;
  appEl.innerHTML = '';
  ctx.api = (p) => { calls.api.push(p); return apiImpl(p); };
  ctx.history.replaceState = (_s, _t, url) => { calls.replaced = url; ctx.location.hash = url; };
  ctx.navigate = () => { calls.navigated++; };
  const route = hash.split('?')[0];
  const sub = ctx.shortNodeSubroute(route.slice('nodes/'.length));
  await ctx.resolveShortNodeSubroute(sub, hash);
  return calls;
}

console.log('issue #2714 — short node URLs for subpages');

test('shortNodeSubroute exists', () => {
  assert.strictEqual(typeof ctx.shortNodeSubroute, 'function');
  assert.strictEqual(typeof ctx.resolveShortNodeSubroute, 'function');
});
test('8-char prefix + reach is a short subroute', () => {
  const s = ctx.shortNodeSubroute('48154de9/reach');
  assert.deepStrictEqual({ prefix: s.prefix, page: s.page }, { prefix: '48154de9', page: 'reach' });
});
test('prefix + analytics is a short subroute', () => {
  assert.strictEqual(ctx.shortNodeSubroute('48154DE9d7/analytics').page, 'analytics');
});
test('full 64-hex key is not a short subroute (no extra call)', () => {
  assert.strictEqual(ctx.shortNodeSubroute(FULL + '/reach'), null);
});
test('prefix under 8 chars is not a short subroute', () => {
  assert.strictEqual(ctx.shortNodeSubroute('4815/reach'), null);
});
test('plain node page and non-hex names are left alone', () => {
  assert.strictEqual(ctx.shortNodeSubroute('48154de9'), null);
  assert.strictEqual(ctx.shortNodeSubroute('my-node/reach'), null);
  assert.strictEqual(ctx.shortNodeSubroute(null), null);
});

test('resolver rewrites to the full key, keeps the query, re-routes', async () => {
  const c = await resolve('nodes/48154de9/reach?days=30', () => Promise.resolve({ node: { public_key: FULL } }));
  assert.deepStrictEqual(c.api, ['/nodes/48154de9']);
  assert.strictEqual(c.replaced, '#/nodes/' + FULL + '/reach?days=30');
  assert.strictEqual(c.navigated, 1);
});
test('ambiguous prefix (409) shows a message, no rewrite', async () => {
  const c = await resolve('nodes/48154de9/analytics', () => { const e = new Error('API 409'); e.status = 409; return Promise.reject(e); });
  assert.strictEqual(c.replaced, null);
  assert.strictEqual(c.navigated, 0);
  assert.ok(/longer prefix/i.test(appEl.innerHTML), appEl.innerHTML);
});
test('unknown prefix (404) shows a message, no rewrite', async () => {
  const c = await resolve('nodes/deadbeef/reach', () => { const e = new Error('API 404'); e.status = 404; return Promise.reject(e); });
  assert.strictEqual(c.replaced, null);
  assert.ok(/no node/i.test(appEl.innerHTML), appEl.innerHTML);
});
test('user navigated away meanwhile: no rewrite', async () => {
  const c = await resolve('nodes/48154de9/reach', () => { ctx.location.hash = '#/packets'; return Promise.resolve({ node: { public_key: FULL } }); });
  assert.strictEqual(c.replaced, null);
  assert.strictEqual(c.navigated, 0);
});

test('navigate() routes short subroutes through the resolver', () => {
  const nav = appSrc.slice(appSrc.indexOf('function navigate()'));
  assert.ok(/shortNodeSubroute\(/.test(nav) && /resolveShortNodeSubroute\(/.test(nav));
});

test('Reach page offers the short URL: 8-char prefix + /reach', () => {
  const src = fs.readFileSync(path.join(REPO_ROOT, 'public', 'node-reach.js'), 'utf8');
  assert.ok(src.includes('id="nqShortUrlBtn"'), 'button missing');
  assert.ok(/'\/#\/nodes\/' \+ String\(pubkey\)\.slice\(0, 8\) \+ '\/reach'/.test(src), 'short URL shape changed');
  assert.ok(ctx.shortNodeSubroute('48154de9/reach'), 'router must accept what the button copies');
});

chain.then(() => {
  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
});
