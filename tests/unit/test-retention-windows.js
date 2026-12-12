'use strict';
// limitWindowsToRetention (roles.js): the window lists of Analytics and
// observer detail end where the packets of the server end.
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const { loadApiBase } = require('./api-base-sandbox');
const REPO_ROOT = path.resolve(__dirname, '..', '..');

function makeSelect(values, selected) {
  const select = {
    options: [], changes: 0,
    get value() { const o = this.options.find(x => x.selected); return o ? o.value : ''; },
    set value(v) { this.options.forEach(o => { o.selected = o.value === v; }); },
    dispatchEvent(e) { if (e.type === 'change') this.changes++; },
  };
  values.forEach(v => select.options.push({
    value: v, textContent: 'w' + v, selected: v === selected,
    remove() { select.options.splice(select.options.indexOf(this), 1); },
  }));
  return select;
}

async function limited(retention, values, selected) {
  const ctx = {
    console, Date, Event: class { constructor(type) { this.type = type; } },
    document: { readyState: 'complete', createElement: () => ({ style: {} }), head: { appendChild() {} },
      getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {},
      documentElement: { style: { setProperty() {} } } },
    location: { protocol: 'https:', host: 'x.example', hash: '' },
    fetch: () => Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ packetRetentionHours: retention }) }),
  };
  ctx.window = {};
  vm.createContext(ctx);
  loadApiBase(ctx);
  vm.runInContext(fs.readFileSync(path.join(REPO_ROOT, 'public/roles.js'), 'utf8'), ctx);
  const select = makeSelect(values, selected);
  await ctx.window.limitWindowsToRetention(select, v => v * 24);
  return [select.options.map(o => o.textContent).join('|'), select.value, select.changes];
}

(async () => {
  const days = ['1', '3', '7', '30'];
  const cases = [
    ['a server that keeps everything changes nothing', undefined, days, '7', ['w1|w3|w7|w30', '7', 0]],
    ['the first window beyond the retention stands for everything', 336, days, '7', ['w1|w3|w7|All data (up to 14 days)', '7', 0]],
    ['so does one that equals it', 168, days, '7', ['w1|w3|All data (up to 7 days)', '7', 0]],
    ['a default beyond the retention moves to everything', 72, days, '7', ['w1|All data (up to 3 days)', '3', 1]],
    ['under two days it is in hours', 12.5, days, '7', ['All data (up to 13 hours)', '1', 1]],
    ['a retention beyond every window leaves the list alone', 1000, days, '7', ['w1|w3|w7|w30', '7', 0]],
    ['with an entry for all data, longer windows go', 336, ['', '1', '7', '30'], '', ['All data (up to 14 days)|w1|w7', '', 0]],
    ['except the one a shared link selected', 336, ['', '1', '7', '30'], '30', ['All data (up to 14 days)|w1|w7|w30', '30', 0]],
  ];
  for (const [name, retention, values, selected, want] of cases) {
    assert.deepStrictEqual(await limited(retention, values, selected), want, name);
    console.log('  ✅ ' + name);
  }
})().catch(e => { console.error(e); process.exit(1); });
