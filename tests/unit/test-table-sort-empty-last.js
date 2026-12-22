/* test-table-sort-empty-last.js: a column marked data-empty-last keeps its
 * empty cells below the filled ones in both directions (#2733 follow-up).
 * Runs the real public/table-sort.js against a minimal fake DOM.
 */
'use strict';
const path = require('path');
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

function el(attrs) {
  const a = Object.assign({}, attrs);
  const listeners = {};
  return {
    style: {}, children: [],
    classList: { add() {}, remove() {} },
    getAttribute: k => (k in a ? a[k] : null),
    setAttribute: (k, v) => { a[k] = String(v); },
    hasAttribute: k => k in a,
    removeAttribute: k => { delete a[k]; },
    addEventListener: (t, fn) => { listeners[t] = fn; },
    removeEventListener: () => {},
    querySelector: () => null,
    appendChild(c) { this.children.push(c); return c; },
    click() { listeners.click({ type: 'click' }); },
  };
}

function table(values, emptyLast) {
  const th = el(Object.assign({ 'data-sort-key': 'role' }, emptyLast ? { 'data-empty-last': '' } : {}));
  const rows = values.map(v => ({ v, cells: [el({ 'data-value': v })] }));
  const tbody = el({});
  tbody.querySelectorAll = () => rows.slice();
  tbody.appendChild = function (r) { rows.splice(rows.indexOf(r), 1); rows.push(r); return r; };
  const thead = el({});
  thead.querySelectorAll = () => [th];
  const tbl = el({});
  tbl.querySelector = s => (s === 'thead' ? thead : s === 'tbody' ? tbody : null);
  return { tbl, th, order: () => rows.map(r => r.v) };
}

const ctx = { console, document: { createElement: () => el({}) }, localStorage: { getItem: () => null, setItem() {} } };
ctx.window = ctx;
vm.createContext(ctx);
vm.runInContext(fs.readFileSync(path.resolve(__dirname, '../../public/table-sort.js'), 'utf8'), ctx);

let failed = 0;
function test(name, fn) {
  try { fn(); console.log(`  ✓ ${name}`); }
  catch (e) { failed++; console.log(`  ✗ ${name}\n    ${e.message}`); }
}

console.log('── TableSort data-empty-last ──');
const values = ['', 'Repeater', '', 'Companion', 'Room server', ''];
test('ascending keeps empty cells last', () => {
  const t = table(values, true);
  ctx.TableSort.init(t.tbl);
  t.th.click();
  assert.deepStrictEqual(t.order(), ['Companion', 'Repeater', 'Room server', '', '', '']);
});
test('descending keeps empty cells last', () => {
  const t = table(values, true);
  ctx.TableSort.init(t.tbl);
  t.th.click();
  t.th.click();
  assert.deepStrictEqual(t.order(), ['Room server', 'Repeater', 'Companion', '', '', '']);
});
test('without the attribute empty cells follow the direction, as before', () => {
  const t = table(values, false);
  ctx.TableSort.init(t.tbl);
  t.th.click();
  assert.deepStrictEqual(t.order().slice(0, 3), ['', '', '']);
});
process.exit(failed === 0 ? 0 : 1);
