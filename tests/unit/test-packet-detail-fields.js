/**
 * Packet detail field table: the rows read the fields the decoder sends,
 * and the layout follows the shown observation's own header.
 *
 * Decoder (cmd/server/decoder.go):
 *   decodeAck          checksum in extraHash, firmware 1.16 extended ACK adds
 *                      ackAttempt (byte 4) and ackRand (byte 5)
 *   decodePathPayload  ciphertext in pathData
 * Firmware (meshcore-dev/MeshCore):
 *   helpers/RegionMap.cpp  transport code 1 is the region scope, 0 = unscoped
 *   simple_repeater        transport code 2 is always 0 ("REVISIT: home Region")
 */
'use strict';
const vm = require('vm');
const { loadApiBase } = require('./api-base-sandbox');
const fs = require('fs');
const assert = require('assert');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}
async function atest(name, fn) {
  try { await fn(); passed++; console.log('  ✅ ' + name); }
  catch (e) { failed++; console.log('  ❌ ' + name + ': ' + e.message); }
}

function makeSandbox() {
  const registeredPages = {};
  const ctx = {
    window: {
      addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
      innerWidth: 1200, PacketFilter: null,
    },
    document: {
      readyState: 'complete',
      createElement: () => ({ id: '', textContent: '', innerHTML: '', className: '', style: {},
        appendChild: () => {}, setAttribute: () => {}, addEventListener: () => {},
        querySelectorAll: () => [], querySelector: () => null,
        classList: { add: () => {}, remove: () => {}, contains: () => false } }),
      head: { appendChild: () => {} }, getElementById: () => null,
      addEventListener: () => {}, removeEventListener: () => {},
      querySelectorAll: () => [], querySelector: () => null, body: { appendChild: () => {} },
    },
    console, Date, Infinity, Math, Array, Object, String, Number, JSON, RegExp,
    Error, TypeError, RangeError, parseInt, parseFloat, isNaN, isFinite,
    encodeURIComponent, decodeURIComponent,
    setTimeout: () => {}, clearTimeout: () => {}, setInterval: () => {}, clearInterval: () => {},
    fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
    performance: { now: () => Date.now() },
    localStorage: (() => { const s = {}; return {
      getItem: k => s[k] || null, setItem: (k, v) => { s[k] = String(v); }, removeItem: k => { delete s[k]; },
    }; })(),
    location: { hash: '' }, history: { replaceState: () => {} },
    CustomEvent: class CustomEvent {}, Map, Set, Promise, URLSearchParams,
    addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
    requestAnimationFrame: (cb) => setTimeout(cb, 0),
    registerPage: (name, handler) => { registeredPages[name] = handler; },
  };
  vm.createContext(ctx);
  loadApiBase(ctx);
  return ctx;
}

function loadInCtx(ctx, file) {
  vm.runInContext(fs.readFileSync(file, 'utf8'), ctx, { filename: file });
  for (const k of Object.keys(ctx.window)) { ctx[k] = ctx.window[k]; }
}

function loadPacketsSandbox() {
  const ctx = makeSandbox();
  loadInCtx(ctx, 'public/payload-labels.js');
  loadInCtx(ctx, 'public/roles.js');
  loadInCtx(ctx, 'public/app.js');
  loadInCtx(ctx, 'public/packet-helpers.js');
  loadInCtx(ctx, 'public/hop-resolver.js');
  vm.runInContext(`
    window.HopDisplay = {
      renderHop: function(h) { return '<span>' + h + '</span>'; },
      _showFromBtn: function() {}
    };
  `, ctx);
  loadInCtx(ctx, 'public/packets.js');
  ctx.fetchAllNodes = () => Promise.resolve({ nodes: [] });
  ctx.api = (path) => Promise.resolve(path === '/observers' ? { observers: [] } : {});
  return ctx;
}

function row(html, label) {
  const m = html.match(new RegExp('<td class="mono">(\\d+)</td><td>' + label.replace(/[()]/g, '\\$&') + '</td><td[^>]*>([^<]*)</td><td[^>]*>([^<]*)</td>'));
  return m ? { offset: Number(m[1]), value: m[2], note: m[3] } : null;
}

