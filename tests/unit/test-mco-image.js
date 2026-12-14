/**
 * Tests for public/mco-image.js — MCOimg chat images (im:, im3:, imN:).
 *
 * Runs the real vendored decoders (public/vendor/mcoimg-*: HDDen's for im:,
 * MeshMonitor's for im3:) against the upstream cross-runtime fixtures in
 * test-fixtures/mcoimg/, then covers detection, unsupported revisions, size
 * caps, colour mapping, the decode cache, drawing, the damaged-image note and
 * on-demand loading with small fakes for the DOM.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');

const vm = require('vm');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

let passed = 0;
let failed = 0;
const queue = [];
function test(name, fn) { queue.push({ name, fn }); }

function check(cond, msg) {
  if (!cond) throw new Error(msg);
}

function read(rel) { return fs.readFileSync(path.join(REPO_ROOT, rel), 'utf8'); }

// One sandbox per call: mco-image.js plus, optionally, the vendored codecs.
function load(opts) {
  opts = opts || {};
  const sandbox = { console, Promise, Map, Uint8Array, Uint8ClampedArray, TextDecoder, Object, Math };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(read('public/mco-image.js'), sandbox, { filename: 'mco-image.js' });
  const M = sandbox.CSMcoImage;
  if (opts.codecs) {
    for (const file of M.VENDOR_FILES) {
      vm.runInContext(read('public/' + M.VENDOR_DIR + file), sandbox, { filename: file });
    }
    for (const file of M.MM_VENDOR_FILES) {
      vm.runInContext(read('public/' + M.MM_VENDOR_DIR + file), sandbox, { filename: file });
    }
  }
  return { M, sandbox, codecs: opts.codecs ? { MCOImg: sandbox.MCOImg, MCOImgMeshMonitor: sandbox.MCOImgMeshMonitor } : null };
}

const real = load({ codecs: true });
const v3Fixtures = JSON.parse(read('test-fixtures/mcoimg/v3-js-decoder-fixtures.json')).fixtures;
const v2Fixtures = JSON.parse(read('test-fixtures/mcoimg/v2-js-fixtures.json')).fixtures;

// A valid image used across tests (4x2 master4, from the v3 fixtures).
const SAMPLE = v3Fixtures.find(f => f.name === 'rawGlobal');

// ── Vendored files ──────────────────────────────────────────────────────────

test('vendored codecs match the checksums in their README (unmodified upstream)', () => {
  const dir = 'public/' + real.M.VENDOR_DIR;
  const readme = read(dir + 'README.md');
  for (const file of real.M.VENDOR_FILES) {
    const sum = crypto.createHash('sha256').update(fs.readFileSync(path.join(REPO_ROOT, dir, file))).digest('hex');
    check(readme.includes(sum + '  ' + file), file + ' checksum ' + sum + ' not listed in README');
  }
  check(fs.existsSync(path.join(REPO_ROOT, dir, 'LICENSE')), 'vendored LICENSE missing');
});

test('index.html loads mco-image.js before channels.js', () => {
  const html = read('public/index.html');
  const a = html.indexOf('src="mco-image.js?v=__BUST__"');
  const b = html.indexOf('src="channels.js?v=__BUST__"');
  check(a > 0 && b > a, 'mco-image.js must be a cache-busted script before channels.js');
});

// ── Upstream fixtures through the real decoders ─────────────────────────────

function expectFixture(M, codecs, f) {
  const out = M.decode(f.text, codecs);
  check(out, f.name + ': decoded to null');
  check(out.width === f.width && out.height === f.height,
    f.name + ': size ' + out.width + 'x' + out.height + ', want ' + f.width + 'x' + f.height);
  const profile = codecs.MCOImg.PaletteProfile[f.paletteProfile];
  check(Number.isInteger(profile), f.name + ': unknown profile ' + f.paletteProfile);
  const want = M.toRgba({
    width: f.width, height: f.height, paletteProfile: profile,
    pixels: f.pixels, transparentColor: f.transparentColor == null ? null : f.transparentColor,
  }, codecs.MCOImg);
  check(Buffer.compare(Buffer.from(out.rgba), Buffer.from(want)) === 0, f.name + ': pixels differ');
}

// im3: is decoded by MeshMonitor's v3 decoder; the expected pixels come from
// the fixture's palette indexes through HDDen's palette tables, so this also
// checks the two codecs agree on every colour.
test('all ' + v3Fixtures.length + ' upstream v3 (im3:) fixtures decode to their expected pixels', () => {
  check(v3Fixtures.length > 30, 'fixture file looks truncated');
  for (const f of v3Fixtures) {
    check(real.M.detect(f.text) && real.M.detect(f.text).format === 'im3', f.name + ': not detected as im3');
    expectFixture(real.M, real.codecs, f);
  }
});

test('all ' + v2Fixtures.length + ' upstream legacy (im:) fixtures decode to their expected pixels', () => {
  check(v2Fixtures.length >= 6, 'fixture file looks truncated');
  for (const f of v2Fixtures) {
    check(real.M.detect(f.text) && real.M.detect(f.text).format === 'im', f.name + ': not detected as im');
    expectFixture(real.M, real.codecs, f);
  }
});

// A real on-air message, quoted in Yeraze/meshmonitor#6586 (reported there as 48x22).
// The E2E seed (tests/e2e/test-mco-image-e2e.js) uses the same string.
const REAL_WORLD_IM3 = 'im3:2nTxb8bL@u#f!+~Xv(}LpQrfRJ+tBMPKr*JTvu0t6EbJbeD"%qhto7o)L(:>=5Mf%u}"[7EE%MACq%H"EA';

test('a real-world im3 message decodes to 48x22', () => {
  const out = real.M.decode(REAL_WORLD_IM3, real.codecs);
  check(out, 'decoded to null');
  check(out.width === 48 && out.height === 22, 'size ' + out.width + 'x' + out.height);
});

// The one upstream transparent fixture declares a transparent colour its
// pixels never use; alpha 0 itself is covered by the toRgba test below.
test('transparent v3 fixtures: alpha is 0 exactly where a pixel is the transparent colour', () => {
  const withTc = v3Fixtures.filter(x => x.transparentColor != null);
  check(withTc.length > 0, 'no transparent fixture upstream');
  for (const f of withTc) {
    const out = real.M.decode(f.text, real.codecs);
    f.pixels.forEach((p, i) => {
      const a = out.rgba[i * 4 + 3];
      check((p === f.transparentColor) === (a === 0), f.name + ': pixel ' + i + ' alpha ' + a);
    });
  }
});

// ── Detection ───────────────────────────────────────────────────────────────

test('detect: strict, whole-message, case-sensitive prefixes', () => {
  const { M } = real;
  const p = SAMPLE.text.slice(4);
  check(M.detect('im3:' + p).format === 'im3', 'im3');
  check(M.detect('  im3:' + p + '\n').format === 'im3', 'surrounding whitespace is trimmed');
  check(M.detect('im:' + p).format === 'im', 'legacy im:');
  check(M.detect('IM3:' + p) === null, 'uppercase prefix');
  check(M.detect('hey im3:' + p) === null, 'text before the image');
  check(M.detect('im3:' + p + ' nice') === null, 'text after the image (space is not Base91)');
  check(M.detect('im4:' + p).format === 'im4', 'im4 (decoded by the v4 vendor file)');
  check(M.detect('IM4:' + p) === null, 'uppercase im4 prefix');
  check(M.detect('im3:' + p).supported && M.detect('im4:' + p).supported && M.detect('im:' + p).supported, 'decodable formats');
  check(M.detect('IM5:' + p) === null && M.detect('im16:' + p) === null && M.detect('im03:' + p) === null &&
    M.detect('im-1:' + p) === null && M.detect('im1a:' + p) === null, 'revision must be 0..15 in plain digits');
  check(M.detect('im3:abcd') === null, 'payload under 5 chars');
  check(M.detect("im3:abc-def") === null && M.detect("im3:abc'def") === null && M.detect('im3:abc\\def') === null,
    'characters outside Base91 (- \' \\)');
  check(M.detect('im3:' + 'A'.repeat(508)) !== null, '512 chars total is allowed');
  check(M.detect('im3:' + 'A'.repeat(509)) === null, 'over 512 chars');
  check(M.detect(null) === null && M.detect(undefined) === null && M.detect(42) === null, 'non-strings');
  check(M.detect('hello world') === null && M.detect('') === null, 'ordinary text');
});

test('detect: any other MCOimg revision imN: (0..15) is an image without a decoder', () => {
  const { M } = real;
  const p = SAMPLE.text.slice(4);
  for (const n of [0, 1, 2, 5, 7, 10, 15]) {
    const hit = M.detect('im' + n + ':' + p);
    check(hit && hit.format === 'im' + n && hit.revision === n && hit.supported === false, 'im' + n + ': ' + JSON.stringify(hit));
  }
  check(M.labelText('Gus: im7:' + p) === 'Gus: [Image]' && M.previewText('im7:' + p) === '[Image]', 'labels');
  check(M.decode('im7:' + p, real.codecs) === null, 'nothing to decode it with');
});

test('previewText: images become [Image], even when the preview was truncated', () => {
  const { M } = real;
  check(M.previewText(SAMPLE.text) === '[Image]', 'full image');
  check(M.previewText(SAMPLE.text.slice(0, 10) + '…') === '[Image]', 'truncated with …');
  check(M.previewText('just chatting') === 'just chatting', 'plain text unchanged');
  check(M.previewText('') === '' && M.previewText(null) === null, 'empty values unchanged');
});

// ── Decoding guards ─────────────────────────────────────────────────────────

test('findImage: bare images and "Sender: image" texts, nothing else', () => {
  const M = real.M;
  const bare = M.findImage('  ' + SAMPLE.text + ' ');
  check(bare && bare.sender === '' && bare.image === SAMPLE.text, 'bare ' + JSON.stringify(bare));
  const withSender = M.findImage('Alice: ' + SAMPLE.text);
  check(withSender && withSender.sender === 'Alice' && withSender.image === SAMPLE.text, 'sender ' + JSON.stringify(withSender));
  check(M.findImage('Alice: look at ' + SAMPLE.text) === null, 'image inside a sentence');
  check(M.findImage('x'.repeat(50) + ': ' + SAMPLE.text) === null, 'sender of 50+ chars is not a sender');
  check(M.findImage('Alice: hello') === null && M.findImage('') === null && M.findImage(null) === null, 'plain/empty');
});

test('labelText: "Sender: [Image]" or "[Image]"; other text unchanged', () => {
  const M = real.M;
  check(M.labelText('Alice: ' + SAMPLE.text) === 'Alice: [Image]', 'with sender');
  check(M.labelText(SAMPLE.text) === '[Image]', 'bare');
  check(M.labelText('Alice: hello') === 'Alice: hello', 'plain text');
  check(M.labelText(undefined) === undefined, 'non-string passes through');
});

test('decode: damaged payloads and look-alike chat return null', () => {
  const { M, codecs } = real;
  check(M.decode('im3:' + SAMPLE.text.slice(4, 8) + 'zzzzzzzz', codecs) === null, 'damaged im3');
  check(M.decode('im:hello', codecs) === null, 'chat that only looks like im:');
  check(M.decode('hello', codecs) === null, 'not an image');
  check(M.decode(SAMPLE.text, null) === null, 'codecs not loaded');
});

// Codecs that "decode" any text to `image`: MeshMonitor's shape for im3:,
// HDDen's for im:.
function fakeCodecs(image, counter) {
  const decodeOnce = () => { if (counter) counter.n++; return image; };
  return {
    MCOImg: {
      MCOImageCodec: function () { this.decode = decodeOnce; },
      getPalette: () => [0xff000000, 0xffffffff], DynamicGlobal512: [],
    },
    MCOImgMeshMonitor: {
      decodeV3Text: decodeOnce,
      v3ToRgba: img => new Uint8ClampedArray(img.width * img.height * 4),
    },
  };
}

test('decode: size caps reject images over 256 px a side or 65,536 pixels', () => {
  const { M } = load();
  const big = (w, h) => ({ width: w, height: h, paletteProfile: 0, pixels: new Array(w * h).fill(0) });
  check(M.decode(SAMPLE.text, fakeCodecs(big(256, 256))) !== null, '256x256 allowed');
  M.clearCache();
  check(M.decode(SAMPLE.text, fakeCodecs(big(257, 1))) === null, 'width over 256');
  M.clearCache();
  check(M.decode(SAMPLE.text, fakeCodecs({ width: 2, height: 2, paletteProfile: 0, pixels: [0] })) === null,
    'pixel count not matching the size');
});

test('decode cache: repeats are free, failures are cached, size stays bounded', () => {
  const { M } = load();
  const counter = { n: 0 };
  const codecs = fakeCodecs({ width: 1, height: 1, paletteProfile: 0, pixels: [1] }, counter);
  M.decode(SAMPLE.text, codecs);
  M.decode(SAMPLE.text, codecs);
  check(counter.n === 1, 'second decode of the same text should hit the cache, got ' + counter.n + ' decodes');

  const limit = M.limits.CACHE_MAX_ENTRIES;
  const texts = [];
  for (let i = 0; i < limit + 6; i++) texts.push('im3:AAAAA' + String.fromCharCode(65 + (i % 26)) + i);
  counter.n = 0;
  texts.forEach(t => M.decode(t, codecs));
  check(counter.n === texts.length, 'each new text decodes once');
  M.decode(texts[texts.length - 1], codecs);
  check(counter.n === texts.length, 'newest entry still cached');
  M.decode(texts[0], codecs);
  check(counter.n === texts.length + 1, 'oldest entry was evicted');

  const failing = fakeCodecs(null, counter);
  failing.MCOImgMeshMonitor.decodeV3Text = () => { counter.n++; throw new Error('bad'); };
  counter.n = 0;
  const realDebug = console.debug;
  console.debug = () => {};
  try {
    M.decode('im3:BBBBBB', failing);
    M.decode('im3:BBBBBB', failing);
  } finally {
    console.debug = realDebug;
  }
  check(counter.n === 1, 'a failed decode is remembered, not retried on every render');
});

test('decode cache: total cached pixels stay under the budget', () => {
  const { M } = load();
  const counter = { n: 0 };
  const side = 256;
  const codecs = fakeCodecs({ width: side, height: side, paletteProfile: 0, pixels: new Array(side * side).fill(0) }, counter);
  const fit = Math.floor(M.limits.CACHE_MAX_PIXELS / (side * side));
  for (let i = 0; i <= fit; i++) M.decode('im3:CCCCC' + i, codecs);
  counter.n = 0;
  M.decode('im3:CCCCC0', codecs);
  check(counter.n === 1, 'oldest large image evicted once the pixel budget is exceeded');
});

// ── Colour mapping and sizing ───────────────────────────────────────────────

test('toRgba: fixed palettes, the shared dynamic table, unknown indexes', () => {
  const { M } = real;
  const pal = { getPalette: () => [0xff112233, 0x80445566], DynamicGlobal512: [0xffaabbcc] };
  const fixed = M.toRgba({ width: 3, height: 1, paletteProfile: 1, pixels: [0, 1, 7], transparentColor: null }, pal);
  check(Array.from(fixed).join() === [0x11, 0x22, 0x33, 255, 0x44, 0x55, 0x66, 0x80, 0, 0, 0, 255].join(),
    'fixed palette ARGB → RGBA, unknown index → opaque black: ' + Array.from(fixed));
  const dyn = M.toRgba({ width: 1, height: 1, paletteProfile: 12, pixels: [0], transparentColor: null }, pal);
  check(Array.from(dyn).join() === [0xaa, 0xbb, 0xcc, 255].join(), 'dynamic profile reads DynamicGlobal512');
  const clear = M.toRgba({ width: 2, height: 1, paletteProfile: 1, pixels: [0, 1], transparentColor: 1 }, pal);
  check(clear[3] === 255 && clear[7] === 0, 'transparent colour gets alpha 0');
});

test('displaySize: whole-number upscale, longest side at most 192 px', () => {
  const { M } = real;
  const s = (w, h) => { const r = M.displaySize(w, h); return r.width + 'x' + r.height; };
  check(s(4, 2) === '192x96', '4x2 → ' + s(4, 2));
  check(s(48, 22) === '192x88', '48x22 → ' + s(48, 22));
  check(s(100, 50) === '100x50', '100x50 stays 1x → ' + s(100, 50));
  check(s(256, 100) === '192x75', '256x100 scales down → ' + s(256, 100));
  check(s(1, 1) === '192x192', '1x1 → ' + s(1, 1));
});

// ── DOM: placeholder, hydrate, loading ──────────────────────────────────────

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
  const painted = [];
  const doc = {
    createElement(tag) {
      const el = fakeEl(tag);
      if (tag === 'canvas') {
        el.getContext = () => ({
          createImageData: (w, h) => ({ width: w, height: h, data: new Uint8ClampedArray(w * h * 4) }),
          putImageData: (img) => painted.push(img),
        });
      }
      return el;
    },
  };
  function span(text, connected) {
    const el = fakeEl('span');
    el.textContent = text;
    el.isConnected = connected !== false;
    el.attrs['data-mco-state'] = 'pending';
    return el;
  }
  const container = { spans: [], querySelectorAll() { return this.spans.filter(s => s.attrs['data-mco-state'] === 'pending'); } };
  return { doc, span, container, painted };
}

const byClass = (el, cls) => el.children.find(c => (c.className || '').split(' ').includes(cls));

test('placeholderHtml: escapes the text and marks it pending', () => {
  const { M } = real;
  const esc = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  const html = M.placeholderHtml('im3:<a>&"', esc);
  check(html === '<span class="mco-image" data-mco-state="pending">im3:&lt;a&gt;&amp;&quot;</span>', html);
});

test('hydrate: draws good images, "Damaged image" for bad ones, skips detached nodes', async () => {
  const { M, codecs } = load({ codecs: true });  // fresh decode cache, so the failure is logged
  const dom = fakeDom();
  const good = dom.span(SAMPLE.text);
  const bad = dom.span('im3:' + SAMPLE.text.slice(4, 8) + 'zzzzzzzz');
  const gone = dom.span(SAMPLE.text, false);
  dom.container.spans.push(good, bad, gone);
  let drawn;
  const realDebug = console.debug;
  const logged = [];
  console.debug = (...a) => logged.push(a.join(' '));
  try {
    drawn = await M.hydrate(dom.container, { document: dom.doc, loadMeshMonitorCodec: () => Promise.resolve(codecs) });
  } finally {
    console.debug = realDebug;
  }
  check(drawn === 1, 'drawn count ' + drawn);
  check(good.attrs['data-mco-state'] === 'drawn' && good.children[0].tagName === 'canvas', 'good image drawn');
  const canvas = good.children[0];
  check(canvas.width === 4 && canvas.height === 2 && canvas.style.width === '192px', 'canvas sized from the image');
  check(canvas.attrs.role === 'img' && /4 by 2/.test(canvas.attrs['aria-label']), 'canvas has an accessible label');
  check(good.children.length === 3 && byClass(good, 'mco-image-raw').textContent === SAMPLE.text &&
    byClass(good, 'mco-image-raw').hidden === true, 'fallback text replaced; original behind the Text button');
  check(good.title.indexOf('im3 image, 4×2\n') === 0, 'title ' + good.title);
  check(dom.painted.length === 1 && dom.painted[0].data.length === 4 * 2 * 4, 'pixels written once');
  check(bad.attrs['data-mco-state'] === 'damaged' && byClass(bad, 'mco-image-note').textContent === 'Damaged image' &&
    byClass(bad, 'mco-image-raw').textContent === bad.children[2].textContent && /^im3:/.test(byClass(bad, 'mco-image-raw').textContent),
    'bad image: note, original text kept');
  check(logged.length === 1 && /^\[mco-image\] im3: invalid/.test(logged[0]), 'failure logged: ' + logged.join(' / '));
  check(gone.attrs['data-mco-state'] === 'pending' && gone.children.length === 0, 'detached node untouched');
});

test('hydrate: an unknown revision shows "Unsupported image format (imN)" and loads no codec', async () => {
  const { M } = load();
  const dom = fakeDom();
  const s = dom.span('im7:' + SAMPLE.text.slice(4));
  dom.container.spans.push(s);
  let loads = 0;
  const drawn = await M.hydrate(dom.container, {
    document: dom.doc,
    loadCodecs: () => { loads++; return Promise.resolve(null); },
    loadMeshMonitorCodec: () => { loads++; return Promise.resolve(null); },
  });
  check(drawn === 0 && loads === 0 && s.attrs['data-mco-state'] === 'unsupported', 'state ' + s.attrs['data-mco-state'] + ' loads ' + loads);
  check(byClass(s, 'mco-image-note').textContent === 'Unsupported image format (im7)', 'note');
  check(byClass(s, 'mco-image-raw').textContent === 'im7:' + SAMPLE.text.slice(4), 'original text kept');
  check(byClass(s, 'mco-image-text-toggle').attrs['aria-expanded'] === 'false', 'toggle');
});

test('hydrate: no pending images means no codec load at all', async () => {
  const { M } = load();
  let loads = 0;
  const drawn = await M.hydrate(fakeDom().container, { loadCodecs: () => { loads++; return Promise.resolve(null); } });
  check(drawn === 0 && loads === 0, 'codec loaded for a channel without images');
});

test('hydrate: codecs unavailable leaves every image as text', async () => {
  const { M } = load();
  const dom = fakeDom();
  const s = dom.span(SAMPLE.text);
  dom.container.spans.push(s);
  const drawn = await M.hydrate(dom.container, { document: dom.doc, loadMeshMonitorCodec: () => Promise.resolve(null) });
  check(drawn === 0 && s.attrs['data-mco-state'] === 'failed' && s.textContent === SAMPLE.text && s.children.length === 0,
    'kept as text');
});

function fakeLoaderDoc(win, failOn) {
  const added = [];
  return {
    added,
    createElement: () => ({}),
    head: {
      appendChild(s) {
        added.push(s.src);
        setTimeout(() => {
          if (failOn && s.src.endsWith(failOn)) return s.onerror();
          if (s.src.endsWith('mcoimg-codec.global.js')) win.MCOImg = {};
          s.onload();
        }, 0);
      },
    },
  };
}

test('loadCodecs: loads the legacy codec once from its vendor folder', async () => {
  const { M } = load();
  const win = {};
  const doc = fakeLoaderDoc(win);
  const [a, b] = await Promise.all([M.loadCodecs(doc, win), M.loadCodecs(doc, win)]);
  check(a && a === b, 'concurrent callers share one load');
  check(doc.added.join() === M.VENDOR_FILES.map(f => M.VENDOR_DIR + f).join(), 'scripts: ' + doc.added.join());
  await M.loadCodecs(doc, win);
  check(doc.added.length === 1, 'already-loaded codecs are not fetched again');
});

test('loadCodecs: a failed load resolves null and is retried next time', async () => {
  const { M } = load();
  const win = {};
  const realWarn = console.warn;
  console.warn = () => {};
  try {
    const first = await M.loadCodecs(fakeLoaderDoc(win, 'mcoimg-codec.global.js'), win);
    check(first === null, 'failed load should resolve null');
  } finally {
    console.warn = realWarn;
  }
  const second = await M.loadCodecs(fakeLoaderDoc(win), win);
  check(second && second.MCOImg, 'retry succeeds');
});

// ── Perf guard ──────────────────────────────────────────────────────────────

test('perf: detecting 30,000 chat messages takes well under 50 ms', () => {
  const { M } = real;
  const msgs = [];
  for (let i = 0; i < 30000; i++) msgs.push(i % 100 === 0 ? SAMPLE.text : 'message number ' + i + ' with some text');
  const t0 = process.hrtime.bigint();
  let hits = 0;
  for (const m of msgs) if (M.detect(m)) hits++;
  const ms = Number(process.hrtime.bigint() - t0) / 1e6;
  check(hits === 300, 'hits ' + hits);
  check(ms < 50, 'detect over 30K messages took ' + ms.toFixed(1) + ' ms');
});

(async () => {
  console.log('── MCOimg chat images (mco-image.js) ──');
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
