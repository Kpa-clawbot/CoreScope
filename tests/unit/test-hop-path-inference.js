/**
 * Unit tests for HopResolver.inferPath(): the hops of one observation, with the
 * candidates of every unnamed hop ranked by how well they fit the path. The
 * ranking never names a hop. Every node here is synthetic.
 *
 * Firmware facts the model relies on (firmware/src/Mesh.cpp routeRecvPacket +
 * wasSeen): a flood relayer appends its own hash, so the last hop is the one
 * the observer heard directly; and a node forwards a packet once, so a node
 * appears at most once in a path.
 */
'use strict';
const REPO_ROOT = require('path').resolve(__dirname, '..', '..');
const fs = require('fs');
const vm = require('vm');

const code = fs.readFileSync(REPO_ROOT + '/public/hop-resolver.js', 'utf8');
const sandbox = { window: {}, console: { debug() {}, log: console.log, warn: console.warn, error: console.error } };
vm.createContext(sandbox);
vm.runInContext(code, sandbox);
const HopResolver = sandbox.window.HopResolver;

let passed = 0;
let failed = 0;
function assert(condition, msg) {
  if (condition) { passed++; console.log('  ✓ ' + msg); }
  else { failed++; console.error('  ✗ ' + msg); }
}

// 0.25° of latitude ≈ 28 km, a comfortable single LoRa hop.
const STEP = 0.25;
function rpt(pubkey, name, lat, lon, role) {
  return { public_key: pubkey, name, role: role || 'repeater', lat, lon };
}
const at = (i) => 40 + i * STEP;
const pk = (entry) => entry && entry.pubkey;
const top = (entry) => entry && entry.candidates[0];
const named = (out) => out.map(e => e.name || e.hop).join(',');

console.log('\n=== HopResolver.inferPath ===\n');

console.log('Test 1: the same prefix at two positions resolves independently');
{
  const a1 = rpt('aa01' + '0'.repeat(60), 'A-near-start', at(0), -100);
  const a2 = rpt('aa02' + '0'.repeat(60), 'A-near-observer', at(3), -100);
  const b1 = rpt('b100' + '0'.repeat(60), 'B1', at(1), -100);
  const b2 = rpt('b200' + '0'.repeat(60), 'B2', at(2), -100);
  HopResolver.init([a1, a2, b1, b2]);
  HopResolver.setAffinity(null);
  const out = HopResolver.inferPath(['AA', 'B1', 'B2', 'AA'], { observer: { lat: at(4), lon: -100 } });
  assert(Array.isArray(out) && out.length === 4, 'returns one entry per hop');
  assert(pk(out[0]) === null && pk(out[3]) === null, 'two nodes share AA, so neither AA hop has a name');
  assert(top(out[0]).pubkey === a1.public_key, 'the AA node near the start ranks first at hop 0 — got ' + top(out[0]).name);
  assert(top(out[3]).pubkey === a2.public_key, 'the AA node near the observer ranks first at hop 3 — got ' + top(out[3]).name);
  assert(out[0].hop === 'AA' && out[3].hop === 'AA', 'each entry carries its hop prefix');
  assert(out[1].name === 'B1' && out[2].name === 'B2', 'the unique prefixes are named');
}

console.log('\nTest 2: the last hop is anchored to the observer');
{
  const near = rpt('cc01' + '0'.repeat(60), 'C-near', at(0), -100);
  const far = rpt('cc02' + '0'.repeat(60), 'C-far', at(6), -100);
  HopResolver.init([far, near]);
  const out = HopResolver.inferPath(['CC'], { observer: { lat: at(0) - STEP / 2, lon: -100 } });
  assert(top(out[0]).pubkey === near.public_key, 'the candidate within range of the observer ranks first — got ' + top(out[0]).name);
  assert(top(out[0]).confidence > 0.7, 'and fits well — ' + top(out[0]).confidence.toFixed(2));
  assert(out[0].name === null && out[0].candidates.length === 2, 'but the hop has no name');
}

console.log('\nTest 3: a lone candidate far from both neighbours is unreliable');
{
  const d1 = rpt('d100' + '0'.repeat(60), 'D1', at(0), -100);
  const d2 = rpt('d200' + '0'.repeat(60), 'D2', at(2), -100);
  const farE = rpt('ee00' + '0'.repeat(60), 'E-far-away', at(0) + 9, -100); // ~1000 km
  HopResolver.init([d1, d2, farE]);
  const out = HopResolver.inferPath(['D1', 'EE', 'D2'], { observer: { lat: at(3), lon: -100 } });
  assert(out[1].unreliable === true && pk(out[1]) === farE.public_key, 'EE keeps its name, marked unreliable');
  assert(pk(out[0]) === d1.public_key && pk(out[2]) === d2.public_key, 'its neighbours still resolve');
}