const ctx = loadPacketsSandbox();
const table = (pkt, decoded) => ctx._packetsTestAPI.buildFieldTable(pkt, decoded, [], []);

console.log('\n=== packet detail: field table reads the decoder fields ===');

test('ACK: checksum comes from extraHash', () => {
  const html = table({ raw_hex: '0d00' + '78563412', route_type: 1, payload_type: 3 },
    { type: 'ACK', extraHash: '12345678' });
  assert.strictEqual(row(html, 'Checksum (4B)').value, '12345678', html);
});
test('extended ACK: attempt and random byte rows', () => {
  const html = table({ raw_hex: '0d00' + '78563412' + '04' + 'ab', route_type: 1, payload_type: 3 },
    { type: 'ACK', extraHash: '12345678', ackAttempt: 4, ackRand: 0xab });
  const attempt = row(html, 'Attempt (ext)'), rnd = row(html, 'Random');
  assert.ok(attempt && rnd, html);
  assert.strictEqual(attempt.value, '4');
  assert.strictEqual(attempt.offset, 6, 'byte 4 of the payload, after header and path length');
  assert.strictEqual(rnd.value, '0xab');
  assert.strictEqual(rnd.offset, 7);
});
test('5-byte ACK: attempt row, no random row', () => {
  const html = table({ raw_hex: '0d00' + '78563412' + '04', route_type: 1, payload_type: 3 },
    { type: 'ACK', extraHash: '12345678', ackAttempt: 4 });
  assert.ok(row(html, 'Attempt (ext)'), html);
  assert.strictEqual(row(html, 'Random'), null);
});
test('plain ACK: no attempt row', () => {
  const html = table({ raw_hex: '0d00' + '78563412', route_type: 1, payload_type: 3 },
    { type: 'ACK', extraHash: '12345678' });
  assert.strictEqual(row(html, 'Attempt (ext)'), null);
});
test('PATH: encrypted data comes from pathData', () => {
  const html = table({ raw_hex: '2100' + 'aabbccdd' + '0102030405', route_type: 1, payload_type: 8 },
    { type: 'PATH', destHash: 'aa', srcHash: 'bb', mac: 'ccdd', pathData: '0102030405' });
  assert.strictEqual(row(html, 'Encrypted Data').value, '0102030405', html);
});
test('transport direct, codes 0/0: labelled zero-hop share', () => {
  const html = table({ raw_hex: '13' + '0000' + '0000' + '00', route_type: 3, payload_type: 4 }, {});
  assert.strictEqual(row(html, 'Scope Code').note, 'zero-hop share, not forwarded', html);
});
test('transport flood, codes 0/0: unscoped, not a share', () => {
  const html = table({ raw_hex: '14' + '0000' + '0000' + '00', route_type: 0, payload_type: 5 }, {});
  assert.strictEqual(row(html, 'Scope Code').note, 'unscoped', html);
});
test('transport route, scope 0 with code 2 set: labelled unscoped', () => {
  const html = table({ raw_hex: '14' + '0000' + '0100' + '00', route_type: 0, payload_type: 5 }, {});
  const r = row(html, 'Scope Code');
  assert.ok(r, html);
  assert.strictEqual(r.value, '0000');
  assert.strictEqual(r.offset, 1);
  assert.strictEqual(r.note, 'unscoped');
  assert.strictEqual(row(html, 'Code 2').note, 'reserved');
});
test('transport route, scope set: labelled region scope', () => {
  const html = table({ raw_hex: '14' + '3412' + '0000' + '00', route_type: 0, payload_type: 5 }, {});
  assert.strictEqual(row(html, 'Scope Code').note, 'region scope', html);
  assert.ok(!html.includes('Next Hop') && !html.includes('Last Hop'), 'old labels gone');
});

test('transport route, raw hex cut short: no scope label', () => {
  const html = table({ raw_hex: '14', route_type: 0, payload_type: 5 }, {});
  assert.strictEqual(row(html, 'Scope Code').note, '', html);
});

