/* #1851: each channel message shows the region scope it was sent with.
 *
 * scope_name has three states (transmissions.scope_name): null = the packet
 * carried no transport code, '' = it carried one the ingestor could not match
 * to a single region, '#name' = matched region. A message reaches the Channels view by
 * three routes (REST /api/channels/{hash}/messages, the WebSocket broadcast,
 * and client-side decryption of /api/packets rows), so each route must keep
 * the field, and the render must keep the '' state apart from null.
 *
 * The same routes must carry path_hash_size, the path hash size (1-3 bytes) the
 * sender used, which renders as "1-byte" / "2-bytes" / "3-bytes" right before
 * the scope chip.
 *
 * Loads the real public/channels.js in a vm sandbox and reads the HTML it
 * writes into #chMessages.
 */
'use strict';
const vm = require('vm');
const { loadApiBase } = require('./api-base-sandbox');
const fs = require('fs');
const assert = require('assert');
const { createCipheriv, createHmac, createHash } = require('crypto');

let passed = 0, failed = 0;
const pending = [];
function test(name, fn) {
  const done = (err) => {
    if (err) { failed++; console.log(`  ❌ ${name}: ${err.message}`); }
    else { passed++; console.log(`  ✅ ${name}`); }
  };
  try {
    const out = fn();
    if (out && typeof out.then === 'function') { pending.push(out.then(() => done(), done)); return; }
    done();
  } catch (e) { done(e); }
}

// channels.js calls the global pathHashSize() from app.js. app.js cannot share
// the channels sandbox (it would replace the api/registerPage stubs), so it
// runs in its own context and only the real helper is handed over.
function loadPathHashSize() {
  const appCtx = {
    window: { addEventListener() {}, dispatchEvent() {} },
    document: {
      readyState: 'loading', addEventListener() {}, getElementById: () => null,
      querySelector: () => null, querySelectorAll: () => [], createElement: () => ({}), head: { appendChild() {} },
    },
    console, addEventListener() {}, URLSearchParams,
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { hash: '' },
    setTimeout() {}, clearTimeout() {}, setInterval() {}, clearInterval() {},
    fetch: () => new Promise(() => {}),
  };
  vm.createContext(appCtx);
  loadApiBase(appCtx);
  vm.runInContext(fs.readFileSync('public/app.js', 'utf8'), appCtx);
  return appCtx.pathHashSize;
}
const pathHashSize = loadPathHashSize();

function makeChannelsSandbox(apiImpl) {
  const dom = {};
  function makeEl(id) {
    if (dom[id]) return dom[id];
    dom[id] = {
      id, innerHTML: '', textContent: '', value: '',
      scrollTop: 0, scrollHeight: 100, clientHeight: 80,
      style: {}, dataset: {},
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      addEventListener() {}, removeEventListener() {},
      querySelector() { return null; }, querySelectorAll() { return []; },
      getBoundingClientRect() { return { left: 0, bottom: 0, width: 0 }; },
      setAttribute() {}, removeAttribute() {}, focus() {},
    };
    return dom[id];
  }
  const headerText = { textContent: '' };
  makeEl('chHeader').querySelector = (sel) => (sel === '.ch-header-text' ? headerText : null);
  ['chMessages', 'chList', 'chScrollBtn', 'chAriaLive', 'chBackBtn', 'chRegionFilter'].forEach(makeEl);
  const layout = { classList: { add() {}, remove() {}, contains() { return false; } } };
  const appEl = {
    innerHTML: '',
    querySelector(sel) { return sel === '.ch-layout' ? layout : makeEl(sel); },
    addEventListener() {},
  };
  const storage = {};
  const ctx = {
    window: { addEventListener() {}, dispatchEvent() {} },
    document: {
      readyState: 'complete',
      createElement: () => ({ id: '', textContent: '', innerHTML: '' }),
      head: { appendChild() {} },
      body: { appendChild() {}, removeChild() {}, contains() { return false; } },
      documentElement: { getAttribute: () => null, setAttribute() {} },
      getElementById: makeEl,
      querySelector: (sel) => (sel === '.ch-layout' ? layout : null),
      querySelectorAll: () => [],
      addEventListener() {}, removeEventListener() {},
    },
    console, Date, Math, Array, Object, String, Number, JSON, RegExp, Error, TypeError,
    Map, Set, Promise, URLSearchParams, Infinity, parseInt, parseFloat, isNaN, isFinite,
    encodeURIComponent, decodeURIComponent,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {},
    performance: { now: () => Date.now() },
    localStorage: {
      getItem: (k) => (k in storage ? storage[k] : null),
      setItem: (k, v) => { storage[k] = String(v); },
      removeItem: (k) => { delete storage[k]; },
    },
    location: { hash: '' },
    getHashParams: () => new URLSearchParams(''),
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false }),
    MutationObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
    RegionFilter: { init() {}, onChange() { return () => {}; }, offChange() {}, getRegionParam() { return ''; } },
    debouncedOnWS: (fn) => fn, onWS() {}, offWS() {},
    api: apiImpl,
    CLIENT_TTL: { observers: 120000, channels: 15000, channelMessages: 10000, nodeDetail: 10000 },
    ROLE_EMOJI: {}, ROLE_LABELS: {},
    timeAgo: () => '1m ago',
    registerPage: (name, handlers) => { ctx._pageHandlers = handlers; },
    btoa: (s) => Buffer.from(String(s), 'utf8').toString('base64'),
    atob: (s) => Buffer.from(String(s), 'base64').toString('utf8'),
    crypto: { subtle: require('crypto').webcrypto.subtle },
    TextEncoder, TextDecoder, Uint8Array,
    pathHashSize,
  };
  ctx.window.matchMedia = ctx.matchMedia;
  vm.createContext(ctx);
  loadApiBase(ctx);
  for (const file of ['public/vendor/aes-ecb.js', 'public/channel-decrypt.js', 'public/channels.js']) {
    vm.runInContext(fs.readFileSync(file, 'utf8'), ctx);
    for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];
  }
  ctx._pageHandlers.init(appEl);
  return { ctx, dom };
}