console.log('\nTest 4: a node never appears twice in one path');
{
  const a1 = rpt('ab01' + '0'.repeat(60), 'AB-1', at(0), -100);
  const a2 = rpt('ab02' + '0'.repeat(60), 'AB-2', at(1), -100);
  HopResolver.init([a1, a2]);
  const out = HopResolver.inferPath(['AB', 'AB', 'AB'], { observer: { lat: at(1), lon: -100 } });
  const picked = out.map(top).filter(c => c.confidence > 0.5).map(c => c.pubkey);
  assert(new Set(picked).size === picked.length, 'no node fits well at two hops — got ' + out.map(e => top(e).name + ' ' + top(e).confidence.toFixed(2)).join(','));
  assert(top(out[2]).pubkey === a2.public_key, 'the hop beside the observer ranks the nearer node first');
  HopResolver.init([a1, rpt('cb00' + '0'.repeat(60), 'CB', at(1), -100)]);
  const once = HopResolver.inferPath(['AB', 'CB', 'AB'], { observer: { lat: at(1), lon: -100 } });
  assert(named(once) === 'AB-1,CB,AB', 'a named node keeps its first hop only — got ' + named(once));
  assert(once[2].candidates[0].usedAt === 0, 'and the second hop says where the path has it');
}

console.log('\nTest 5: a neighbour-graph link breaks a geographic tie');
{
  // Two F3 candidates mirror each other across the G0–G2 line: equal distances.
  const left = rpt('f300' + '0'.repeat(60), 'F3-left', at(1), -100.3);
  const right = rpt('f311' + '0'.repeat(60), 'F3-right', at(1), -99.7);
  const g0 = rpt('9000' + '0'.repeat(60), 'G0', at(0), -100);
  const g2 = rpt('9200' + '0'.repeat(60), 'G2', at(2), -100);
  const obs = { observer: { lat: at(3), lon: -100 } };
  HopResolver.init([left, right, g0, g2]);
  HopResolver.setAffinity(null);
  const noLink = HopResolver.inferPath(['90', 'F3', '92'], obs);
  assert(top(noLink[1]).confidence < 0.7, 'without a link neither fits better — ' + top(noLink[1]).confidence.toFixed(2));
  HopResolver.setAffinity({ edges: [{ source: g0.public_key, target: right.public_key, score: 1 }] });
  const linked = HopResolver.inferPath(['90', 'F3', '92'], obs);
  assert(top(linked[1]).pubkey === right.public_key && linked[1].name === null, 'the linked candidate ranks first, without naming the hop');
  assert(top(linked[1]).confidence > top(noLink[1]).confidence, 'and fits better');
  HopResolver.setAffinity(null);
  const unknownPrefix = HopResolver.inferPath(['90', 'E7', '92'], obs);
  assert(unknownPrefix[1].name === null && unknownPrefix[1].candidates.length === 0,
    'a prefix no node has stays a prefix');
}

console.log('\nTest 6: an observer without GPS (null or 0,0) falls back to its IATA region');
{
  const nearZero = rpt('7a01' + '0'.repeat(60), 'Near-0,0', 1, 1);
  const inRegion = rpt('7a02' + '0'.repeat(60), 'In-region', 30.2, -97.7);
  const opts = { observers: [{ id: 'OBS1', iata: 'XYZ' }], iataCoords: { XYZ: { lat: 30.3, lon: -97.7 } } };
  HopResolver.init([nearZero, inRegion], opts);
  const zero = HopResolver.inferPath(['7A'], { observer: { lat: 0, lon: 0 }, observerId: 'OBS1' });
  assert(top(zero[0]).pubkey === inRegion.public_key, '0,0 is ignored, the region anchors — got ' + top(zero[0]).name);
  const none = HopResolver.inferPath(['7A'], { observer: null, observerId: 'OBS1' });
  assert(top(none[0]).pubkey === inRegion.public_key, 'null position → region anchors — got ' + top(none[0]).name);
  const nothing = HopResolver.inferPath(['7A'], {});
  assert(top(nothing[0]).confidence <= 0.6, 'without an anchor no candidate stands out');
}