console.log('\n=== packet detail: TRACE layout ===');

// Firmware Mesh.cpp: a TRACE's header path is one SNR byte (int8, quarter dB)
// per hop that forwarded it; the route's hashes follow tag, auth code and flags
// in the payload. Header 0x26 = TRACE, DIRECT; 2 of 4 hops done, SNR +10, -4.
const TRACE_PKT = { raw_hex: '26' + '02' + '28f0' + '78563412' + '00000000' + '00' + 'aabbccdd', route_type: 2, payload_type: 9 };
const TRACE_DEC = { type: 'TRACE', tag: 0x12345678, authCode: 0, traceFlags: 0, pathData: 'aabbccdd' };
function traceTable() {
  return ctx._packetsTestAPI.buildFieldTable(TRACE_PKT, TRACE_DEC, ['AA', 'BB', 'CC', 'DD'], []);
}
test('TRACE: path length counts SNR bytes', () => {
  assert.strictEqual(row(traceTable(), 'Path Length').note, '2 SNR bytes, one per hop completed');
});
test('TRACE: SNR rows at the header path bytes', () => {
  const html = traceTable();
  assert.deepStrictEqual([row(html, 'SNR (hop 0)'), row(html, 'SNR (hop 1)')].map(r => r && [r.offset, r.value]),
    [[2, '+10.00 dB'], [3, '-4.00 dB']], html);
  assert.ok(html.includes('SNR Path (2 hops completed)'));
});
test('TRACE: payload offsets start after the SNR bytes', () => {
  const html = traceTable();
  assert.strictEqual(row(html, 'Trace Tag (4B)').offset, 4, html);
  assert.strictEqual(row(html, 'Flags').offset, 12);
});
test('TRACE: route hops in the payload, 2 of 4 so far', () => {
  const html = traceTable();
  assert.ok(html.includes('Route (2 of 4 hops so far)'), html);
  const hops = [...html.matchAll(/<td class="mono">(\d+)<\/td><td>Hop (\d)[^]*?<td class="mono">([0-9A-F]+)<\/td><td[^>]*>([^<]*)<\/td>/g)]
    .map(m => [Number(m[1]), m[3], m[4]]);
  assert.deepStrictEqual(hops, [[13, 'AA', 'forwarded'], [14, 'BB', 'forwarded'], [15, 'CC', 'not yet in this copy'], [16, 'DD', 'not yet in this copy']]);
  assert.ok(!html.includes('Path (4 hops)'), 'route hashes are not header path');
});
test('TRACE, transport direct, 2-byte hashes, last leg: offsets and all forwarded', () => {
  // Header 0x27 = TRACE, TRANSPORT_DIRECT, scope 3412; 2 of 2 hops done
  // (SNR +1, +2); flags 01 = 2-byte route hashes.
  const pkt = { raw_hex: '27' + '3412' + '0000' + '02' + '0408' + '00000000' + '00000000' + '01' + 'aabbccdd', route_type: 3, payload_type: 9 };
  const html = ctx._packetsTestAPI.buildFieldTable(pkt, { type: 'TRACE', tag: 0, authCode: 0, traceFlags: 1, pathData: 'aabbccdd' }, ['AABB', 'CCDD'], []);
  assert.strictEqual(row(html, 'SNR (hop 0)').offset, 6, html);
  assert.strictEqual(row(html, 'SNR (hop 1)').value, '+2.00 dB');
  assert.strictEqual(row(html, 'Flags').offset, 16);
  assert.ok(html.includes('Route (2 of 2 hops so far)'));
  const hops = [...html.matchAll(/<td class="mono">(\d+)<\/td><td>Hop \d[^]*?<td class="mono">([0-9A-F]+)<\/td><td[^>]*>([^<]*)<\/td>/g)].map(m => [Number(m[1]), m[2], m[3]]);
  assert.deepStrictEqual(hops, [[17, 'AABB', 'forwarded'], [19, 'CCDD', 'forwarded']]);
});
test('TRACE from its originator: no SNR section, route not yet forwarded', () => {
  const pkt = { raw_hex: '26' + '00' + '00000000' + '00000000' + '00' + 'aabb', route_type: 2, payload_type: 9 };
  const html = ctx._packetsTestAPI.buildFieldTable(pkt, { type: 'TRACE', tag: 0, authCode: 0, traceFlags: 0, pathData: 'aabb' }, ['AA', 'BB'], []);
  assert.ok(!html.includes('SNR Path'), html);
  assert.strictEqual(row(html, 'Trace Tag (4B)').offset, 2);
  assert.ok(html.includes('Route (0 of 2 hops so far)'));
});
test('TRACE without a payload route: no route section from the header bytes', () => {
  const pkt = { raw_hex: '26' + '02' + '28f0' + '00000000' + '00000000' + '00', route_type: 2, payload_type: 9 };
  const html = ctx._packetsTestAPI.buildFieldTable(pkt, { type: 'TRACE', tag: 0, authCode: 0, traceFlags: 0 }, ['28', 'F0'], []);
  assert.ok(!html.includes('Route ('), html);
});

