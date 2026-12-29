/* test-idle-tab-and-caches.js
 *
 * What a page does while nobody looks at it, and what it keeps:
 *  - setVisibleInterval(): no calls in a hidden tab, and one on return if a
 *    call was due;
 *  - the api() cache is bounded: a tab left open for days asks for many
 *    different paths, and expired answers were only ever overwritten;
 *  - ROLE_COLORS is not read from the computed style on every access, yet
 *    never shows an old colour.
 * Loads the real public/app.js and public/roles.js in a vm context.
 */
'use strict';
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert');
const { loadApiBase } = require('./api-base-sandbox');

const read = f => fs.readFileSync(path.join(__dirname, '../../public', f), 'utf8');
let passed = 0;
async function test(name, fn) { await fn(); passed++; console.log('  ✅ ' + name); }

function loadApp() {
  const listeners = {}, timers = new Map();
  let nextTimer = 1, requests = 0;
  const clock = { now: 1000000 };
  const document = {
    readyState: 'complete', hidden: false, body: { appendChild() {} }, createElement: () => ({ style: {} }),
    addEventListener(type, fn) { (listeners[type] = listeners[type] || new Set()).add(fn); },
    removeEventListener(type, fn) { if (listeners[type]) listeners[type].delete(fn); },
  };
  const ctx = {
    console: { log() {}, warn() {}, error() {} }, Math, Promise, Error, isFinite, parseInt, JSON, Map, Set,
    Date: { now: () => clock.now }, performance: { now: () => 0 }, window: {}, document,
    fetch: async url => { requests++; return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ url: String(url), requests }) }; },
    setTimeout: () => 0, clearTimeout() {},
    setInterval(fn) { timers.set(nextTimer, fn); return nextTimer++; }, clearInterval(id) { timers.delete(id); },
  };
  vm.createContext(ctx);
  loadApiBase(ctx);
  try { vm.runInContext(read('app.js'), ctx); } catch (e) { /* DOM-only code past the helpers */ }
  timers.clear();
  return {
    ctx, document, clock, requests: () => requests,
    tick() { [...timers.values()].forEach(fn => fn()); },
    show(visible) { document.hidden = !visible; [...(listeners.visibilitychange || [])].forEach(fn => fn()); },
    listenerCount: () => (listeners.visibilitychange || new Set()).size,
    timerCount: () => timers.size,
  };
}