function listApi(extra) {
  return (path) => {
    if (path.indexOf('/observers') === 0) return Promise.resolve({ observers: [] });
    if (path.indexOf('/channels') === 0 && path.indexOf('/messages') === -1) {
      return Promise.resolve({ channels: [{ hash: 'general', name: 'general', messageCount: 4, lastActivity: null }] });
    }
    return extra(path);
  };
}

// Splits the rendered message list into one HTML chunk per message so each
// assertion is about a specific message, not about the page as a whole.
function messageChunks(html) {
  return html.split('<div class="ch-msg ch-message">').slice(1);
}

// A GRP_TXT packet ChannelDecrypt can really verify and decrypt: AES-128-ECB
// under SHA-256(channelName)[:16], 2-byte HMAC-SHA256 MAC over the ciphertext
// with key + 16 zero bytes. Same construction as buildEncryptedGrpTxt in
// test-channel-live-decrypt.js, which runs on require and so cannot be imported.
function encryptedGrpTxt(channelName, sender, message) {
  const key = createHash('sha256').update(channelName).digest().slice(0, 16);
  const channelHash = createHash('sha256').update(key).digest()[0];
  const text = `${sender}: ${message}`;
  const pt = Buffer.alloc(Math.ceil((5 + Buffer.byteLength(text, 'utf8') + 1) / 16) * 16);
  pt.writeUInt32LE(1788256800, 0);
  pt.write(text, 5, 'utf8');
  const cipher = createCipheriv('aes-128-ecb', key, null);
  cipher.setAutoPadding(false);
  const ct = Buffer.concat([cipher.update(pt), cipher.final()]);
  const mac = createHmac('sha256', Buffer.concat([key, Buffer.alloc(16)])).update(ct).digest().slice(0, 2);
  return {
    keyHex: key.toString('hex'),
    channelHash,
    decodedJson: JSON.stringify({ type: 'GRP_TXT', channelHash, mac: mac.toString('hex'), encryptedData: ct.toString('hex') }),
  };
}

// Three encrypted packets on one channel, one per scope_name state.
function encryptedChannelPackets(channelName) {
  const rows = [
    { sender: 'Alice', text: 'secret matched', scope: '#belgium' },
    { sender: 'Bob', text: 'secret unmatched', scope: '' },
    { sender: 'Carol', text: 'secret plain', scope: null },
  ];
  let fx;
  const packets = rows.map((r, i) => {
    fx = encryptedGrpTxt(channelName, r.sender, r.text);
    return { id: 10 + i, hash: 'e' + i, first_seen: `2026-09-01T10:0${i}:00Z`, scope_name: r.scope, decoded_json: fx.decodedJson };
  });
  return { packets, keyHex: fx.keyHex, channelHash: fx.channelHash, lastTs: packets[packets.length - 1].first_seen };
}

function packetsApi(packets) {
  return listApi((path) => Promise.resolve(path.indexOf('/packets?') === 0 ? { packets } : {}));
}

const SCOPE_CHIP =/<span class="sa-chip sa-chip-declared ch-msg-scope"[^>]*>([^<]*)<\/span>/;
const UNKNOWN_CHIP = /<span class="sa-chip sa-chip-unmatched ch-msg-scope"[^>]*>unknown scope<\/span>/;

console.log('\n=== #1851: channel message region scope ===');