console.log('\n=== packet detail: channel, group data and multipart rows ===');

test('decrypted channel message: real byte rows, decrypted fields without offsets', () => {
  // Header 0x15 = GRP_TXT, FLOOD; 0 hops; channel hash 0x11, MAC 2233.
  const html = table({ raw_hex: '15' + '00' + '11' + '2233' + 'deadbeefcafe', route_type: 1, payload_type: 5 },
    { type: 'CHAN', channel: '#test', channelHash: 0x11, channelHashHex: '11', decryptionStatus: 'decrypted', sender: 'Alice', text: 'Alice: hi', sender_timestamp: 1765500000 });
  assert.deepStrictEqual([row(html, 'Channel Hash'), row(html, 'MAC (2B)'), row(html, 'Encrypted Data')].map(r => r && [r.offset, r.value]),
    [[2, '0x11'], [3, '2233'], [5, 'DEADBEEFCAFE']], html);
  assert.strictEqual(row(html, 'Channel Hash').note, '#test, decrypted');
  assert.ok(/<td class="mono"><\/td><td>Sender<\/td><td class="mono">Alice<\/td>/.test(html), 'Sender has no offset');
  assert.ok(!/<td class="mono">3<\/td><td>Sender/.test(html), 'no pseudo offset for the sender');
});
test('GRP_DATA: channel hash, MAC and ciphertext rows', () => {
  const html = table({ raw_hex: '19' + '00' + 'ab' + '9779' + '465ce352', route_type: 1, payload_type: 6 },
    { type: 'GRP_DATA', channelHashHex: 'AB', mac: '9779', encryptedData: '465ce352' });
  assert.strictEqual(row(html, 'Channel Hash').value, '0xAB', html);
  assert.strictEqual(row(html, 'MAC (2B)').offset, 3);
  assert.strictEqual(row(html, 'Encrypted Data').value, '465CE352');
  assert.ok(!html.includes('<td>Raw</td>'));
});
test('decrypted GRP_DATA: bytes from the packet, decrypted fields without offsets', () => {
  // The ingestor drops mac and encryptedData once it decrypts.
  const html = table({ raw_hex: '19' + '00' + 'ab' + '9779' + '465ce352', route_type: 1, payload_type: 6 },
    { type: 'GRP_DATA', channel: '#data', channelHashHex: 'AB', decryptionStatus: 'decrypted', dataType: 0x0102, dataLen: 3, decryptedBlob: 'aabbcc' });
  assert.strictEqual(row(html, 'MAC (2B)').value, '9779', html);
  assert.strictEqual(row(html, 'Encrypted Data').value, '465CE352');
  assert.strictEqual(row(html, 'Channel Hash').note, '#data, decrypted');
  assert.ok(/<td class="mono"><\/td><td>Data Type<\/td><td class="mono">0x0102<\/td>/.test(html), 'data type, no offset');
  assert.ok(/<td>Data Length<\/td><td class="mono">3<\/td>/.test(html));
});
test('GRP_TXT without a key: status in the hash note', () => {
  const html = table({ raw_hex: '15' + '00' + '11' + '2233' + 'deadbeef', route_type: 1, payload_type: 5 },
    { type: 'GRP_TXT', channelHashHex: '11', decryptionStatus: 'no_key', mac: '2233', encryptedData: 'deadbeef' });
  assert.strictEqual(row(html, 'Channel Hash').note, 'no key', html);
  assert.strictEqual(row(html, 'Encrypted Data').offset, 5);
});
test('channel hash prefers the decoder over misaligned bytes', () => {
  // path_json says 2 hops on bytes that have none: the offset is off, the
  // hash still comes from the decode.
  const html = ctx._packetsTestAPI.buildFieldTable({ raw_hex: '15' + '00' + '11' + '2233' + 'deadbeef', route_type: 1, payload_type: 5 },
    { type: 'CHAN', channel: '#test', channelHashHex: '11', decryptionStatus: 'decrypted', sender: 'A' }, ['33', 'DE'], []);
  assert.strictEqual(row(html, 'Channel Hash').value, '0x11', html);
});
test('undecrypted GRP_TXT: MAC and ciphertext from the decode when the bytes are misaligned', () => {
  const html = ctx._packetsTestAPI.buildFieldTable({ raw_hex: '15' + '00' + '11' + '2233' + 'deadbeef', route_type: 1, payload_type: 5 },
    { type: 'GRP_TXT', channelHashHex: '11', decryptionStatus: 'no_key', mac: '2233', encryptedData: 'deadbeef' }, ['33', 'DE'], []);
  assert.strictEqual(row(html, 'MAC (2B)').value, '2233', html);
  assert.strictEqual(row(html, 'Encrypted Data').value, 'DEADBEEF');
});
test('decrypted GRP_DATA with a decoder error: the error is in the note', () => {
  const html = table({ raw_hex: '19' + '00' + 'ab' + '9779' + '465ce352', route_type: 1, payload_type: 6 },
    { type: 'GRP_DATA', channel: '#data', channelHashHex: 'AB', decryptionStatus: 'decrypted', error: 'inner too short' });
  assert.strictEqual(row(html, 'Channel Hash').note, '#data, decrypted, inner too short', html);
});
test('MULTIPART with an inner ACK: remaining, checksum and extended bytes', () => {
  // 0x29 = MULTIPART, FLOOD; byte0 0x23 = 2 more parts, inner ACK (3).
  const html = table({ raw_hex: '29' + '00' + '23' + '78563412' + '04' + 'ab', route_type: 1, payload_type: 10 },
    { type: 'MULTIPART', remaining: 2, innerType: 3, innerTypeName: 'ACK', innerAckCrc: '12345678', innerAckAttempt: 4, innerAckRand: 0xab });
  assert.strictEqual(row(html, 'Remaining / Type').note, '2 more parts, ACK', html);
  assert.deepStrictEqual([row(html, 'ACK Checksum (4B)'), row(html, 'Attempt (ext)'), row(html, 'Random')].map(r => r && [r.offset, r.value]),
    [[3, '12345678'], [7, '4'], [8, '0xab']]);
});
test('MULTIPART with another inner type: inner payload row', () => {
  const html = table({ raw_hex: '29' + '00' + '1b' + '873ebe5f', route_type: 1, payload_type: 10 },
    { type: 'MULTIPART', remaining: 1, innerType: 11, innerTypeName: 'CONTROL', innerPayload: '873ebe5f' });
  assert.strictEqual(row(html, 'Remaining / Type').note, '1 more part, CONTROL', html);
  assert.strictEqual(row(html, 'Inner Payload').offset, 3);
});