console.log('\nTest 7: a resolved pubkey is a name only when the node list agrees');
{
  const h1 = rpt('4401' + '0'.repeat(60), 'H-near', at(0), -100);
  const h2 = rpt('4402' + '0'.repeat(60), 'H-server', at(1), -100);
  HopResolver.init([h1, h2]);
  const opts = { observer: { lat: at(0), lon: -100 } };
  const guess = HopResolver.inferPath(['44'], Object.assign({ resolvedPath: [h2.public_key] }, opts));
  assert(guess[0].name === null && guess[0].candidates.length === 2, 'a stored guess for a shared prefix is no name');
  const sure = HopResolver.inferPath(['4402'], Object.assign({ resolvedPath: [h2.public_key] }, opts));
  assert(pk(sure[0]) === h2.public_key, 'a certain one is');
  const unsure = HopResolver.inferPath(['4402'], Object.assign({ resolvedPath: [null] }, opts));
  assert(unsure[0].name === null && unsure[0].candidates.length === 1, 'a null entry stays unnamed');
}

console.log('\nTest 8: the origin anchors the first hop');
{
  const n1 = rpt('5501' + '0'.repeat(60), 'N-north', at(8), -100);
  const n2 = rpt('5502' + '0'.repeat(60), 'N-south', at(0), -100);
  HopResolver.init([n1, n2]);
  const out = HopResolver.inferPath(['55'], { origin: { lat: at(0) - STEP, lon: -100 } });
  assert(top(out[0]).pubkey === n2.public_key, 'the candidate near the sender ranks first — got ' + top(out[0]).name);
}

console.log('\nTest 9: a candidate without GPS is named when it is the only one');
{
  const noGps = { public_key: '6600' + '0'.repeat(60), name: 'NoGPS', role: 'repeater', lat: null, lon: null };
  HopResolver.init([noGps]);
  const out = HopResolver.inferPath(['66'], { observer: { lat: 40, lon: -100 } });
  assert(out[0].name === 'NoGPS' && out[0].pubkey === noGps.public_key, 'named');
  assert(out[0].located === false && out[0].unreliable === false, 'but without a place');
}

console.log('\nTest 10: edge cases and output shape');
{
  HopResolver.init([rpt('7700' + '0'.repeat(60), 'Only', 40, -100), rpt('7701' + '0'.repeat(60), 'Other', 40.1, -100)]);
  assert(HopResolver.inferPath([], {}).length === 0, 'empty path → []');
  assert(HopResolver.inferPath(null).length === 0, 'null path → []');
  const out = HopResolver.inferPath(['77'], { observer: { lat: 40, lon: -100 } });
  const sum = out[0].candidates.reduce((s, c) => s + c.confidence, 0);
  assert(sum <= 1 + 1e-9, 'candidate confidences sum to at most 1 — ' + sum.toFixed(3));
  assert(out[0].candidates[0].confidence >= out[0].candidates[1].confidence, 'candidates sorted by confidence');
  const comp = rpt('7800' + '0'.repeat(60), 'Companion', 40, -100, 'companion');
  HopResolver.init([comp]);
  assert(HopResolver.inferPath(['78'], {})[0].candidates.length === 0, 'companions never appear as hops');
}