test('REST messages render a scope chip per state: name, unknown, none', async () => {
  const { ctx, dom } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/channels/general/messages') === 0) {
      return Promise.resolve({ messages: [
        { sender: 'Alice', text: 'matched', timestamp: '2026-09-01T10:00:00Z', packetHash: 'h1', scope_name: '#belgium' },
        { sender: 'Bob', text: 'unmatched', timestamp: '2026-09-01T10:01:00Z', packetHash: 'h2', scope_name: '' },
        { sender: 'Carol', text: 'plain flood', timestamp: '2026-09-01T10:02:00Z', packetHash: 'h3', scope_name: null },
        { sender: 'Dave', text: 'older server', timestamp: '2026-09-01T10:03:00Z', packetHash: 'h4' },
      ] });
    }
    return Promise.resolve({});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('general');
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual(chunks.length, 4, 'expected 4 rendered messages');

  const named = chunks[0].match(SCOPE_CHIP);
  assert.ok(named, 'matched-region message must render a scope chip');
  assert.strictEqual(named[1], '#belgium');
  assert.ok(!UNKNOWN_CHIP.test(chunks[0]), 'matched-region message must not say unknown');

  assert.ok(UNKNOWN_CHIP.test(chunks[1]), "scope_name '' must render the unknown-scope chip");
  assert.ok(!SCOPE_CHIP.test(chunks[1]), "scope_name '' must not render a named chip");
  // '' is stored both when no region key matched and when several matched
  // with no operator-configured winner (cmd/ingestor/region_keys.go match),
  // so the tooltip must not claim that no key matched.
  const title = (chunks[1].match(/ch-msg-scope" title="([^"]*)"/) || [])[1];
  assert.strictEqual(title, 'Sent with a region scope that could not be matched to a single region on this instance');

  assert.ok(!/ch-msg-scope/.test(chunks[2]), 'scope_name null must render no chip');
  assert.ok(!/ch-msg-scope/.test(chunks[3]), 'a message without scope_name must render no chip');
});

test('scope name is escaped before it reaches innerHTML', async () => {
  const { ctx, dom } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/channels/general/messages') === 0) {
      return Promise.resolve({ messages: [
        { sender: 'Eve', text: 'x', timestamp: '2026-09-01T10:00:00Z', packetHash: 'h1', scope_name: '<img src=x onerror=alert(1)>' },
      ] });
    }
    return Promise.resolve({});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('general');
  const html = dom.chMessages.innerHTML;
  assert.ok(!html.includes('<img'), 'raw markup from scope_name must not be rendered');
  assert.ok(html.includes('&lt;img src=x onerror=alert(1)&gt;'), 'scope_name must be HTML-escaped');
});

test('WebSocket-appended message keeps scope_name, including the empty state', () => {
  const { ctx, dom } = makeChannelsSandbox(listApi(() => Promise.resolve({ messages: [] })));
  ctx.window._channelsSetStateForTest({
    selectedHash: 'general',
    channels: [{ hash: 'general', name: 'general', messageCount: 0, lastActivityMs: 0 }],
    messages: [],
  });
  const packet = (hash, text, scope) => ({
    type: 'packet',
    data: {
      hash, scope_name: scope,
      decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { channel: 'general', text } },
      packet: { hash, observer_name: 'Obs', scope_name: scope },
    },
  });
  ctx.window._channelsProcessWSBatchForTest([
    packet('w1', 'Alice: live matched', '#belgium'),
    packet('w2', 'Bob: live unmatched', ''),
    packet('w3', 'Carol: live plain', null),
  ], null);
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.scope_name), ['#belgium', '', null]);
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual(chunks.length, 3, 'expected 3 rendered messages');
  assert.strictEqual((chunks[0].match(SCOPE_CHIP) || [])[1], '#belgium');
  assert.ok(UNKNOWN_CHIP.test(chunks[1]), 'live message with scope_name "" must render the unknown chip');
  assert.ok(!/ch-msg-scope/.test(chunks[2]), 'live message with scope_name null must render no chip');
});

test('client-side decrypted channel keeps scope_name from the /api/packets row', async () => {
  const { ctx, dom } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/packets?') === 0) {
      return Promise.resolve({ packets: [
        { id: 1, hash: 'd1', first_seen: '2026-09-01T10:00:00Z', scope_name: '#belgium',
          decoded_json: JSON.stringify({ type: 'CHAN', channel: '#priv', sender: 'Alice', text: 'Alice: decrypted' }) },
        { id: 2, hash: 'd2', first_seen: '2026-09-01T10:01:00Z', scope_name: '',
          decoded_json: JSON.stringify({ type: 'CHAN', channel: '#priv', sender: 'Bob', text: 'Bob: decrypted' }) },
      ] });
    }
    return Promise.resolve({});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#priv', {
    userKey: '00112233445566778899aabbccddeeff', channelHashByte: 1, channelName: '#priv',
  });
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.scope_name), ['#belgium', '']);
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual((chunks[0].match(SCOPE_CHIP) || [])[1], '#belgium');
  assert.ok(UNKNOWN_CHIP.test(chunks[1]), 'decrypted message with scope_name "" must render the unknown chip');
});

test('packets decrypted with the stored key keep scope_name from the /api/packets row', async () => {
  const fx = encryptedChannelPackets('#secret');
  const { ctx, dom } = makeChannelsSandbox(packetsApi(fx.packets));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const state = ctx.window._channelsGetStateForTest();
  // Sender and text only exist after a MAC check and AES decrypt, so these
  // messages came through the encrypted branch, not the already-decrypted one.
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.sender + ': ' + m.text),
    ['Alice: secret matched', 'Bob: secret unmatched', 'Carol: secret plain']);
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.scope_name), ['#belgium', '', null]);
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual(chunks.length, 3, 'expected 3 rendered messages');
  assert.strictEqual((chunks[0].match(SCOPE_CHIP) || [])[1], '#belgium');
  assert.ok(UNKNOWN_CHIP.test(chunks[1]), 'decrypted message with scope_name "" must render the unknown chip');
  assert.ok(!/ch-msg-scope/.test(chunks[2]), 'decrypted message with scope_name null must render no chip');
});