console.log('\n=== packet detail: decoder anomaly and BYOP ===');

const FLOOD_TRACE = { raw_hex: '25' + '00' + '78563412' + '00000000' + '00' + 'aabb', route_type: 1, payload_type: 9 };
test('field table: a flood TRACE gets the decoder\'s anomaly row', () => {
  const html = table(FLOOD_TRACE, { type: 'TRACE', tag: 0x12345678, authCode: 0, traceFlags: 0, pathData: 'aabb' });
  assert.ok(html.includes('anomaly-row') && html.includes('TRACE packet with non-DIRECT routing'), html);
});
test('field table: a flood TRACE without a route (9-byte payload) has no anomaly, as on the server', () => {
  const html = table({ raw_hex: '25' + '00' + '78563412' + '00000000' + '00', route_type: 1, payload_type: 9 },
    { type: 'TRACE', tag: 0x12345678, authCode: 0, traceFlags: 0 });
  assert.ok(!html.includes('anomaly-row'), html);
});
test('field table: a direct TRACE has no anomaly row', () => {
  const html = table(Object.assign({}, FLOOD_TRACE, { raw_hex: '26' + FLOOD_TRACE.raw_hex.slice(2), route_type: 2 }),
    { type: 'TRACE', tag: 0x12345678, authCode: 0, traceFlags: 0, pathData: 'aabb' });
  assert.ok(!html.includes('anomaly-row'), html);
});
test('BYOP: transport codes in the header, TRACE route says hops so far', () => {
  const html = ctx._packetsTestAPI.renderDecodedPacket({
    header: { routeType: 3, payloadType: 9, payloadVersion: 0 },
    transportCodes: { code1: '3412', code2: '0000' },
    path: { hops: ['AA', 'BB', 'CC'], hashSize: 1, hashCount: 3, hopsCompleted: 1 },
    payload: { type: 'TRACE' },
  }, '27');
  assert.ok(html.includes('Code1: <code>3412</code>'), html);
  assert.ok(html.includes('Route (1 of 3 hops so far)'), html);
});
test('BYOP: decoded strings are escaped', () => {
  const html = ctx._packetsTestAPI.renderDecodedPacket({
    header: { routeType: 1, payloadType: 4, payloadVersion: 0 }, path: { hops: [] },
    payload: { type: 'ADVERT', name: '<img src=x onerror=alert(1)>', flags: { name: '<b>x</b>' }, '<i>key</i>': 1 },
  }, '11');
  assert.ok(!html.includes('<img src=x') && !html.includes('<b>x</b>') && !html.includes('<i>key</i>'), html);
  const hops = ctx._packetsTestAPI.renderDecodedPacket({
    header: { routeType: 1, payloadType: 5, payloadVersion: 0 }, path: { hops: ['<s>AA</s>'] }, payload: { type: 'GRP_TXT' },
  }, '15');
  assert.ok(!hops.includes('<s>AA</s>') && hops.includes('&lt;s&gt;AA'), hops);
  assert.ok(html.includes('&lt;img src=x'));
});
test('list preview marks a payload the decoder could not parse', () => {
  const html = ctx._packetsTestAPI.getDetailPreview({ type: 'ANON_REQ', raw: 'cb48d7', error: 'too short' });
  assert.ok(html.includes('badge-danger') && html.includes('Malformed') && html.includes('ANON_REQ: too short'), html);
  const ok = ctx._packetsTestAPI.getDetailPreview({ type: 'ADVERT', name: 'n', pubKey: 'aa' });
  assert.ok(!ok.includes('Malformed'), ok);
  const gd = ctx._packetsTestAPI.getDetailPreview({ type: 'GRP_DATA', channelHash: 1, decryptionStatus: 'decrypted', dataType: 1, dataLen: 9, error: 'inner data_len exceeds buffer' });
  assert.ok(gd.includes('(decrypted, malformed)') && !gd.includes('badge-danger'), gd);
});
test('BYOP: other packets keep the Path title', () => {
  const html = ctx._packetsTestAPI.renderDecodedPacket({
    header: { routeType: 1, payloadType: 5, payloadVersion: 0 }, path: { hops: ['AA'], hashSize: 1, hashCount: 1 }, payload: { type: 'GRP_TXT' },
  }, '15');
  assert.ok(html.includes('Path (1 hops)') && !html.includes('Transport Codes'), html);
});

