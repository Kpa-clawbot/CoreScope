/**
 * Tests for MCOimg v4 drawings (im4:) — the vendored decoder in
 * public/vendor/mcoimg-v4-meshmonitor-75899c7/ and its use by
 * public/mco-image.js.
 *
 * Runs every entry of the v4 reference and differential fixtures
 * (test-fixtures/mcoimg/, generated from the Dart reference codec) through the
 * vendored file: good documents must decode to the expected dump, bad ones
 * must fail with the expected error class. Then covers detection, decoding,
 * captions, drawing and on-demand loading in mco-image.js with small fakes.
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

// One sandbox per call: mco-image.js plus, optionally, the vendored v4 file.
function load(opts) {
  opts = opts || {};
  const sandbox = { console, Promise, Map, Uint8Array, Uint8ClampedArray, TextDecoder, Object, Math };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(read('public/mco-image.js'), sandbox, { filename: 'mco-image.js' });
  const M = sandbox.CSMcoImage;
  if (opts.v4) {
    for (const file of M.V4_VENDOR_FILES) {
      vm.runInContext(read('public/' + M.V4_VENDOR_DIR + file), sandbox, { filename: file });
    }
  }
  return { M, sandbox, V4: sandbox.MCOImgV4 };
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

test('vendored v4 file matches the checksum in its README', () => {
  const dir = 'public/' + real.M.V4_VENDOR_DIR;
  const readme = read(dir + 'README.md');
  for (const file of real.M.V4_VENDOR_FILES) {
    const sum = crypto.createHash('sha256').update(fs.readFileSync(path.join(REPO_ROOT, dir, file))).digest('hex');
    check(readme.includes(sum + '  ' + file), file + ' checksum ' + sum + ' not listed in README');
  }
  check(fs.existsSync(path.join(REPO_ROOT, dir, 'LICENSE')) && fs.existsSync(path.join(REPO_ROOT, dir, 'LICENSE-meshcore-open')),
    'both licences shipped');
});

test('vendored v4 file defines only window.MCOImgV4 with the expected API', () => {
  const before = new Set(Object.keys(load().sandbox));
  const { sandbox } = load({ v4: true });
  const added = Object.keys(sandbox).filter(k => !before.has(k));
  check(added.join() === 'MCOImgV4', 'globals added: ' + added.join());
  for (const fn of ['decodeV4Text', 'collectV4Captions', 'paintMcoImageV4', 'dumpV4']) {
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
  const d = M.decode(EVERY_KIND.text, { MCOImgV4: V4 });
  check(d && d.format === 'im4' && d.width === 128 && d.height === 128, JSON.stringify(d && { f: d.format, w: d.width, h: d.height }));
  check(d.document && Array.isArray(d.document.figures) && d.document.figures.length === EVERY_KIND.dump.figures.length, 'document figures');
  check(plain(d.captions).join('|') === 'Привет, mesh', 'captions ' + plain(d.captions).join('|'));
});

test('decode: im4 needs the v4 codec, and damaged im4 is null (cached)', () => {
  const { M } = load({ v4: true });
  check(M.decode(EVERY_KIND.text, { MCOImg: {}, MCOImgV3: {} }) === null, 'no v4 codec, no decode');
  check(INVALID, 'an invalid fixture that passes detection');
  let calls = 0;
  const counting = Object.assign({}, V4, { decodeV4Text: (t) => { calls++; return V4.decodeV4Text(t); } });
  check(M.decode(INVALID.text, { MCOImgV4: counting }) === null, 'invalid → null');
  check(M.decode(INVALID.text, { MCOImgV4: counting }) === null && calls === 1, 'failure cached, calls ' + calls);
});

test('decode: documents over 256 px a side are refused even if the codec allows them', () => {
  const { M } = load();
  const fake = { decodeV4Text: () => ({ document: { width: 300, height: 10, figures: [] } }), collectV4Captions: () => [] };
  check(M.decode('im4:AAAAAAA', { MCOImgV4: fake }) === null, 'oversized accepted');
});

// ── mco-image.js: drawing ───────────────────────────────────────────────────

function fakeDom() {
  const ctxCalls = [];
  const doc = {
    createElement(tag) {
      const el = { tagName: tag, style: {}, attrs: {}, setAttribute(k, v) { this.attrs[k] = String(v); } };
      if (tag === 'canvas') el.getContext = () => ({ tag: 'ctx2d' });
      return el;
    },
  };
  function span(text) {
    return {
      textContent: text, isConnected: true, children: [], attrs: { 'data-mco-state': 'pending' },
      setAttribute(k, v) { this.attrs[k] = String(v); },
      appendChild(c) { this.children.push(c); },
    };
  }
  const container = { spans: [], querySelectorAll() { return this.spans.filter(s => s.attrs['data-mco-state'] === 'pending'); } };
  return { doc, span, container, ctxCalls };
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
    loadV4Codec: () => Promise.resolve({ MCOImgV4: spy.codec }),
  });
  check(drawn === 1 && s.attrs['data-mco-state'] === 'drawn', 'drawn ' + drawn);
  check(baseLoads === 0, 'im:/im3: codecs loaded for an im4 message');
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
    loadV4Codec: () => Promise.resolve({ MCOImgV4: spy.codec }),
  });
  const canvas = s.children[0];
  check(canvas.style.width === '192px' && canvas.width === 576, canvas.style.width + ' / ' + canvas.width);
  check(canvas.attrs['aria-label'] === 'Drawing, 16 by 16', canvas.attrs['aria-label']);
  check(spy.calls[0].options.fontFamily === 'sans-serif', 'fallback font');
});

test('hydrate: a painter error keeps the message text', async () => {
  const { M } = load();
  const dom = fakeDom();
  const s = dom.span(EVERY_KIND.text);
  dom.container.spans.push(s);
  const spy = paintSpy({ throws: true });
  const drawn = await M.hydrate(dom.container, { document: dom.doc, loadV4Codec: () => Promise.resolve({ MCOImgV4: spy.codec }) });
  check(drawn === 0 && s.attrs['data-mco-state'] === 'failed', 'state ' + s.attrs['data-mco-state']);
  check(s.textContent === EVERY_KIND.text, 'text restored');
});

test('hydrate: im4 and im3 on one page load both codecs once each', async () => {
  const { M } = load();
  const dom = fakeDom();
  const v3 = JSON.parse(read('test-fixtures/mcoimg/v3-js-decoder-fixtures.json')).fixtures[0];
  dom.container.spans.push(dom.span(EVERY_KIND.text), dom.span(v3.text));
  let base = 0, v4 = 0;
  await M.hydrate(dom.container, {
    document: dom.doc,
    loadCodecs: () => { base++; return Promise.resolve(null); },
    loadV4Codec: () => { v4++; return Promise.resolve(null); },
  });
  check(base === 1 && v4 === 1, 'loads base ' + base + ' v4 ' + v4);
});

test('loadV4Codec: loads the v4 file once from its vendor folder; failures retry', async () => {
  const { M } = load();
  const win = {};
  const added = [];
  let fail = true;
  const doc = {
    createElement: () => ({}),
    head: {
      appendChild(s) {
        added.push(s.src);
        setTimeout(() => { if (fail) return s.onerror(); win.MCOImgV4 = { ok: 1 }; s.onload(); }, 0);
      },
    },
  };
  const realWarn = console.warn;
  console.warn = () => {};
  try {
    check(await M.loadV4Codec(doc, win) === null, 'failed load resolves null');
  } finally {
    console.warn = realWarn;
  }
  fail = false;
  const [a, b] = await Promise.all([M.loadV4Codec(doc, win), M.loadV4Codec(doc, win)]);
  check(a && a === b && a.MCOImgV4.ok === 1, 'retry succeeds, callers share it');
  await M.loadV4Codec(doc, win);
  check(added.length === 2 && added.every(src => src === M.V4_VENDOR_DIR + 'mcoimg-v4.global.js'), added.join());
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