test('a decrypt cache written before scope_name existed is decrypted again', async () => {
  const fx = encryptedChannelPackets('#secret');
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  // Same candidate count and last timestamp as the API returns, so without the
  // missing key the delta path would find nothing new and serve this cache.
  ctx.ChannelDecrypt.setCache('#secret', fx.packets.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], repeats: 1,
  })), fx.lastTs, fx.packets.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.scope_name), ['#belgium', '', null]);
  assert.deepStrictEqual(Array.from(ctx.ChannelDecrypt.getCache('#secret').messages, (m) => m.scope_name),
    ['#belgium', '', null], 'the rewritten cache must carry scope_name');
});

test('a decrypt cache that already carries every field is still served by the delta path', async () => {
  const fx = encryptedChannelPackets('#secret');
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  ctx.ChannelDecrypt.setCache('#secret', fx.packets.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], scope_name: null, path_hash_size: 0, first_seen: p.first_seen, observer: null, repeats: 1,
  })), fx.lastTs, fx.packets.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.text), ['cached 0', 'cached 1', 'cached 2']);
});

test('a current decrypt cache takes each message\'s newest reception without decrypting again', async () => {
  const fx = encryptedChannelPackets('#secret');
  // Bob's message was heard again after the cache was written.
  fx.packets[1].latest_seen = '2026-09-04T08:00:00.000Z';
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  ctx.ChannelDecrypt.setCache('#secret', fx.packets.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], scope_name: null, path_hash_size: 0, first_seen: p.first_seen, observer: null, repeats: 1,
  })), fx.lastTs, fx.packets.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.text + ' ' + m.timestamp),
    ['cached 0 2026-09-01T10:00:00Z', 'cached 2 2026-09-01T10:02:00Z', 'cached 1 2026-09-04T08:00:00.000Z']);
  const stored = ctx.ChannelDecrypt.getCache('#secret');
  assert.deepStrictEqual(Array.from(stored.messages, (m) => m.text), ['cached 0', 'cached 2', 'cached 1']);
  // The delta fetch still starts after the newest first heard, not after Bob's re-hearing.
  assert.strictEqual(stored.lastTimestamp, fx.lastTs);
});

test('the delta fetch after a re-heard message still starts after the newest first heard', async () => {
  const fx = encryptedChannelPackets('#secret');
  const cachedRows = fx.packets.slice();
  // Since the cache: e0 left the fetch window, e1 was heard again, e3 is new.
  const e3 = { id: 13, hash: 'e3', first_seen: '2026-09-01T10:03:00Z', scope_name: null,
    decoded_json: encryptedGrpTxt('#secret', 'Dan', 'secret new').decodedJson };
  const now = [Object.assign({}, fx.packets[1], { latest_seen: '2026-09-04T08:00:00.000Z' }), fx.packets[2], e3];
  const { ctx } = makeChannelsSandbox(packetsApi(now));
  ctx.ChannelDecrypt.setCache('#secret', cachedRows.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], scope_name: null, path_hash_size: 0, first_seen: p.first_seen, observer: null, repeats: 1,
  })), fx.lastTs, cachedRows.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.text),
    ['cached 0', 'cached 2', 'secret new', 'cached 1']);
  assert.strictEqual(ctx.ChannelDecrypt.getCache('#secret').lastTimestamp, '2026-09-01T10:03:00Z');
});

console.log('\n=== channel message hash size ===');

// Matches the hash-size span and captures its label ("1-byte", "2-bytes", ...).
const HASH_SIZE = /<span class="ch-msg-hash-size"[^>]*>([^<]*)<\/span>/;

test('REST messages render the hash size right before the scope chip', async () => {
  const { ctx, dom } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/channels/general/messages') === 0) {
      return Promise.resolve({ messages: [
        { sender: 'Alice', text: 'two', timestamp: '2026-09-01T10:00:00Z', packetHash: 'h1', path_hash_size: 2, scope_name: '#belgium' },
        { sender: 'Bob', text: 'three', timestamp: '2026-09-01T10:01:00Z', packetHash: 'h2', path_hash_size: 3, scope_name: null },
        { sender: 'Carol', text: 'none', timestamp: '2026-09-01T10:02:00Z', packetHash: 'h3', path_hash_size: 0, scope_name: '#belgium' },
        { sender: 'Dave', text: 'older server', timestamp: '2026-09-01T10:03:00Z', packetHash: 'h4' },
      ] });
    }
    return Promise.resolve({});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('general');
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual(chunks.length, 4, 'expected 4 rendered messages');

  assert.strictEqual((chunks[0].match(HASH_SIZE) || [])[1], '2-bytes');
  assert.ok(chunks[0].search(HASH_SIZE) < chunks[0].search(SCOPE_CHIP), 'hash size must come before the scope chip');
  assert.strictEqual((chunks[1].match(HASH_SIZE) || [])[1], '3-bytes', 'hash size renders without a scope chip too');
  assert.ok(!/ch-msg-hash-size/.test(chunks[2]), 'path_hash_size 0 (none encoded) must render nothing');
  assert.ok(!/ch-msg-hash-size/.test(chunks[3]), 'a message without path_hash_size must render nothing');
});

