/**
 * #2206 — payload-decoded sender/recipient rows carry the "from payload" chip.
 *
 * A DM's route view draws: sender → [relay hops] → recipient, where the
 * sender and recipient names are decoded from the packet PAYLOAD (1-byte
 * srcHash/destHash) rather than from the outer path bytes. Both builders in
 * map.js flag those entries `_fromPayload: true`, and route-view.js renders a
 * chip for flagged rows. The bug (#2206): the multi-path/sequence builder
 * never set the flag, and the isolate/sequence list renderer never drew the
 * chip — so the endpoints read as ordinary hops and the displayed hop count
 * was inflated.
 *
 * Strategy (mirrors test-issue-1418-edge-weights.js): extract the SHIPPING
 * functions (`payloadChip`, `rowFor`) out of route-view.js with regexes and
 * exercise them in a vm sandbox seeded with their closure variables — if the
 * production file drifts, this test breaks. The map.js sequence builder is
 * pinned by source: every sender/recipient entry it pushes must carry
 * `_fromPayload: true`.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');

const fs = require('fs');
const path = require('path');
const vm = require('vm');

let passed = 0, failed = 0;
function assert(cond, msg) {
  if (cond) { passed++; console.log('  ✓ ' + msg); }
  else { failed++; console.error('  ✗ ' + msg); }
}

const routeSrc = fs.readFileSync(path.join(REPO_ROOT, 'public', 'route-view.js'), 'utf8');
const mapSrc = fs.readFileSync(path.join(REPO_ROOT, 'public', 'map.js'), 'utf8');

console.log('\n=== #2206 A: the chip markup lives in exactly one place ===');

const chipMatch = routeSrc.match(/function\s+payloadChip\s*\(\s*p\s*\)\s*\{[\s\S]*?\n {2}\}/);
assert(!!chipMatch, 'payloadChip() helper exists in route-view.js');

const markupSites = (routeSrc.match(/mc-rt-status-payload/g) || []).length;
assert(markupSites === 1,
  'chip markup defined exactly once, not duplicated per renderer (found ' + markupSites + ')');

const helperSites = (routeSrc.match(/var payloadBadge = payloadChip\(p\);/g) || []).length;
assert(helperSites >= 2,
  'both row builders delegate to the shared helper (found ' + helperSites + ' call sites)');

console.log('\n=== #2206 B: payloadChip() behaviour (extracted shipping function) ===');

function runPayloadChip(p) {
  const ctx = { pIn: p };
  vm.createContext(ctx);
  vm.runInContext(chipMatch[0] + '; result = payloadChip(pIn);', ctx);
  return ctx.result;
}

const chipHtml = runPayloadChip({ _fromPayload: true });
assert(typeof chipHtml === 'string' && chipHtml.indexOf('mc-rt-status-chip mc-rt-status-payload') !== -1,
  'flagged row gets the mc-rt-status-payload chip');
assert(chipHtml.indexOf('>from payload</span>') !== -1,
  'chip carries the "from payload" label');
assert(chipHtml.charAt(0) === ' ',
  'chip keeps its leading space so it separates from the node name');
assert(runPayloadChip({}) === '', 'unflagged row gets an empty badge');
assert(runPayloadChip({ _fromPayload: false }) === '', 'explicit false gets an empty badge');

console.log('\n=== #2206 C: rowFor renders the chip only for flagged rows ===');

const rowForMatch = routeSrc.match(/function\s+rowFor\s*\(\s*p\s*,\s*idx\s*\)\s*\{[\s\S]*?\n {8}\}/);
assert(!!rowForMatch, 'rowFor() function body extracted from route-view.js (isolatePath)');

function runRowFor(p, idx, iso, isoDists, isoMaxDist) {
  const ctx = {
    iso: iso, isoDists: isoDists, isoMaxDist: isoMaxDist,
    roleGlyph: function () { return '<glyph>'; },
    escapeHtml: function (s) { return String(s); },
    rampColor: function () { return '#111111'; },
    pIn: p, idxIn: idx,
  };
  vm.createContext(ctx);
  vm.runInContext(chipMatch[0] + '; ' + rowForMatch[0] + '; result = rowFor(pIn, idxIn);', ctx);
  return ctx.result;
}

const sender = { name: 'Sender', pubkey: 'aa00bb11', role: 'companion', resolved: false, isOrigin: true, _fromPayload: true };
const relay = { name: 'Relay', pubkey: 'cc22dd33', role: 'repeater', resolved: true };
const recipient = { name: 'Recipient', pubkey: 'ee44ff55', role: 'companion', resolved: false, gpsless: true, isDest: true, _fromPayload: true };
const iso = [sender, relay, recipient];
const isoDists = [12, 34];
const isoMaxDist = 34;

const senderRow = runRowFor(sender, 0, iso, isoDists, isoMaxDist);
assert(typeof senderRow === 'string' && senderRow.indexOf('<li ') === 0,
  'rowFor returns a list row');
assert(senderRow.indexOf('mc-rt-status-payload') !== -1,
  'sender row (with _fromPayload) renders the chip');
assert(senderRow.indexOf(runPayloadChip(sender)) !== -1,
  'sender row embeds the shared helper\'s exact markup');

const relayRow = runRowFor(relay, 1, iso, isoDists, isoMaxDist);
assert(relayRow.indexOf('mc-rt-status-payload') === -1,
  'relay row WITHOUT _fromPayload does not render the chip');

const recipientRow = runRowFor(recipient, 2, iso, isoDists, isoMaxDist);
assert(recipientRow.indexOf('mc-rt-status-payload') !== -1,
  'recipient row (with _fromPayload) renders the chip');

console.log('\n=== #2206 D: both route builders flag the sender and the recipient ===');

assert(/function payloadRouteEnd\([\s\S]*?const end = \{[^}]*_fromPayload: true \}/.test(mapSrc),
  'payloadRouteEnd() flags the node it finds');
assert((mapSrc.match(/await payloadRouteEnd\(origin, /g) || []).length === 2 &&
  (mapSrc.match(/await payloadRouteEnd\(opts\.destination, /g) || []).length === 2,
  'both builders take sender and recipient from it');
const ownSites = mapSrc.match(/(?:positions|raw)\.unshift\((?:Object\.assign\()?\{[^}]*\}/g) || [];
assert(ownSites.length === 2 && ownSites.every(x => /isOrigin: true/.test(x) && /_fromPayload: true/.test(x)),
  'a sender built from the payload alone is flagged too (found ' + ownSites.length + ')');

(async () => {
console.log('\n=== a route end or a hop is a node only when that is certain ===');
const ctx = vm.createContext({ window: {}, console });
vm.runInContext(fs.readFileSync(path.join(REPO_ROOT, 'public', 'hop-resolver.js'), 'utf8'), ctx);
const HR = ctx.window.HopResolver;
HR.init([
  { public_key: 'aa01', name: 'A', role: 'repeater', lat: 40, lon: -100 },
  { public_key: 'bb01', name: 'B1', role: 'repeater', lat: 41, lon: -100 },
  { public_key: 'bb02', name: 'B2', role: 'companion', lat: 42, lon: -100 },
  { public_key: 'cc01', name: 'C', role: 'companion', lat: 0, lon: 0 },
]);
const endSrc = mapSrc.match(/async function payloadRouteEnd\([\s\S]*?\n {2}\}/)[0];
const routeEnd = new Function('window', 'ensureHopResolver', endSrc + '; return payloadRouteEnd;')(ctx.window, async () => {});
const end = await routeEnd({ pubkey: 'AA' }, 'Sender');
assert(end.name === 'A' && end.pubkey === 'aa01' && end.resolved && end.lat === 40 && end._fromPayload, 'a hash of one node places it');
assert(await routeEnd({ pubkey: 'bb' }, 'Sender') === null, 'a hash that a repeater and a companion share places none');
assert(await routeEnd({ pubkey: 'dd' }, 'Sender') === null && await routeEnd(null) === null, 'nor does an unknown or missing one');
const noGps = await routeEnd({ pubkey: 'cc01', name: 'Given' }, 'Sender');
assert(noGps.name === 'Given' && noGps.gpsless && !noGps.resolved, 'without GPS it keeps its name but has no place');

const hopSrc = fs.readFileSync(path.join(REPO_ROOT, 'public', 'route-view.js'), 'utf8').match(/function nodeAtHop\([\s\S]*?\n {4}\}/)[0];
const nodeAtHop = positions => new Function('window', 'positions', hopSrc + '; return nodeAtHop;')(ctx.window, positions);
const own = { pubkey: 'bb02', resolved: true, _hopHex: 'BB' };
assert(nodeAtHop([own])('bb') === own, 'path picker: a hop of this route is the node this route has there');
assert(nodeAtHop([])('bb').pubkey === 'bb01', 'elsewhere a companion is no hop, so the one repeater is placed');
HR.add({ public_key: 'bb03', name: 'B3', role: 'repeater', lat: 43, lon: -100 });
HR.add({ public_key: 'ee01', name: 'E', role: 'repeater', lat: 0, lon: 0 });
assert(nodeAtHop([])('bb') === null && nodeAtHop([])('ee') === null, 'a shared prefix or a node without a place leaves a gap');

console.log('\n=== Summary ===');
console.log('  passed: ' + passed);
console.log('  failed: ' + failed);
if (failed > 0) process.exit(1);
})();
