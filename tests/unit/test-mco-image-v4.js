/**
 * Tests for MCOimg v4 drawings (im4:) — the vendored MeshMonitor decoder in
 * public/vendor/mcoimg-meshmonitor-46a0d4b/ and its use by
 * public/mco-image.js.
 *
 * Runs every entry of the v4 reference and differential fixtures
 * (test-fixtures/mcoimg/, generated from the Dart reference codec) through the
 * vendored file: good documents must decode to the expected dump, bad ones
 * must fail with the expected error class. Then covers detection, decoding,
 * captions, replies, failure logging, drawing and on-demand loading in
 * mco-image.js with small fakes.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');

const vm = require('vm');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');
const assert = require('assert');

let passed = 0;
let failed = 0;
const queue = [];
function test(name, fn) { queue.push({ name, fn }); }
function check(cond, msg) { if (!cond) throw new Error(msg); }
function read(rel) { return fs.readFileSync(path.join(REPO_ROOT, rel), 'utf8'); }

// One sandbox per call: mco-image.js plus, optionally, the vendored MeshMonitor file.
function load(opts) {
  opts = opts || {};
  const sandbox = { console, Promise, Map, Uint8Array, Uint8ClampedArray, TextDecoder, Object, Math };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(read('public/mco-image.js'), sandbox, { filename: 'mco-image.js' });
  const M = sandbox.CSMcoImage;
  if (opts.v4) {
    for (const file of M.MM_VENDOR_FILES) {
      vm.runInContext(read('public/' + M.MM_VENDOR_DIR + file), sandbox, { filename: file });
    }
  }
  return { M, sandbox, V4: sandbox.MCOImgMeshMonitor };
}

const real = load({ v4: true });
const V4 = real.V4;
const fixtures = ['v4-reference-fixtures.json', 'v4-differential-fixtures.json']
  .map(f => ({ file: f, entries: JSON.parse(read('test-fixtures/mcoimg/' + f)).entries }));
const allEntries = fixtures.flatMap(f => f.entries);
// 128x128 drawing with every figure kind and the text "Привет, mesh".
const EVERY_KIND = allEntries.find(e => e.name === 'whole documents > a document with every figure kind round-trips');
const INVALID = allEntries.find(e => e.result === 'invalid' && e.text.length < 200 && /^im4:[A-Za-z0-9!#$%&()*+,./:;<=>?@[\]^_`{|}~"]{5,}$/.test(e.text));

// Plain JSON copy, so values made inside the sandbox compare with fixtures.
const plain = v => JSON.parse(JSON.stringify(v));

// ── Vendored file ───────────────────────────────────────────────────────────

test('vendored MeshMonitor file matches the checksum in its README', () => {
  const dir = 'public/' + real.M.MM_VENDOR_DIR;
  const readme = read(dir + 'README.md');
  for (const file of real.M.MM_VENDOR_FILES) {
    const sum = crypto.createHash('sha256').update(fs.readFileSync(path.join(REPO_ROOT, dir, file))).digest('hex');
    check(readme.includes(sum + '  ' + file), file + ' checksum ' + sum + ' not listed in README');
  }
  check(fs.existsSync(path.join(REPO_ROOT, dir, 'LICENSE')) && fs.existsSync(path.join(REPO_ROOT, dir, 'LICENSE-meshcore-open')),
    'both licences shipped');
});

test('vendored MeshMonitor file defines only window.MCOImgMeshMonitor with the expected API', () => {
  const before = new Set(Object.keys(load().sandbox));
  const { sandbox } = load({ v4: true });
  const added = Object.keys(sandbox).filter(k => !before.has(k));
  check(added.join() === 'MCOImgMeshMonitor', 'globals added: ' + added.join());
  for (const fn of ['decodeV3Text', 'v3ToRgba', 'decodeV4Text', 'collectV4Captions', 'paintMcoImageV4', 'dumpV4',
    'McoImageV4CodecError', 'McoImageV4TooLargeError', 'McoImageV3CodecError']) {
    check(typeof V4[fn] === 'function', fn + ' missing');
  }
});

// ── Reference fixtures through the vendored decoder ─────────────────────────

for (const { file, entries } of fixtures) {
  test(file + ': all ' + entries.length + ' entries decode, or fail with their error class', () => {
    check(entries.length > 100, 'too few entries: ' + entries.length);
    let ok = 0, rejected = 0;
    for (const e of entries) {
      const want = e.result || 'ok';
      let got, err;
      try { got = V4.decodeV4Text(e.text); } catch (x) { err = x; }
      if (want === 'ok') {
        check(!err, e.name + ': threw ' + (err && err.message));
        assert.deepStrictEqual(plain(V4.dumpV4(got)), e.dump, e.name + ': dump differs');
        ok++;
      } else {
        const cls = want === 'invalid' ? V4.McoImageV4InvalidPayloadError : V4.McoImageV4UnsupportedFormatError;
        check(err instanceof cls && err instanceof V4.McoImageV4CodecError,
          e.name + ': expected ' + want + ', got ' + (err ? err.name + ' ' + err.message : 'success'));
        rejected++;
      }
    }
    check(ok > 0 && rejected > 0, 'ok ' + ok + ' rejected ' + rejected);
  });
}

// ── mco-image.js: detection and decoding ────────────────────────────────────

test('detect and labels: im4 is an image', () => {
  const { M } = real;
  check(M.detect(EVERY_KIND.text).format === 'im4', 'detect im4');
  check(M.labelText('Heidi: ' + EVERY_KIND.text) === 'Heidi: [Image]', 'label');
  check(M.previewText(EVERY_KIND.text) === '[Image]', 'preview');
});

test('decode: im4 gives the document and its captions', () => {
  const { M } = load({ v4: true });
  const d = M.decode(EVERY_KIND.text, { MCOImgMeshMonitor: V4 });
  check(d && d.format === 'im4' && d.width === 128 && d.height === 128, JSON.stringify(d && { f: d.format, w: d.width, h: d.height }));
  check(d.document && Array.isArray(d.document.figures) && d.document.figures.length === EVERY_KIND.dump.figures.length, 'document figures');
  check(plain(d.captions).join('|') === 'Привет, mesh', 'captions ' + plain(d.captions).join('|'));
});

test('decode: im4 needs the v4 codec, and damaged im4 is null (cached)', () => {
  const { M } = load({ v4: true });
  check(M.decode(EVERY_KIND.text, { MCOImg: {} }) === null, 'no MeshMonitor codec, no decode');
  check(INVALID, 'an invalid fixture that passes detection');
  let calls = 0;
  const counting = Object.assign({}, V4, { decodeV4Text: (t) => { calls++; return V4.decodeV4Text(t); } });
  check(M.decode(INVALID.text, { MCOImgMeshMonitor: counting }) === null, 'invalid → null');
  check(M.decode(INVALID.text, { MCOImgMeshMonitor: counting }) === null && calls === 1, 'failure cached, calls ' + calls);
});

test('decode: documents over 256 px a side are refused even if the codec allows them', () => {
  const { M } = load();
  const fake = { decodeV4Text: () => ({ document: { width: 300, height: 10, figures: [] } }), collectV4Captions: () => [] };
  check(M.decode('im4:AAAAAAA', { MCOImgMeshMonitor: fake }) === null, 'oversized accepted');
});

// ── mco-image.js: drawing ───────────────────────────────────────────────────

// Minimal DOM: elements with children, attributes, listeners, and a
// textContent that, as in a browser, replaces the children when set.
function fakeEl(tag) {
  return {
    tagName: tag, style: {}, attrs: {}, children: [], listeners: {}, _text: '',
    setAttribute(k, v) { this.attrs[k] = String(v); },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
    appendChild(c) { this.children.push(c); return c; },
    addEventListener(type, fn) { this.listeners[type] = fn; },
    get textContent() { return this.children.length ? this.children.map(c => c.textContent || '').join('') : this._text; },
    set textContent(v) { this._text = String(v); this.children = []; },
  };
}

function fakeDom() {
  const ctxCalls = [];
  const doc = {
    createElement(tag) {
      const el = fakeEl(tag);
      if (tag === 'canvas') el.getContext = () => ({ tag: 'ctx2d' });
      return el;
    },
  };
  function span(text, attrs) {
    const el = fakeEl('span');
    el.textContent = text;
    el.isConnected = true;
    el.attrs = Object.assign({ 'data-mco-state': 'pending' }, attrs || {});
    return el;
  }
  const container = { spans: [], querySelectorAll() { return this.spans.filter(s => s.attrs['data-mco-state'] === 'pending'); } };
  return { doc, span, container, ctxCalls };
}

const byClass = (el, cls) => el.children.find(c => (c.className || '').split(' ').includes(cls));

// Capture console.debug while fn runs.
async function captureDebug(fn) {
  const lines = [];
  const realDebug = console.debug;
  console.debug = (...args) => lines.push(args.map(a => (a && a.message) || String(a)).join(' '));
  try { await fn(); } finally { console.debug = realDebug; }
  return lines;
}

function paintSpy(opts) {
  const calls = [];
  return {
    calls,
    codec: Object.assign({}, V4, {
      paintMcoImageV4(ctx, document, options) {
        calls.push({ ctx, document, options });
        if (opts && opts.throws) throw new Error('boom');
      },
    }),
  };
}

test('hydrate: im4 loads only the v4 file and paints at device resolution', async () => {
  const { M } = load();
  const dom = fakeDom();
  const s = dom.span(EVERY_KIND.text);
  dom.container.spans.push(s);
  const spy = paintSpy();
  let baseLoads = 0;
  const win = { devicePixelRatio: 2, getComputedStyle: () => ({ fontFamily: 'Inter, sans-serif' }) };
  const drawn = await M.hydrate(dom.container, {
    document: dom.doc, window: win,
    loadCodecs: () => { baseLoads++; return Promise.resolve(null); },
    loadMeshMonitorCodec: () => Promise.resolve({ MCOImgMeshMonitor: spy.codec }),
  });
  check(drawn === 1 && s.attrs['data-mco-state'] === 'drawn', 'drawn ' + drawn);
  check(baseLoads === 0, 'legacy im: codec loaded for an im4 message');
  const canvas = s.children[0];
  // Has text, so the 256 px target: 128 px drawing x2 = 256 css px, x2 dpr = 512 backing px.
  check(canvas.style.width === '256px' && canvas.width === 512 && canvas.height === 512, canvas.style.width + ' ' + canvas.width + 'x' + canvas.height);
  check(/mco-image-vector/.test(canvas.className), 'vector class');
  check(canvas.attrs.role === 'img' && canvas.attrs['aria-label'] === 'Drawing, 128 by 128, text: Привет, mesh', canvas.attrs['aria-label']);
  check(spy.calls.length === 1, 'paint calls ' + spy.calls.length);
  const o = spy.calls[0].options;
  check(o.pixelWidth === 512 && o.pixelHeight === 512 && o.fontFamily === 'Inter, sans-serif', JSON.stringify(o));
  check(spy.calls[0].document.width === 128, 'document passed to paint');
});

test('hydrate: device scale is capped at 3x; drawings without text use the 192 px target', async () => {
  const { M } = load();
  const noText = allEntries.find(e => (e.result || 'ok') === 'ok' && e.dump.width === 16 && e.dump.height === 16 &&
    !JSON.stringify(e.dump.figures).includes('"text"'));
  const dom = fakeDom();
  const s = dom.span(noText.text);
  dom.container.spans.push(s);
  const spy = paintSpy();
  await M.hydrate(dom.container, {
    document: dom.doc, window: { devicePixelRatio: 5 },
    loadMeshMonitorCodec: () => Promise.resolve({ MCOImgMeshMonitor: spy.codec }),
  });
  const canvas = s.children[0];
  check(canvas.style.width === '192px' && canvas.width === 576, canvas.style.width + ' / ' + canvas.width);
  check(canvas.attrs['aria-label'] === 'Drawing, 16 by 16', canvas.attrs['aria-label']);
  check(spy.calls[0].options.fontFamily === 'sans-serif', 'fallback font');
});

test('hydrate: a painter error shows "Damaged image" with the original text behind a toggle', async () => {
  const { M } = load();
  const dom = fakeDom();
  const s = dom.span(EVERY_KIND.text);
  dom.container.spans.push(s);
  const spy = paintSpy({ throws: true });
  let drawn;
  const logged = await captureDebug(async () => {
    drawn = await M.hydrate(dom.container, { document: dom.doc, loadMeshMonitorCodec: () => Promise.resolve({ MCOImgMeshMonitor: spy.codec }) });
  });
  check(drawn === 0 && s.attrs['data-mco-state'] === 'damaged', 'state ' + s.attrs['data-mco-state']);
  check(!byClass(s, 'mco-image-canvas') && byClass(s, 'mco-image-note').textContent === 'Damaged image', 'note, no canvas');
  check(byClass(s, 'mco-image-raw').textContent === EVERY_KIND.text, 'original text kept');
  check(logged.length === 1 && /im4: unexpected/.test(logged[0]), 'logged: ' + logged.join(' / '));
});

test('hydrate: the Text button shows and hides the original text, accessibly', async () => {
  const { M } = load();
  const dom = fakeDom();
  const s = dom.span(EVERY_KIND.text);
  dom.container.spans.push(s);
  await M.hydrate(dom.container, { document: dom.doc, loadMeshMonitorCodec: () => Promise.resolve({ MCOImgMeshMonitor: paintSpy().codec }) });
  const button = byClass(s, 'mco-image-text-toggle');
  const raw = byClass(s, 'mco-image-raw');
  check(button && button.tagName === 'button' && button.type === 'button' && button.textContent === 'Text', 'button');
  check(raw.tagName === 'code' && raw.hidden === true && raw.textContent === EVERY_KIND.text, 'raw text hidden at first');
  check(button.attrs['aria-controls'] === raw.id && button.attrs['aria-expanded'] === 'false', 'aria wiring');
  let stopped = false;
  button.listeners.click({ stopPropagation() { stopped = true; } });
  check(raw.hidden === false && button.attrs['aria-expanded'] === 'true' && stopped, 'shown on click, click not passed on');
  button.listeners.click();
  check(raw.hidden === true && button.attrs['aria-expanded'] === 'false', 'hidden again');
  check(s.title.indexOf('im4 drawing, 128×128\n' + EVERY_KIND.text.slice(0, 20)) === 0, 'title: ' + s.title);
});

// ── Replies (the v4 transport tail names the message a drawing answers) ─────

const REPLY = allEntries.find(e => (e.result || 'ok') === 'ok' && e.dump && e.dump.targetName === 'Bob');

test('decode: a reply drawing carries its targetName; others have none', () => {
  const { M } = load({ v4: true });
  check(REPLY, 'a fixture replying to Bob');
  const d = M.decode(REPLY.text, { MCOImgMeshMonitor: V4 });
  check(d && d.targetName === 'Bob', 'targetName ' + (d && d.targetName));
  check(M.decode(EVERY_KIND.text, { MCOImgMeshMonitor: V4 }).targetName === null, 'not a reply');
});

test('hydrate: a reply drawing shows "@name" before it, in the reply colour', async () => {
  const { M } = load({ v4: true });
  const dom = fakeDom();
  const s = dom.span(REPLY.text, { 'data-mco-reply-color': 'hsl(10, 70%, 50%)' });
  dom.container.spans.push(s);
  await M.hydrate(dom.container, { document: dom.doc, loadMeshMonitorCodec: () => Promise.resolve({ MCOImgMeshMonitor: paintSpy().codec }) });
  check(s.attrs['data-mco-state'] === 'drawn', 'state ' + s.attrs['data-mco-state']);
  const reply = s.children[0];
  check(reply.className === 'ch-reply-target mco-image-reply' && reply.textContent === '@Bob', 'reply span ' + reply.textContent);
  check(reply.style.color === 'hsl(10, 70%, 50%)', 'colour ' + reply.style.color);
  check(s.children[1].tagName === 'canvas' && /reply to Bob/.test(s.children[1].attrs['aria-label']), s.children[1].attrs['aria-label']);
});

test('placeholderHtml: the reply colour is an escaped data attribute', () => {
  const { M } = real;
  const esc = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  const html = M.placeholderHtml('im4:AAAAA', esc, { replyColor: 'red" onclick="x' });
  check(html === '<span class="mco-image" data-mco-state="pending" data-mco-reply-color="red&quot; onclick=&quot;x">im4:AAAAA</span>', html);
});

// ── Failure logging, as MeshMonitor's decode.ts ─────────────────────────────

test('decode failures are logged with console.debug by class', async () => {
  const { M } = load({ v4: true });
  const unsupported = allEntries.find(e => e.result === 'unsupported' && e.text.length < 512 &&
    /^im4:[A-Za-z0-9!#$%&()*+,./:;<=>?@[\]^_`{|}~"]{5,}$/.test(e.text));
  check(unsupported, 'an unsupported fixture that passes detection');
  const throwing = (err) => Object.assign({}, V4, { decodeV4Text: () => { throw err; } });
  const logged = await captureDebug(() => {
    M.decode(INVALID.text, { MCOImgMeshMonitor: V4 });
    M.decode(unsupported.text, { MCOImgMeshMonitor: V4 });
    M.decode('im4:AAAAAA1', { MCOImgMeshMonitor: throwing(new V4.McoImageV4TooLargeError('too many figures')) });
    M.decode('im4:AAAAAA2', { MCOImgMeshMonitor: throwing(new TypeError('bug')) });
  });
  check(logged.length === 4, 'lines: ' + logged.join(' / '));
  check(/im4: invalid/.test(logged[0]) && /im4: unsupported/.test(logged[1]) && /im4: too complex/.test(logged[2]) &&
    /im4: unexpected/.test(logged[3]), logged.join(' / '));
});

test('hydrate: im4 and im3 share one codec; a legacy im: adds the other, each loaded once', async () => {
  const { M } = load();
  const dom = fakeDom();
  const v3 = JSON.parse(read('test-fixtures/mcoimg/v3-js-decoder-fixtures.json')).fixtures[0];
  const v2 = JSON.parse(read('test-fixtures/mcoimg/v2-js-fixtures.json')).fixtures[0];
  dom.container.spans.push(dom.span(EVERY_KIND.text), dom.span(v3.text));
  let base = 0, mm = 0;
  const deps = {
    document: dom.doc,
    loadCodecs: () => { base++; return Promise.resolve(null); },
    loadMeshMonitorCodec: () => { mm++; return Promise.resolve(null); },
  };
  await M.hydrate(dom.container, deps);
  check(base === 0 && mm === 1, 'im3+im4: loads legacy ' + base + ' MeshMonitor ' + mm);
  dom.container.spans.push(dom.span(EVERY_KIND.text), dom.span(v2.text));
  await M.hydrate(dom.container, deps);
  check(base === 1 && mm === 2, 'with im:: loads legacy ' + base + ' MeshMonitor ' + mm);
});

test('loadMeshMonitorCodec: loads the file once from its vendor folder; failures retry', async () => {
  const { M } = load();
  const win = {};
  const added = [];
  let fail = true;
  const doc = {
    createElement: () => ({}),
    head: {
      appendChild(s) {
        added.push(s.src);
        setTimeout(() => { if (fail) return s.onerror(); win.MCOImgMeshMonitor = { ok: 1 }; s.onload(); }, 0);
      },
    },
  };
  const realWarn = console.warn;
  console.warn = () => {};
  try {
    check(await M.loadMeshMonitorCodec(doc, win) === null, 'failed load resolves null');
  } finally {
    console.warn = realWarn;
  }
  fail = false;
  const [a, b] = await Promise.all([M.loadMeshMonitorCodec(doc, win), M.loadMeshMonitorCodec(doc, win)]);
  check(a && a === b && a.MCOImgMeshMonitor.ok === 1, 'retry succeeds, callers share it');
  await M.loadMeshMonitorCodec(doc, win);
  check(added.length === 2 && added.every(src => src === M.MM_VENDOR_DIR + 'mcoimg-meshmonitor.global.js'), added.join());
});

(async () => {
  console.log('── MCOimg v4 drawings (im4:) ──');
  for (const t of queue) {
    try {
      await t.fn();
      passed++;
      console.log('  ✓ ' + t.name);
    } catch (e) {
      failed++;
      console.error('  ✗ ' + t.name + ': ' + e.message);
    }
  }
  console.log(`\n${passed} passed, ${failed} failed`);
  if (failed > 0) process.exit(1);
})();