test('path_hash_size is cast to a number before it is tested', async () => {
  const { ctx, dom } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/channels/general/messages') === 0) {
      return Promise.resolve({ messages: [
        { sender: 'Alice', text: 'string zero', timestamp: '2026-09-01T10:00:00Z', packetHash: 'h1', path_hash_size: '0' },
        { sender: 'Bob', text: 'string two', timestamp: '2026-09-01T10:01:00Z', packetHash: 'h2', path_hash_size: '2' },
      ] });
    }
    return Promise.resolve({});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('general');
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.ok(!/ch-msg-hash-size/.test(chunks[0]), '"0" must render nothing, not "0-bytes"');
  assert.strictEqual((chunks[1].match(HASH_SIZE) || [])[1], '2-bytes');
});

test('WebSocket-appended message takes its hash size from raw_hex', () => {
  const { ctx, dom } = makeChannelsSandbox(listApi(() => Promise.resolve({ messages: [] })));
  ctx.window._channelsSetStateForTest({
    selectedHash: 'general',
    channels: [{ hash: 'general', name: 'general', messageCount: 0, lastActivityMs: 0 }],
    messages: [],
  });
  const packet = (hash, text, rawHex) => ({
    type: 'packet',
    data: {
      hash, raw_hex: rawHex,
      decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { channel: 'general', text } },
      packet: { hash, observer_name: 'Obs', raw_hex: rawHex },
    },
  });
  ctx.window._channelsProcessWSBatchForTest([
    packet('w1', 'Alice: 2-byte flood heard direct', '1540DEADBEEF'),
    packet('w2', 'Bob: 3-byte transport flood', '141122334481AABBCCDEADBEEF'),
    packet('w3', 'Carol: no raw_hex', undefined),
  ], null);
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.path_hash_size), [2, 3, 0]);
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual((chunks[0].match(HASH_SIZE) || [])[1], '2-bytes');
  assert.strictEqual((chunks[1].match(HASH_SIZE) || [])[1], '3-bytes');
  assert.ok(!/ch-msg-hash-size/.test(chunks[2]), 'no raw_hex must render no hash size');
});

test('client-side decrypted messages take their hash size from the /api/packets row', async () => {
  const fx = encryptedChannelPackets('#secret');
  fx.packets[0].raw_hex = '1502AABBDEADBEEF';
  fx.packets[1].raw_hex = '1580DEADBEEF';
  const { ctx, dom } = makeChannelsSandbox(packetsApi(fx.packets));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.path_hash_size), [1, 3, 0]);
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual((chunks[0].match(HASH_SIZE) || [])[1], '1-byte');
  assert.strictEqual((chunks[1].match(HASH_SIZE) || [])[1], '3-bytes');
});

test('a decrypt cache written before path_hash_size existed is decrypted again', async () => {
  const fx = encryptedChannelPackets('#secret');
  fx.packets.forEach((p) => { p.raw_hex = '1541AABBDEADBEEF'; });
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  ctx.ChannelDecrypt.setCache('#secret', fx.packets.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], scope_name: null, repeats: 1,
  })), fx.lastTs, fx.packets.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.path_hash_size), [2, 2, 2]);
});

// #2515: /api/packets filters on `type` (cmd/server/routes.go); a
// `payloadType` parameter is ignored and every packet type comes back, so the
// newest 1000 rows held few GRP_TXT and older channel history never loaded.
test('client-side decrypt requests GRP_TXT packets with type=5', async () => {
  const fx = encryptedChannelPackets('#secret');
  const paths = [];
  const { ctx } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/packets?') === 0) paths.push(path);
    return Promise.resolve(path.indexOf('/packets?') === 0 ? { packets: fx.packets } : {});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  assert.ok(paths.length > 0, 'decrypting a user channel must fetch /packets');
  for (const path of paths) {
    const params = new URLSearchParams(path.slice(path.indexOf('?') + 1));
    assert.strictEqual(params.get('type'), '5', 'packet fetch must filter with type=5: ' + path);
    assert.strictEqual(params.get('payloadType'), null, 'the API does not read payloadType: ' + path);
    assert.strictEqual(params.get('limit'), '10000', path);
  }
  // The server filters on this channel, not the newest N of every channel.
  const hex = ('0' + fx.channelHash.toString(16)).slice(-2).toUpperCase();
  assert.deepStrictEqual(paths.map((p) => new URLSearchParams(p.slice(p.indexOf('?') + 1)).get('channel')).sort(),
    ['#secret', 'enc_' + hex].sort());
});