console.log('\nTest 10b: a TRACE route may come back through a node (#2520)');
{
  // Firmware Packet::calculatePacketHash mixes path_len into a TRACE hash
  // ("TRACE packets can revisit same node on return path"), so A → B → A is a
  // real TRACE route. Every other packet visits a node once (Test 4).
  const a = rpt('ac00' + '0'.repeat(60), 'A-ONLY', 40, -100);
  const b = rpt('bc00' + '0'.repeat(60), 'B-14KM', 40.126, -100); // ~14 km north
  HopResolver.init([a, b]);
  HopResolver.setAffinity(null);
  const obs = { observer: { lat: 39.95, lon: -100 } };

  const flood = HopResolver.inferPath(['AC', 'BC', 'AC'], obs);
  assert(flood.filter(e => pk(e) === a.public_key).length === 1, 'without allowRevisit, A takes one position');
  assert(named(flood) === 'A-ONLY,B-14KM,AC', 'its first — got ' + named(flood));

  const trace = HopResolver.inferPath(['AC', 'BC', 'AC'], Object.assign({ allowRevisit: true }, obs));
  assert(pk(trace[0]) === a.public_key && pk(trace[2]) === a.public_key,
    'with allowRevisit both AC hops are A — got ' + trace.map(e => e.name).join(','));
  assert(pk(trace[1]) === b.public_key, 'and the middle hop is B');
  assert(trace.every(e => !e.unreliable), 'no hop is unreliable');

  // Ranking: a far-away AC does not win either visit.
  const far = rpt('ac11' + '0'.repeat(60), 'A-FAR', 42.7, -100); // ~300 km
  HopResolver.init([a, b, far]);
  const withFar = HopResolver.inferPath(['AC', 'BC', 'AC'], Object.assign({ allowRevisit: true }, obs));
  assert(top(withFar[0]).pubkey === a.public_key && top(withFar[2]).pubkey === a.public_key,
    'the nearby A ranks above a far AC on both visits');

  // A radio does not hear its own transmission: a node is never its own next
  // hop, but it may return after an unknown hop.
  HopResolver.init([a, b]);
  const twice = HopResolver.inferPath(['AC', 'AC'], Object.assign({ allowRevisit: true }, obs));
  assert(twice.filter(e => pk(e) === a.public_key).length === 1, 'A is not its own next hop');
  const gap = HopResolver.inferPath(['AC', 'E9', 'AC'], Object.assign({ allowRevisit: true }, obs));
  assert(pk(gap[0]) === a.public_key && gap[1].name === null && pk(gap[2]) === a.public_key,
    'A returns after an unknown hop — got ' + gap.map(e => e.name || e.hop).join(','));
  const gapFlood = HopResolver.inferPath(['AC', 'E9', 'AC'], obs);
  assert(gapFlood.filter(e => pk(e) === a.public_key).length === 1, 'without allowRevisit it does not');
}

console.log('\nTest 10c: confidence reuses a solve when no candidates are excluded');
{
  // Count actual solves, independent of machine speed. Keep the probe out
  // of the copy used for the timing measurement below.
  const probe = { solves: 0 };
  vm.runInNewContext(code.replace(/function solvePath\([^)]*\)\s*\{/, '$& window.solves++;'), { window: probe, console: sandbox.console });
  const resolver = probe.HopResolver;
  resolver.init(['aa01', 'aa02', 'bb01', 'bb02'].map((hex, i) =>
    rpt(hex.padEnd(64, '0'), hex, at(i), -100)));
  resolver.inferPath(['AA', 'BB']);
  assert(probe.solves === 1, 'disjoint prefixes need one solve, got ' + probe.solves);
  probe.solves = 0;
  resolver.inferPath(['AA', 'BB', 'AA'], { allowRevisit: true });
  assert(probe.solves === 1, 'TRACE permits revisits and needs one solve, got ' + probe.solves);
}

console.log('\nTest 11: performance — 64 hops × 16 candidates');
{
  // A vm sandbox routes every global lookup (Math, Infinity) through an
  // interceptor a browser does not have, which inflates timings ~10×. Load
  // a second copy into this context to time what a browser would run.
  // (init() reads window, so the global stays for the rest of this test.)
  global.window = {};
  vm.runInThisContext(code, { filename: 'hop-resolver.js' });
  const Fast = global.window.HopResolver;

  // Deterministic pseudo-random layout in a ~300 km box.
  let seed = 12345;
  const rnd = () => (seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff;
  const nodes = [];
  for (let b = 0; b < 64; b++) {
    for (let k = 0; k < 16; k++) {
      const hex = b.toString(16).padStart(2, '0') + k.toString(16).padStart(2, '0');
      nodes.push(rpt(hex + '0'.repeat(60), 'P' + hex, 30 + rnd() * 2.7, -98 + rnd() * 3));
    }
  }
  Fast.init(nodes);
  const hops = [];
  for (let i = 0; i < 64; i++) hops.push(((i * 7) % 64).toString(16).padStart(2, '0'));
  const opts = { observer: { lat: 31, lon: -97 } };
  for (let w = 0; w < 3; w++) Fast.inferPath(hops, opts); // let the JIT settle
  const times = [];
  for (let r = 0; r < 5; r++) {
    const t0 = process.hrtime.bigint();
    Fast.inferPath(hops, opts);
    times.push(Number(process.hrtime.bigint() - t0) / 1e6);
  }
  times.sort((a, b) => a - b);
  const median = times[2];
  console.log('    median ' + median.toFixed(1) + ' ms over 5 runs (target 20 ms)');
  // Headroom over the target for slower CI runners.
  assert(median < 40, 'median under 40 ms — ' + median.toFixed(1) + ' ms');
}

console.log('\n' + passed + ' passed, ' + failed + ' failed');
if (failed) process.exit(1);
