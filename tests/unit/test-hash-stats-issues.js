/* Analytics > Hash Stats and Hash Issues: the adopter table sorts every
 * column by its own value, and the Hash Issues cards count what the
 * server's by_size stats and the Collision Risk table count. Runs the real
 * public/analytics.js in a vm sandbox. */
'use strict';
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');
const { loadApiBase } = require('./api-base-sandbox');

const ROOT = path.join(__dirname, '..', '..');
let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}

const elements = {};
function makeSandbox() {
  const ctx = {
    window: { addEventListener() {}, removeEventListener() {}, dispatchEvent() {} },
    document: {
      readyState: 'complete',
      documentElement: {},
      head: { appendChild() {} },
      createElement: () => ({ style: {}, addEventListener() {}, appendChild() {} }),
      getElementById: id => elements[id] || null,
      addEventListener() {},
      removeEventListener() {},
      querySelector: () => null,
      querySelectorAll: () => [],
    },
    console, Date, Math, JSON, Promise, Map, Set, URLSearchParams,
    setTimeout: fn => fn(), clearTimeout() {}, setInterval() {}, clearInterval() {},
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { hash: '' },
    getComputedStyle: () => ({ getPropertyValue: () => '' }),
    registerPage() {},
    timeAgo: iso => iso || '',
    requestAnimationFrame() {},
  };
  vm.createContext(ctx);
  loadApiBase(ctx);
  for (const f of ['public/payload-labels.js', 'public/roles.js', 'public/app.js', 'public/analytics.js']) {
    try { vm.runInContext(fs.readFileSync(path.join(ROOT, f), 'utf8'), ctx); } catch (e) { /* IIFE side effects */ }
    for (const k of Object.keys(ctx.window)) ctx[k] = ctx.window[k];
  }
  return ctx;
}

const ctx = makeSandbox();
const W = ctx.window;

// A fake element that records innerHTML and event listeners.
function fakeEl() {
  return {
    innerHTML: '', listeners: {},
    addEventListener(type, fn) { this.listeners[type] = fn; },
    querySelector: sel => (sel === '#mbAdoptersTableWrap' ? elements.mbAdoptersTableWrap : null),
    querySelectorAll: () => [],
  };
}

console.log('\n=== Hash Stats: adopter table sorting ===');
{
  // Four rows chosen so every column gives a different order.
  const nodes = [
    { name: 'bravo', pubkey: 'b1', role: 'sensor', hashSize: 2, packets: 9, lastSeen: '2026-12-01T09:00:00Z' },
    // 10:00+02:00 is 08:00Z: by time before bravo, by text after delta.
    { name: 'Alpha', pubkey: 'a1', role: 'room', hashSize: 3, packets: 10, lastSeen: '2026-12-01T10:00:00+02:00' },
    { name: 'charlie', pubkey: 'c1', role: 'repeater', hashSize: 3, packets: 100, lastSeen: '2026-11-30T23:00:00Z' },
    { name: 'delta', pubkey: 'd1', role: 'companion', hashSize: 2, packets: 1000, lastSeen: '2026-12-01T09:30:00Z' },
  ];
  const caps = [
    { pubkey: 'b1', status: 'confirmed' },
    { pubkey: 'a1', status: 'unknown' },
    { pubkey: 'c1', status: 'unknown' },
    { pubkey: 'd1', status: 'suspected' },
  ];

  // Render, then drive the real click handler with header and filter clicks.
  function orderAfterClicks(clicks) {
    elements.mbAdoptersSection = fakeEl();
    elements.mbAdoptersTableWrap = { innerHTML: '' };
    W._analyticsRenderMultiByteAdopters(nodes, caps);
    const click = elements.mbAdoptersSection.listeners.click;
    assert.ok(click, 'click handler registered on the adopter section');
    for (const c of clicks) {
      if (c.startsWith('filter:')) {
        const btn = { dataset: { mbFilter: c.slice(7) } };
        click({ target: { closest: sel => (sel === '[data-mb-filter]' ? btn : null) } });
      } else {
        const th = { dataset: { sort: c } };
        click({ target: { closest: sel => (sel === '[data-sort]' ? th : null) } });
      }
    }
    return [...elements.mbAdoptersTableWrap.innerHTML.matchAll(/<strong>([^<]+)<\/strong>/g)].map(m => m[1]);
  }

  const orders = {};
  test('Node sorts by name, case-insensitive', () =>
    assert.deepStrictEqual(orders.name = orderAfterClicks(['name']), ['Alpha', 'bravo', 'charlie', 'delta']));
  test('Role sorts by role', () =>
    assert.deepStrictEqual(orders.role = orderAfterClicks(['role']), ['delta', 'charlie', 'Alpha', 'bravo']));
  test('Status sorts confirmed, suspected, unknown', () =>
    assert.deepStrictEqual(orders.status = orderAfterClicks(['status']).slice(0, 2), ['bravo', 'delta']));
  test('Hash Size sorts by hash size, largest first on the second click', () =>
    assert.deepStrictEqual(orders.hashSize = orderAfterClicks(['hashSize', 'hashSize']).slice(0, 2).sort(), ['Alpha', 'charlie']));
  test('Adverts sorts numerically (9 < 10 < 100 < 1000)', () =>
    assert.deepStrictEqual(orders.packets = orderAfterClicks(['packets']), ['bravo', 'Alpha', 'charlie', 'delta']));
  test('Last Seen sorts by time, not by text', () =>
    assert.deepStrictEqual(orders.lastSeen = orderAfterClicks(['lastSeen']), ['charlie', 'Alpha', 'bravo', 'delta']));
  test('second click on the same column reverses it', () =>
    assert.deepStrictEqual(orderAfterClicks(['packets', 'packets']), ['delta', 'charlie', 'Alpha', 'bravo']));
  test('the full orders of Node, Role, Adverts and Last Seen all differ', () => {
    const keys = ['name', 'role', 'packets', 'lastSeen'].map(k => JSON.stringify(orders[k]));
    assert.strictEqual(new Set(keys).size, 4);
  });
  test('changing the status filter keeps the sort', () =>
    assert.deepStrictEqual(orderAfterClicks(['name', 'name', 'filter:unknown']), ['charlie', 'Alpha']));
}