test('channelPacketPaths: one request per channel identity, region kept', () => {
  const { ctx } = makeChannelsSandbox(listApi(() => Promise.resolve({})));
  const paths = (...a) => Array.from(ctx.window._channelsPacketPathsForTest(...a));
  const ch = (p) => new URLSearchParams(p.slice(p.indexOf('?') + 1));
  const two = paths(5, '#a b', 'BRU,ANR');
  assert.deepStrictEqual(two.map((p) => ch(p).get('channel')), ['enc_05', '#a b']);
  for (const p of two) assert.strictEqual(ch(p).get('region'), 'BRU,ANR', p);
  assert.deepStrictEqual(paths(255, '', '').map((p) => ch(p).get('channel')), ['enc_FF']);
  assert.ok(paths(255, '', '').every((p) => !ch(p).has('region')));
  assert.deepStrictEqual(paths(undefined, '#x', '').map((p) => ch(p).get('channel')), ['#x']);
  assert.strictEqual(paths(256, '', '').length, 0);
  // A channel added by hex key has no server-side name.
  assert.deepStrictEqual(paths(5, 'psk:abcd1234', '').map((p) => ch(p).get('channel')), ['enc_05']);
});

// A packet of another channel that shares the hash byte: its MAC fails
// under this channel's key.
function foreignOnByte(channelHash, i) {
  const other = encryptedGrpTxt('#other-' + i, 'Eve', 'not yours ' + i);
  const dj = JSON.parse(other.decodedJson);
  dj.channelHash = channelHash;
  return { id: 100 + i, hash: 'f' + i, first_seen: `2026-09-02T10:${String(i).padStart(2, '0')}:00Z`, scope_name: null, decoded_json: JSON.stringify(dj) };
}

async function openUserChannel(apiImpl, fx, seed) {
  const { ctx } = makeChannelsSandbox(apiImpl);
  if (seed) ctx.localStorage.setItem('corescope_channel_cache', JSON.stringify({ '#secret': seed }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  const selectResult = await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  return Object.assign({ selectResult }, ctx.window._channelsGetStateForTest());
}

test('both replies are merged: each packet once, none dropped', async () => {
  const fx = encryptedChannelPackets('#secret');
  const [a, b, c] = fx.packets;
  const state = await openUserChannel(listApi((path) => {
    if (path.indexOf('/packets?') !== 0) return Promise.resolve({});
    return Promise.resolve({ packets: path.indexOf('channel=enc_') !== -1 ? [a, b] : [b, c] });
  }), fx);
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.sender),
    ['Alice', 'Bob', 'Carol']);
});

test('ten newer packets of another channel on the same byte do not hide older messages', async () => {
  const fx = encryptedChannelPackets('#secret');
  const foreign = Array.from({ length: 12 }, (_, i) => foreignOnByte(fx.channelHash, i));
  const state = await openUserChannel(packetsApi(fx.packets.concat(foreign)), fx);
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.sender), ['Alice', 'Bob', 'Carol']);
});

test('packets the server decrypted under this name are not hidden as a wrong key', async () => {
  const fx = encryptedChannelPackets('#secret');
  const chan = (i, sender) => ({ id: 50 + i, hash: 'c' + i, first_seen: `2026-09-01T09:0${i}:00Z`, scope_name: null,
    decoded_json: JSON.stringify({ type: 'CHAN', channel: '#secret', sender, text: sender + ': hi' }) });
  const foreign = Array.from({ length: 12 }, (_, i) => foreignOnByte(fx.channelHash, i));
  const state = await openUserChannel(listApi((path) => {
    if (path.indexOf('/packets?') !== 0) return Promise.resolve({});
    return Promise.resolve({ packets: path.indexOf('channel=enc_') !== -1 ? foreign : [chan(1, 'Sam'), chan(2, 'Tom')] });
  }), fx);
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.sender), ['Sam', 'Tom']);
});

test('new packets that all fail do not replace a cache that proves the key', async () => {
  const fx = encryptedChannelPackets('#secret');
  const foreign = Array.from({ length: 12 }, (_, i) => foreignOnByte(fx.channelHash, i));
  // Cache: the three real messages; the reply adds 12 newer foreign ones but
  // the count matches, so the delta path decrypts only those.
  const seed = {
    messages: fx.packets.map((p, i) => ({ sender: ['Alice', 'Bob', 'Carol'][i], text: 't', timestamp: p.first_seen, packetHash: p.hash, scope_name: p.scope_name, path_hash_size: 1 })),
    lastTimestamp: fx.lastTs, count: 15, ts: Date.now(),
  };
  const state = await openUserChannel(packetsApi(fx.packets.concat(foreign)), fx, seed);
  assert.ok(!(state.selectResult && state.selectResult.wrongKey), 'no "Key does not match"');
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.sender), ['Alice', 'Bob', 'Carol']);
});

test('a cache cut to its newest messages is not served as the whole channel', async () => {
  const fx = encryptedChannelPackets('#secret');
  // The cache holds only the newest message but counts all three candidates.
  const seed = {
    messages: [{ sender: 'Carol', text: 'secret plain', timestamp: fx.lastTs, packetHash: 'e2', scope_name: null, path_hash_size: 1 }],
    lastTimestamp: fx.lastTs, count: 3, truncated: true, ts: Date.now(),
  };
  const state = await openUserChannel(packetsApi(fx.packets), fx, seed);
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.sender), ['Alice', 'Bob', 'Carol']);
});