(async () => {
  console.log('\n=== setVisibleInterval ===');

  await test('runs every interval while the tab is visible', () => {
    const app = loadApp();
    let calls = 0;
    app.ctx.setVisibleInterval(() => calls++, 1000);
    app.tick(); app.tick();
    assert.strictEqual(calls, 2);
  });

  await test('does nothing in a hidden tab and catches up once on return', () => {
    const app = loadApp();
    let calls = 0;
    app.ctx.setVisibleInterval(() => calls++, 1000);
    app.document.hidden = true;
    app.tick(); app.tick(); app.tick();
    assert.strictEqual(calls, 0);
    app.show(true);
    assert.strictEqual(calls, 1, 'one call on return');
    app.show(true);
    assert.strictEqual(calls, 1, 'nothing is due any more');
    app.tick();
    assert.strictEqual(calls, 2, 'the interval goes on');
  });

  await test('a short absence without a due call does not add one', () => {
    const app = loadApp();
    let calls = 0;
    app.ctx.setVisibleInterval(() => calls++, 1000);
    app.document.hidden = true;
    app.show(true);
    assert.strictEqual(calls, 0);
  });

  await test('stop() removes the timer and the listener', () => {
    const app = loadApp();
    const before = app.listenerCount();
    let calls = 0;
    const stop = app.ctx.setVisibleInterval(() => calls++, 1000);
    app.document.hidden = true;
    app.tick();
    stop();
    app.show(true);
    assert.strictEqual(calls, 0);
    assert.strictEqual(app.timerCount(), 0);
    assert.strictEqual(app.listenerCount(), before);
  });

  console.log('\n=== api() cache ===');
  const size = app => vm.runInContext('_apiCache.size', app.ctx);
  const LIMIT = 200;

  await test('holds a limited number of answers and drops the oldest', async () => {
    const app = loadApp();
    const start = app.requests();
    for (let i = 0; i < LIMIT + 50; i++) await app.ctx.api('/x/' + i, { ttl: 60000 });
    assert.strictEqual(size(app), LIMIT);
    await app.ctx.api('/x/' + (LIMIT + 49), { ttl: 60000 });
    assert.strictEqual(app.requests() - start, LIMIT + 50, 'the newest answer is still cached');
    await app.ctx.api('/x/0', { ttl: 60000 });
    assert.strictEqual(app.requests() - start, LIMIT + 51, 'the oldest one is asked for again');
  });

  await test('expired answers go before fresh ones', async () => {
    const app = loadApp();
    await app.ctx.api('/fresh', { ttl: 1e9 });
    for (let i = 1; i < LIMIT; i++) await app.ctx.api('/short/' + i, { ttl: 1000 });
    app.clock.now += 5000;
    await app.ctx.api('/new', { ttl: 1000 });
    assert.strictEqual(size(app), 2);
    const before = app.requests();
    await app.ctx.api('/fresh', { ttl: 1e9 });
    assert.strictEqual(app.requests(), before);
  });

  console.log('\n=== ROLE_COLORS ===');

  // A root element whose attribute changes reach a MutationObserver as in a
  // browser: a record at once, the callback only after the current task.
  function loadRoles({ observer = true } = {}) {
    let pending = [];
    class MutationObserver {
      constructor(callback) { this.callback = callback; }
      observe() {}
      takeRecords() { const taken = pending; pending = []; return taken; }
    }
    const changed = name => pending.push({ type: 'attributes', attributeName: name });
    const style = notify => ({
      vars: new Map(),
      setProperty(k, v) { this.vars.set(k, String(v)); notify(); },
      getPropertyValue(k) { return this.vars.get(k) || ''; },
      removeProperty(k) { this.vars.delete(k); notify(); },
    });
    const attrs = {};
    const sheet = { light: '#111111', dark: '#222222' }; // the stylesheet's --mc-role-repeater
    const root = {
      style: style(() => changed('style')),
      getAttribute: k => attrs[k] || null,
      setAttribute(k, v) { attrs[k] = v; changed(k); },
    };
    let reads = 0;
    const win = { addEventListener() {}, dispatchEvent() {} };
    const ctx = {
      console, Object, Proxy, Math, Number, String, Date, JSON, isNaN, parseInt, setTimeout, clearTimeout, window: win,
      document: { documentElement: root, body: { style: style(() => {}), getAttribute: () => null }, readyState: 'complete', addEventListener() {}, getElementById: () => null, createElement: () => ({ style: {} }), head: { appendChild() {} } },
      getComputedStyle: () => {
        reads++;
        return { getPropertyValue: k => root.style.getPropertyValue(k) || (k === '--mc-role-repeater' ? sheet[attrs['data-theme'] || 'light'] : '') };
      },
    };
    if (observer) ctx.MutationObserver = MutationObserver;
    vm.createContext(ctx);
    loadApiBase(ctx);
    ctx.CSApi.fetch = () => new Promise(() => {});
    vm.runInContext(read('roles.js'), ctx);
    return { win, root, reads: () => reads };
  }

  await test('reads the computed style once, not on every access', () => {
    const { win, reads } = loadRoles();
    assert.strictEqual(win.ROLE_COLORS.repeater, '#111111');
    const before = reads();
    for (let i = 0; i < 1000; i++) assert.strictEqual(win.ROLE_COLORS.repeater, '#111111');
    assert.strictEqual(reads(), before);
  });

  await test('follows the theme, an inline variable and its removal', () => {
    const { win, root } = loadRoles();
    assert.strictEqual(win.ROLE_COLORS.repeater, '#111111');
    root.setAttribute('data-theme', 'dark');
    assert.strictEqual(win.ROLE_COLORS.repeater, '#222222');
    root.style.setProperty('--mc-role-repeater', '#333333');
    assert.strictEqual(win.ROLE_COLORS.repeater, '#333333');
    root.style.removeProperty('--mc-role-repeater');
    assert.strictEqual(win.ROLE_COLORS.repeater, '#222222');
  });

  await test('reads live where there is no MutationObserver', () => {
    const { win, root } = loadRoles({ observer: false });
    assert.strictEqual(win.ROLE_COLORS.repeater, '#111111');
    root.setAttribute('data-theme', 'dark');
    assert.strictEqual(win.ROLE_COLORS.repeater, '#222222');
  });

  await test('follows every way to override a colour', () => {
    const { win } = loadRoles();
    assert.strictEqual(win.ROLE_COLORS.repeater, '#111111');
    win.ROLE_COLORS.repeater = '#444444'; // the customizer writes single keys
    assert.strictEqual(win.ROLE_COLORS.repeater, '#444444');
    win.ROLE_COLORS = { repeater: '#555555', room: '#666666' };
    assert.strictEqual(win.ROLE_COLORS.repeater, '#555555');
    assert.strictEqual(win.ROLE_COLORS.room, '#666666');
    win.setRoleColorOverride('repeater', '#777777');
    assert.strictEqual(win.ROLE_COLORS.repeater, '#777777');
    win.ROLE_COLORS_OVERRIDES.repeater = '#888888';
    assert.strictEqual(win.ROLE_COLORS.repeater, '#888888');
    win.setRoleColorOverride('repeater', null);
    assert.strictEqual(win.ROLE_COLORS.repeater, '#111111');
  });

  console.log(`\n${passed} passed\n`);
})().catch(e => { console.error('  ❌', e); process.exit(1); });
