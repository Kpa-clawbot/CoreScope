/**
 * Software-rendered browsers (no GPU: no WebGL, or WebGL on SwiftShader,
 * llvmpipe and the like) pay for every backdrop blur on every frame. app.js
 * marks them with html.cs-software-render so the Live page can drop the blur
 * there and keep it for everyone else. These tests run the real app.js
 * functions in a vm sandbox with stubbed WebGL contexts.
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const assert = require('assert');
const { loadApiBase } = require('./api-base-sandbox');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log(`  ✅ ${name}`); }
  catch (e) { failed++; console.log(`  ❌ ${name}: ${e.message}`); }
}

function makeCtx() {
  const ctx = {
    console, Date, Math, Promise, Error, isFinite, parseInt, JSON, Map, Set,
    performance: { now: () => 0 },
    window: {},
    document: { readyState: 'complete', body: { appendChild() {} }, createElement: () => ({ style: {} }) },
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => null }, json: async () => ({}) }),
    setTimeout: () => 0, setInterval: () => 0, clearInterval: () => {},
  };
  vm.createContext(ctx);
  loadApiBase(ctx);
  // app.js expects a full browser; the functions under test are hoisted
  // declarations, so they exist even if later top-level code throws here.
  try { vm.runInContext(fs.readFileSync('public/app.js', 'utf8'), ctx); } catch (e) { /* see above */ }
  return ctx;
}

const DEBUG_EXT = { UNMASKED_RENDERER_WEBGL: 0x9246 };
// A WebGL context stub. renderer: what the debug extension reports, or
// undefined when the extension is unavailable (then gl.RENDERER says `plain`).
function gl(renderer, plain) {
  const lost = { called: false };
  return {
    RENDERER: 0x1F01,
    lost,
    getExtension(name) {
      if (name === 'WEBGL_debug_renderer_info') return renderer === undefined ? null : DEBUG_EXT;
      if (name === 'WEBGL_lose_context') return { loseContext() { lost.called = true; } };
      return null;
    },
    getParameter(p) {
      if (p === DEBUG_EXT.UNMASKED_RENDERER_WEBGL) return renderer;
      if (p === 0x1F01) return plain || 'WebKit WebGL';
      return null;
    },
  };
}

const ctx = makeCtx();
const isSoftware = ctx.isSoftwareRenderer;
const mark = ctx.markSoftwareRendering;

console.log('\n=== app.js: software-rendering detection ===');

test('isSoftwareRenderer and markSoftwareRendering are defined', () => {
  assert.strictEqual(typeof isSoftware, 'function');
  assert.strictEqual(typeof mark, 'function');
});

if (typeof isSoftware === 'function') {
  test('no WebGL at all counts as software', () => {
    assert.strictEqual(isSoftware(null), true);
  });
  test('SwiftShader (Chrome without a GPU) counts as software', () => {
    assert.strictEqual(isSoftware(gl('ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (Subzero) (0x0000C0DE)), SwiftShader driver)')), true);
    assert.strictEqual(isSoftware(gl('Google SwiftShader')), true);
  });
  test('llvmpipe and softpipe (Mesa software) count as software', () => {
    assert.strictEqual(isSoftware(gl('llvmpipe (LLVM 15.0.7, 256 bits)')), true);
    assert.strictEqual(isSoftware(gl('softpipe')), true);
  });
  test('Microsoft Basic Render Driver counts as software', () => {
    assert.strictEqual(isSoftware(gl('ANGLE (Microsoft, Microsoft Basic Render Driver Direct3D11 vs_5_0 ps_5_0, D3D11)')), true);
  });
  test('a real GPU is hardware', () => {
    assert.strictEqual(isSoftware(gl('ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)')), false);
    assert.strictEqual(isSoftware(gl('Mesa Intel(R) UHD Graphics 620 (KBL GT2)')), false);
    assert.strictEqual(isSoftware(gl('Apple M2')), false);
  });
  test('without the debug extension, gl.RENDERER decides', () => {
    assert.strictEqual(isSoftware(gl(undefined, 'WebKit WebGL')), false, 'a masked renderer counts as hardware');
    assert.strictEqual(isSoftware(gl(undefined, 'llvmpipe')), true);
  });
}

if (typeof mark === 'function') {
  function doc(context) {
    const classes = new Set();
    const attrs = {};
    return {
      classes, attrs,
      documentElement: {
        classList: { toggle(c, on) { if (on) classes.add(c); else classes.delete(c); } },
        setAttribute(n, v) { attrs[n] = v; },
      },
      createElement: () => ({ getContext: () => context }),
    };
  }
  test('markSoftwareRendering sets the class on a software renderer and frees the context', () => {
    const g = gl('Google SwiftShader');
    const d = doc(g);
    assert.strictEqual(mark(d), true);
    assert.ok(d.classes.has('cs-software-render'));
    assert.strictEqual(g.lost.called, true, 'the probe context should be released');
    assert.strictEqual(d.attrs['data-render-probe'], 'software', 'the probe should record its result');
  });
  test('markSoftwareRendering leaves the class off on a GPU', () => {
    const d = doc(gl('Apple M2'));
    assert.strictEqual(mark(d), false);
    assert.ok(!d.classes.has('cs-software-render'));
    assert.strictEqual(d.attrs['data-render-probe'], 'gpu', 'the probe should record its result');
  });
  test('markSoftwareRendering treats a throwing getContext as software', () => {
    const d = doc(null);
    d.createElement = () => ({ getContext() { throw new Error('blocked'); } });
    assert.strictEqual(mark(d), true);
    assert.ok(d.classes.has('cs-software-render'));
  });
}

const schedule = ctx.scheduleSoftwareRenderProbe;
test('scheduleSoftwareRenderProbe is defined', () => {
  assert.strictEqual(typeof schedule, 'function');
});
if (typeof schedule === 'function') {
  // A busy page (the Live map animating every frame) may never be idle, so
  // the probe must not wait for idle time without a deadline.
  test('the idle-time probe has a deadline of at most 2 s', () => {
    let opts = null, fn = null;
    const win = { requestIdleCallback(f, o) { fn = f; opts = o; } };
    const d = { documentElement: { classList: { toggle() {} }, setAttribute() {} }, createElement: () => ({ getContext: () => null }) };
    schedule(win, d);
    assert.ok(fn, 'requestIdleCallback should be used when available');
    assert.ok(opts && opts.timeout > 0 && opts.timeout <= 2000, `timeout should be set and <= 2000 ms, got ${JSON.stringify(opts)}`);
  });
  test('without requestIdleCallback the probe runs on a timer', () => {
    let delay = null, fn = null;
    const classes = new Set();
    const win = {};
    ctx.setTimeout = (f, ms) => { fn = f; delay = ms; return 0; };
    const d = { documentElement: { classList: { toggle(c, on) { if (on) classes.add(c); } }, setAttribute() {} }, createElement: () => ({ getContext: () => null }) };
    schedule(win, d);
    assert.ok(fn && delay <= 2000, `expected a timer of at most 2000 ms, got ${delay}`);
    fn();
    assert.ok(classes.has('cs-software-render'), 'the timer should run the probe');
  });
  test('a probe that throws leaves the page alone', () => {
    let fn = null;
    const win = { requestIdleCallback(f) { fn = f; } };
    schedule(win, { createElement() { throw new Error('no canvas'); }, documentElement: {} });
    assert.doesNotThrow(() => fn());
  });
}

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