// Hops and SNR are of one reception; the meta names that observer, and every
// path (REST, WebSocket, client decrypt) takes hops from the path it has.
test('message meta: hops and SNR name the observer they were measured at', () => {
  const { ctx } = makeChannelsSandbox(listApi(() => Promise.resolve({})));
  const html = (m) => Array.from(ctx.window._channelsMeasuredAtHtmlForTest(m)).join(' | ');
  assert.strictEqual(html({ hops: 3, snr: -4, observer: 'Obs <B>' }),
    '<span title="Reception at Obs &lt;B&gt;; other observers can differ">3 hops · SNR -4 dB at Obs &lt;B&gt;</span>');
  assert.strictEqual(html({ hops: 0, snr: 2, observer: 'X' }),
    '<span title="Reception at X; other observers can differ">SNR 2 dB at X</span>');
  assert.strictEqual(html({ hops: 1, snr: 0, observer: null }), '1 hop | SNR 0 dB');
  assert.strictEqual(html({ hops: 0, snr: null, observer: 'X' }), '');
  const hops = ctx.window._channelsPathHopsForTest;
  assert.strictEqual(hops('["aa","bb"]'), 2);
  for (const v of [null, undefined, '', 'nope', '{}']) assert.strictEqual(hops(v), 0, String(v));
});

test('WebSocket message takes hops and observer from its own reception', () => {
  const { ctx, dom } = makeChannelsSandbox(listApi(() => Promise.resolve({ messages: [] })));
  ctx.window._channelsSetStateForTest({
    selectedHash: 'general',
    channels: [{ hash: 'general', name: 'general', messageCount: 0, lastActivityMs: 0 }],
    messages: [],
  });
  ctx.window._channelsProcessWSBatchForTest([{
    type: 'packet',
    data: {
      hash: 'w9', snr: 6.5,
      decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { channel: 'general', text: 'Al: hi' } },
      packet: { hash: 'w9', observer_name: 'Obs W', path_json: '["aa","bb"]', snr: 6.5 },
    },
  }], null);
  const m = ctx.window._channelsGetStateForTest().messages[0];
  assert.strictEqual(m.hops, 2);
  assert.strictEqual(m.observer, 'Obs W');
  assert.ok(dom.chMessages.innerHTML.includes('2 hops · SNR 6.5 dB at Obs W'), dom.chMessages.innerHTML);
});

test('a decrypt cache written before messages carried observer is decrypted again', async () => {
  const fx = encryptedChannelPackets('#secret');
  fx.packets.forEach((p) => { p.path_json = '["aa","bb"]'; p.observer_name = 'Obs N'; });
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  ctx.ChannelDecrypt.setCache('#secret', fx.packets.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], scope_name: null, path_hash_size: 1, repeats: 1,
  })), fx.lastTs, fx.packets.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const state = ctx.window._channelsGetStateForTest();
  assert.deepStrictEqual(Array.from(state.messages, (m) => m.hops + '/' + m.observer), ['2/Obs N', '2/Obs N', '2/Obs N']);
});

test('client-side decrypted message takes hops and observer from the /api/packets row', async () => {
  const fx = encryptedChannelPackets('#secret');
  fx.packets.forEach((p) => { p.path_json = '["aa","bb","cc"]'; p.observer_name = 'Obs D'; p.snr = 0; });
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.hops + '/' + m.observer + '/' + m.snr), ['3/Obs D/0', '3/Obs D/0', '3/Obs D/0']);
});

// Message time is the latest reception on every path (#1366), first heard
// in a tooltip.
test('message time: latest reception, first heard in the tooltip', () => {
  const { ctx } = makeChannelsSandbox(listApi(() => Promise.resolve({})));
  const html = ctx.window._channelsMessageTimeHtmlForTest;
  assert.strictEqual(html({ timestamp: '2026-09-01T10:00:00Z', first_seen: '2026-09-01T10:00:00Z' }, 'L'), 'L');
  assert.strictEqual(html({ timestamp: '2026-09-01T10:00:00Z' }, 'L'), 'L');
  assert.strictEqual(html({ timestamp: '2026-09-01T12:00:00Z', first_seen: 'nope' }, 'L'), 'L');
  // The server sends one instant as ...44Z (first_seen) and ...44.000Z (observed_at).
  assert.strictEqual(html({ timestamp: '2026-09-01T10:00:44.000Z', first_seen: '2026-09-01T10:00:44Z' }, 'L'), 'L');
  const t = html({ timestamp: '2026-09-01T12:00:00Z', first_seen: '2026-09-01T10:00:00Z' }, 'L');
  assert.ok(/^<span title="Last heard; first heard [^"]+">L<\/span>$/.test(t), t);
});