console.log('\n=== Hash Issues: cards agree with the server stats ===');
{
  const statValues = html => [...html.matchAll(/class="analytics-stat-value"[^>]*>([^<]*)/g)].map(m => m[1].trim());
  const rep = (pk, role) => ({ public_key: pk, name: pk, role: role || 'repeater' });

  test('1-byte cards use unique_prefixes and collision_count, not grid cells', () => {
    elements.hashMatrix = fakeEl();
    // AA: two 1-byte repeaters (a collision). BB: one. CC: two 2-byte
    // repeaters projected onto their first byte (#1218), not a 1-byte collision.
    const cells = {};
    for (let i = 0; i < 256; i++) cells[i.toString(16).toUpperCase().padStart(2, '0')] = [];
    cells.AA = [rep('aa01'), rep('aa02')];
    cells.BB = [rep('bb01')];
    cells.CC = [rep('cc0001'), rep('cc0002')];
    W._analyticsRenderHashMatrixFromServer({
      stats: { total_nodes: 10, nodes_for_byte: 3, using_this_size: 5, unique_prefixes: 2, collision_count: 1, space_size: 256, pct_used: 2 / 256 * 100 },
      one_byte_cells: cells,
    }, 1);
    const html = elements.hashMatrix.innerHTML;
    assert.deepStrictEqual(statValues(html), ['10', '3', '0.8%', '1']);
    assert.ok(html.includes('Repeaters on 1-byte ID'), 'repeater card label');
    assert.ok(html.includes('3 of 256 cells taken, 2 shared'), 'grid note counts the projected cells');
  });

  test('2-byte collision card counts colliding prefixes, not cells', () => {
    elements.hashMatrix = fakeEl();
    const cells = {};
    for (let i = 0; i < 256; i++) cells[i.toString(16).toUpperCase().padStart(2, '0')] = { group_nodes: [], two_byte_map: {}, collision_count: 0, max_collision: 0 };
    // Two colliding 2-byte prefixes under one first byte.
    cells.AB = {
      group_nodes: [rep('abcd01'), rep('abcd02'), rep('abef01'), rep('abef02')],
      two_byte_map: { ABCD: [rep('abcd01'), rep('abcd02')], ABEF: [rep('abef01'), rep('abef02')] },
      collision_count: 2, max_collision: 2,
    };
    W._analyticsRenderHashMatrixFromServer({
      stats: { total_nodes: 10, nodes_for_byte: 4, using_this_size: 6, unique_prefixes: 2, collision_count: 2, space_size: 65536, pct_used: 2 / 65536 * 100 },
      two_byte_cells: cells,
    }, 2);
    const v = statValues(elements.hashMatrix.innerHTML);
    assert.strictEqual(v[1], '4', 'repeaters on 2-byte');
    assert.strictEqual(v[3], '2', 'collision card equals stats.collision_count');
  });

  test('collision table: node-count column is labelled Nodes, no 915MHz text', () => {
    elements.collisionList = { innerHTML: '' };
    W._analyticsRenderCollisionsFromServer({ collisions: [
      { prefix: 'AA', appearances: 2, nodes: [rep('aa01'), rep('aa02')], max_dist_km: 120, classification: 'regional', with_coords: 2 },
      { prefix: 'BB', appearances: 2, nodes: [rep('bb01'), rep('bb02')], max_dist_km: 300, classification: 'distant', with_coords: 2 },
    ] }, 1);
    const html = elements.collisionList.innerHTML;
    assert.ok(html.includes('<th scope="col">Nodes</th>'), 'Nodes header');
    assert.ok(!html.includes('Appearances'), 'no Appearances header');
    assert.ok(!html.includes('915'), 'no hardcoded 915MHz');
  });

  test('no text claims the collisions are observed in packet traffic', () => {
    const src = fs.readFileSync(path.join(ROOT, 'public/analytics.js'), 'utf8');
    assert.ok(!/observed in packet traffic/.test(src));
  });
}

console.log(`\n${passed} passed, ${failed} failed`);
if (failed) process.exit(1);