console.log('\n=== packet detail: the observation\'s own route type ===');

// The transmission row says TRANSPORT_FLOOD (header 0x14: payload 5, route 0,
// codes 3412/0000, path byte 0x00), one observer received it as a plain FLOOD
// (0x15, no codes, path byte 0x40: 2-byte hashes). decoded_json carries no
// transportCodes, as the server stores it (payload only).
const PAYLOAD = 'aa'.repeat(10);
const MIXED = {
  packet: { id: 1, hash: 'h1', route_type: 0, payload_type: 5, raw_hex: '14' + '3412' + '0000' + '00' + PAYLOAD,
    decoded_json: JSON.stringify({ type: 'GRP_TXT' }), path_json: '[]', scope_name: '#be' },
  observations: [
    { id: 11, observer_id: 'o1', raw_hex: '14' + '3412' + '0000' + '00' + PAYLOAD, path_json: '[]', timestamp: '2026-12-12T10:00:00Z' },
    { id: 12, observer_id: 'o2', raw_hex: '15' + '40' + PAYLOAD, path_json: '[]', timestamp: '2026-12-12T10:00:01Z' },
  ],
};
async function detailHtml(obsId) {
  const panel = { innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} };
  await ctx._packetsTestAPI.renderDetail(panel, JSON.parse(JSON.stringify(MIXED)), obsId);
  return panel.innerHTML;
}
const meta = (html, dt) => (html.match(new RegExp('<dt>' + dt + '</dt><dd[^>]*>([^<]*)</dd>')) || [])[1];
const metaRoute = html => meta(html, 'Route Type');