test('WebSocket message takes its time from the reception, and a later reception moves it last', () => {
  const { ctx } = makeChannelsSandbox(listApi(() => Promise.resolve({ messages: [] })));
  ctx.window._channelsSetStateForTest({
    selectedHash: 'general',
    channels: [{ hash: 'general', name: 'general', messageCount: 0, lastActivityMs: 0 }],
    messages: [],
  });
  const pkt = (hash, text, at) => ({
    type: 'packet',
    data: {
      hash, observed_at: at,
      decoded: { header: { payloadTypeName: 'GRP_TXT' }, payload: { channel: 'general', text } },
      packet: { hash, observer_name: 'Obs', first_seen: '2026-09-01T10:00:00Z', observed_at: at },
    },
  });
  ctx.window._channelsProcessWSBatchForTest([pkt('a1', 'Al: one', '2026-09-01T10:00:05Z')], null);
  ctx.window._channelsProcessWSBatchForTest([pkt('b2', 'Bo: two', '2026-09-01T10:01:00Z')], null);
  let msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.timestamp + ' ' + m.first_seen),
    ['2026-09-01T10:00:05Z 2026-09-01T10:00:00Z', '2026-09-01T10:01:00Z 2026-09-01T10:00:00Z']);
  ctx.window._channelsProcessWSBatchForTest([pkt('a1', 'Al: one', '2026-09-01T10:05:00Z')], null);
  msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.sender + ' ' + m.timestamp),
    ['Bo 2026-09-01T10:01:00Z', 'Al 2026-09-01T10:05:00Z']);
  // An older reception arriving late does not move the time back.
  ctx.window._channelsProcessWSBatchForTest([pkt('a1', 'Al: one', '2026-09-01T10:02:00Z')], null);
  msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.sender + ' ' + m.timestamp),
    ['Bo 2026-09-01T10:01:00Z', 'Al 2026-09-01T10:05:00Z']);
  // A newer reception that is still older than the last message lands in its
  // place, not at the end.
  ctx.window._channelsProcessWSBatchForTest([pkt('c3', 'Cy: three', '2026-09-01T10:06:00Z')], null);
  ctx.window._channelsProcessWSBatchForTest([pkt('b2', 'Bo: two', '2026-09-01T10:05:30.000Z')], null);
  msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.sender),
    ['Al', 'Bo', 'Cy']);
});

test('REST message heard again later renders the first heard tooltip on its time', async () => {
  const { ctx, dom } = makeChannelsSandbox(listApi((path) => {
    if (path.indexOf('/channels/general/messages') === 0) {
      return Promise.resolve({ messages: [
        { sender: 'Al', text: 'once', timestamp: '2026-09-01T10:00:00Z', first_seen: '2026-09-01T10:00:00Z', packetHash: 'h1' },
        { sender: 'Bo', text: 'again', timestamp: '2026-09-01T12:00:00Z', first_seen: '2026-09-01T10:01:00Z', packetHash: 'h2' },
      ] });
    }
    return Promise.resolve({});
  }));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('general');
  const chunks = messageChunks(dom.chMessages.innerHTML);
  assert.strictEqual(chunks.length, 2);
  assert.ok(!/first heard/.test(chunks[0]), chunks[0]);
  assert.ok(/<span title="Last heard; first heard [^"]+">/.test(chunks[1]), chunks[1]);
});

test('client-side decrypted message takes its time from the /api/packets row latest', async () => {
  const fx = encryptedChannelPackets('#secret');
  fx.packets.forEach((p, i) => { p.latest_seen = `2026-09-03T10:0${i}:00.000Z`; });
  // A plaintext CHAN row (already decrypted by the server) takes the same time.
  const plain = { id: 20, hash: 'p0', first_seen: '2026-09-01T10:03:00Z', latest_seen: '2026-09-03T10:09:00.000Z',
    decoded_json: JSON.stringify({ type: 'CHAN', channel: '#secret', sender: 'Dan', text: 'Dan: plain' }) };
  fx.packets.push(plain);
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const msgs = ctx.window._channelsGetStateForTest().messages;
  assert.deepStrictEqual(Array.from(msgs, (m) => m.timestamp + ' ' + m.first_seen), fx.packets.map((p) => p.latest_seen + ' ' + p.first_seen));
  // The full decrypt stores the newest first heard as the delta start, not a latest time.
  assert.strictEqual(ctx.ChannelDecrypt.getCache('#secret').lastTimestamp, '2026-09-01T10:03:00Z');
});

test('a decrypt cache written before messages carried first_seen is decrypted again', async () => {
  const fx = encryptedChannelPackets('#secret');
  fx.packets.forEach((p) => { p.latest_seen = '2026-09-05T00:00:00Z'; });
  const { ctx } = makeChannelsSandbox(packetsApi(fx.packets));
  ctx.ChannelDecrypt.setCache('#secret', fx.packets.map((p, i) => ({
    sender: 'Old', text: 'cached ' + i, timestamp: p.first_seen, packetHash: p.hash, packetId: p.id,
    hops: 0, snr: null, observers: [], scope_name: null, path_hash_size: 1, repeats: 1,
  })), fx.lastTs, fx.packets.length);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  await ctx.window._channelsSelectChannelForTest('user:#secret', {
    userKey: fx.keyHex, channelHashByte: fx.channelHash, channelName: '#secret',
  });
  const msgs = ctx.window._channelsGetStateForTest().messages;
  assert.ok(Array.from(msgs).every((m) => m.timestamp === '2026-09-05T00:00:00Z'), JSON.stringify(Array.from(msgs, (m) => m.timestamp)));
});

Promise.all(pending).then(() => {
  console.log(`\n${passed} passed, ${failed} failed`);
  if (failed > 0) process.exit(1);
});