(async () => {
  await atest('flood observation of a transport flood: FLOOD, path length at byte 1, no codes', async () => {
    const html = await detailHtml(12);
    assert.strictEqual(metaRoute(html), 'FLOOD', 'Route Type row');
    assert.strictEqual(row(html, 'Path Length').offset, 1, html);
    assert.strictEqual(row(html, 'Scope Code'), null, 'no transport code rows');
    assert.ok(!html.includes('<dt>Transport Codes</dt>'), 'no Transport Codes meta row');
    assert.ok(!html.includes('<dt>Scope</dt>'), 'no Scope row for bytes without a scope');
    assert.ok(!html.includes('hex-transport'), 'no transport code bytes coloured in the hex dump');
    assert.strictEqual(meta(html, 'Hash Size'), '2 bytes', 'hash size from the shown path byte');
  });
  await atest('detail of a flood TRACE: anomaly banner from the route type', async () => {
    const panel = { innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} };
    await ctx._packetsTestAPI.renderDetail(panel, { packet: Object.assign({ id: 2, hash: 'h2', path_json: '["AA","BB"]',
      decoded_json: JSON.stringify({ type: 'TRACE', tag: 0x12345678, authCode: 0, traceFlags: 0, pathData: 'aabb' }) }, FLOOD_TRACE), observations: [] });
    assert.ok(panel.innerHTML.includes('anomaly-banner'), 'banner');
  });
  await atest('receive spread: whole seconds, same second when equal', async () => {
    const spreadOf = async (ts) => {
      const d = JSON.parse(JSON.stringify(MIXED));
      d.observations.forEach((o, i) => { o.timestamp = ts[i]; });
      const panel = { innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} };
      await ctx._packetsTestAPI.renderDetail(panel, d, 11);
      assert.ok(panel.innerHTML.includes('title="First to last receive time, whole seconds, from each observer\'s clock or the ingest time">Receive spread</dt>'));
      return (panel.innerHTML.match(/Receive spread<\/dt><dd>([^<]*)/) || [])[1];
    };
    assert.strictEqual(await spreadOf(['2026-12-12T10:00:00Z', '2026-12-12T10:00:00Z']), 'same second ');
    assert.strictEqual(await spreadOf(['2026-12-12T10:00:00Z', '2026-12-12T10:00:03Z']), '3 s ');
    assert.strictEqual(await spreadOf(['2026-12-12T10:00:00Z', '2026-12-12T10:02:00Z']), '2.0 min ');
  });
  test('formatReceiveSpread tiers', () => {
    const f = ctx.formatReceiveSpread;
    assert.strictEqual(f(400), 'same second');
    assert.strictEqual(f(59000), '59 s');
    assert.strictEqual(f(60000), '1.0 min');
    assert.strictEqual(f(3600000), '1.0 h');
    assert.strictEqual(f(43200000), '12.0 h');
  });
  await atest('a damaged transmission explains the flag and links only valid tail matches', async () => {
    async function detail(damaged, damagedOf) {
      const d = JSON.parse(JSON.stringify(MIXED));
      d.packet.decoded_json = JSON.stringify({ type: 'GRP_TXT', damaged, damagedOf });
      const panel = { innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} };
      await ctx._packetsTestAPI.renderDetail(panel, d, 12);
      return panel.innerHTML;
    }
    const hash = '0123456789abcdef';
    const link = 'href="#/packets/' + hash + '"';
    const tail = await detail('tail', hash);
    assert.ok(tail.includes('damaged-banner') && tail.includes(link));
    const length = await detail('length', hash);
    assert.ok(length.includes('damaged-banner') && !length.includes(link));
    assert.ok(!(await detail('tail', '"><img src=x>')).includes('<img src=x>'));
    assert.ok(!(await detail()).includes('damaged-banner'));
  });
  await atest('detail of a malformed payload shows the malformed banner', async () => {
    const panel = { innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} };
    const d = { packet: { hash: 'mf', raw_hex: '1d00cb48d7', route_type: 1, payload_type: 7,
      decoded_json: JSON.stringify({ type: 'ANON_REQ', raw: 'cb48d7', error: 'too short' }) }, observations: [] };
    await ctx._packetsTestAPI.renderDetail(panel, d, 1);
    assert.ok(panel.innerHTML.includes('malformed-banner') && panel.innerHTML.includes('Malformed payload: too short'), panel.innerHTML.slice(0, 400));
    const gd = { innerHTML: '', querySelectorAll: () => [], querySelector: () => null, addEventListener: () => {} };
    await ctx._packetsTestAPI.renderDetail(gd, { packet: { hash: 'gd', raw_hex: '1900' + '01aabb' + '00'.repeat(16), route_type: 1, payload_type: 6,
      decoded_json: JSON.stringify({ type: 'GRP_DATA', channelHash: 1, decryptionStatus: 'decrypted', dataType: 1, dataLen: 99, error: 'inner data_len exceeds buffer' }) }, observations: [] }, 1);
    assert.ok(!gd.innerHTML.includes('malformed-banner'), 'GRP_DATA inner-length error is no malformed banner');
  });
  test('BYOP shows the malformed banner for a payload the decoder could not parse', () => {
    const html = ctx._packetsTestAPI.renderDecodedPacket({
      header: { routeType: 1, payloadType: 7, payloadVersion: 0 }, path: { hops: [] },
      payload: { type: 'ANON_REQ', error: 'too short' },
    }, '1d00cb48d7');
    assert.ok(html.includes('malformed-banner') && html.includes('Malformed payload: too short'), html);
  });
  await atest('transport observation keeps the transport layout', async () => {
    const html = await detailHtml(11);
    assert.strictEqual(metaRoute(html), 'TRANSPORT_FLOOD');
    assert.strictEqual(row(html, 'Path Length').offset, 5, html);
    assert.strictEqual(row(html, 'Scope Code').value, '3412');
    assert.ok(html.includes('Code1: <code>3412</code> · Code2: <code>0000</code>'), 'codes read from the bytes');
    assert.strictEqual(meta(html, 'Scope'), '#be');
    assert.ok(html.includes('hex-transport'), 'transport code bytes coloured');
    assert.strictEqual(meta(html, 'Hash Size'), '1 byte');
  });

  console.log('\n' + passed + ' passed, ' + failed + ' failed');
  if (failed) process.exit(1);
})();
