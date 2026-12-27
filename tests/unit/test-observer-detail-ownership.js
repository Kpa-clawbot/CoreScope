/* #2316: exercise the real page lifecycle with explicitly ordered API completions. */
'use strict';
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

function harness(failChartAt = 0) {
  const elements = new Map();
  const requests = [];
  const charts = [];
  let chartAttempts = 0;
  let page;
  function element(id) {
    const children = [];
    const el = { textContent: '', firstChild: { textContent: '' }, listeners: {}, htmlWrites: 0,
      remove() { children.forEach(child => child.remove()); elements.delete(id); },
      addEventListener(name, fn) { this.listeners[name] = fn; }, setAttribute() {} };
    let html = '';
    Object.defineProperty(el, 'innerHTML', {
      get() { return html; },
      set(value) {
        el.htmlWrites++;
        children.forEach(child => child.remove());
        children.length = 0;
        html = value;
        el.firstChild = { textContent: '' };
        for (const match of value.matchAll(/id="([^"]+)"/g)) {
          const child = element(match[1]);
          children.push(child);
          elements.set(match[1], child);
        }
      },
    });
    return el;
  }
  const app = element('app');
  class Chart {
    static defaults = {};
    constructor(canvas, config) {
      if (++chartAttempts === failChartAt) throw new Error('<chart construction failure>');
      this.config = config;
      this.destroyed = false;
      charts.push(this);
    }
    destroy() { this.destroyed = true; }
  }
  const context = vm.createContext({
    window: {}, document: { documentElement: {}, getElementById: id => elements.get(id), querySelector: () => null },
    Chart, getComputedStyle: () => ({ getPropertyValue: () => '' }),
    HEALTH_THRESHOLDS: {}, escapeHtml: s => String(s), timeAgo: () => 'now',
    formatSkew: s => s + ' seconds', renderSkewBadge: () => '', observerSkewSeverity: () => 'ok',
    registerPage: (name, mod) => { page = mod; },
    api(url, options) {
      if (url === '/observers') return Promise.resolve({ observers: [] });
      const request = { url, options };
      requests.push(request);
      return new Promise((resolve, reject) => Object.assign(request, { resolve, reject }));
    },
  });
  // Load the same label and percentage helpers as index.html.
  vm.runInContext(fs.readFileSync(path.resolve(__dirname, '../../public/payload-labels.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.resolve(__dirname, '../../public/observer-airtime.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.resolve(__dirname, '../../public/observer-detail.js'), 'utf8'), context);
  function visit(id) {
    page.destroy();
    page.init(app, id);
    return requests.slice(-3);
  }
  function days(value) {
    elements.get('obsDaysSelect').listeners.change({ target: { value: String(value) } });
    return requests.slice(-3);
  }
  function snapshot() {
    return { title: elements.get('obsTitle').textContent,
      // Include independently updated child regions, as a real DOM does.
      html: Array.from(elements.values()).map(el => el.innerHTML).join('\n'),
      error: elements.get('obsDetailContent').firstChild.textContent,
      charts: charts.filter(c => !c.destroyed) };
  }
  return { page, app, elements, requests, charts, visit, days, snapshot };
}

function identity(id, label = id) {
  return { id, name: label, last_seen: null, model: 'Test radio', radio: '910.0,250,10,5' };
}
function analytics(label) {
  return { timeline: [{ label, count: 1 }], packetTypes: { 4: 1 },
    nodesTimeline: [{ label, count: 1 }], snrDistribution: [{ range: '0 to 5', count: 1 }], recentPackets: [] };
}
function calibration(id) {
  return [{ observerID: 'other', offsetSec: 99, samples: 99 },
    { observerID: id, offsetSec: 1, samples: 1 }, { observerID: id, offsetSec: 2, samples: 2 }];
}
function complete(requests, id, label = id) {
  requests[0].resolve(identity(id, label));
  requests[1].resolve(analytics(label));
  requests[2].resolve(calibration(id));
}
// Yield one event-loop turn after resolving promises, rather than guessing a delay.
const settled = () => new Promise(resolve => setImmediate(resolve));
let passed = 0, failed = 0;
async function test(name, fn) {
  try { await fn(); passed++; console.log('PASS ' + name); }
  catch (error) { failed++; console.error('FAIL ' + name + ': ' + error.message.split('\n')[0]); }
}

(async () => {
  await test('SNR sample count uses all histogram bands, including zero dB (#2619)', async () => {
    const h = harness();
    const pending = h.visit('A');
    pending[0].resolve(identity('A'));
    pending[1].resolve({ ...analytics('A'), timeline: [{ count: 8 }],
      snrDistribution: [{ range: '-2 to 0', count: 2 }, { range: '0 to 2', count: 1 }] });
    pending[2].resolve([]);
    await settled();
    assert.match(h.snapshot().html, /3 SNR readings/);
    assert.strictEqual(h.snapshot().charts.length, 4);
  });

  for (const order of [[0, 1, 2], [0, 2, 1], [1, 2, 0], [2, 1, 0], [1, 0, 2], [2, 0, 1]]) {
    await test('progressive detail handles completion order ' + order.join(','), async () => {
      const h = harness();
      const pending = h.visit('A');
      assert.strictEqual(pending.length, 3, 'all requests start before any resolves');
      let identityWrites;
      const done = new Set();
      for (const index of order) {
        pending[index].resolve([identity('A'), analytics('current'), calibration('A')][index]);
        done.add(index);
        await settled();
        const state = h.snapshot();
        if (done.has(0)) {
          assert.strictEqual(state.title, 'A', 'identity does not wait for secondary responses');
          assert.match(state.html, /Offline/);
          assert.match(state.html, /Test radio/);
          assert.match(state.html, /910.0 MHz/);
          if (identityWrites === undefined) identityWrites = h.elements.get('obsDetailContent').htmlWrites;
          assert.strictEqual(h.elements.get('obsDetailContent').htmlWrites, identityWrites,
            'secondary responses never rebuild the metadata DOM');
          assert.strictEqual(state.charts.length, done.has(1) ? 4 : 0);
          assert.strictEqual(/2 seconds/.test(state.html), done.has(2), 'calibration renders independently');
        } else {
          assert.strictEqual(state.charts.length, 0, 'secondary results wait for a valid identity');
        }
      }
      assert.strictEqual(h.charts.length, 4, 'charts are only constructed once');
      assert.strictEqual(h.requests.length, 3, 'no extra requests');
    });
  }

  for (const failBeforeIdentity of [false, true]) {
    await test('analytics failure preserves identity, including early failure=' + failBeforeIdentity, async () => {
      const h = harness();
      const pending = h.visit('A');
      if (failBeforeIdentity) pending[1].reject(new Error('<analytics failure>'));
      pending[0].resolve(identity('A'));
      await settled();
      if (!failBeforeIdentity) pending[1].reject(new Error('<analytics failure>'));
      pending[2].resolve(calibration('A'));
      await settled();
      assert.strictEqual(h.snapshot().title, 'A');
      assert.match(h.snapshot().html, /Test radio/);
      assert.match(h.snapshot().html, /2 seconds/);
      assert.strictEqual(h.elements.get('obsAnalytics')?.firstChild.textContent, 'Error: <analytics failure>');
      assert.doesNotMatch(h.snapshot().html, /<analytics failure>/, 'error uses textContent');
      assert.strictEqual(h.snapshot().charts.length, 0);
    });
  }

  for (const failedChart of [2, 4]) {
    await test('chart construction failure ' + failedChart + ' cleans up partial analytics and permits retry', async () => {
      const h = harness(failedChart);
      complete(h.visit('A'), 'A');
      await settled();
      assert.strictEqual(h.charts.length, failedChart - 1, 'failure follows successful chart construction');
      assert.ok(h.charts.every(chart => chart.destroyed), 'already constructed charts must be destroyed');
      assert.strictEqual(h.snapshot().charts.length, 0, 'failed analytics must retain no active charts');
      assert.strictEqual(h.snapshot().title, 'A');
      assert.match(h.snapshot().html, /Test radio/);
      assert.match(h.snapshot().html, /2 seconds/);
      assert.strictEqual(h.elements.get('obsAnalytics').firstChild.textContent, 'Error: <chart construction failure>');
      assert.doesNotMatch(h.snapshot().html, /<chart construction failure>/, 'construction error uses textContent');

      complete(h.days(1), 'A', 'retry');
      await settled();
      assert.strictEqual(h.snapshot().charts.length, 4, 'a later load can construct its own charts');
      assert.ok(h.charts.slice(0, failedChart - 1).every(chart => chart.destroyed), 'retry cannot revive failed charts');
      assert.strictEqual(h.requests.length, 6, 'only the requested retry fetches again');
    });
  }

  await test('identity failure stays visible when secondary responses settle later', async () => {
    const h = harness();
    const pending = h.visit('A');
    pending[0].reject(new Error('<identity failure>'));
    await settled();
    const before = h.snapshot();
    assert.strictEqual(before.error, 'Error: <identity failure>');
    assert.doesNotMatch(before.html, /<identity failure>/);
    pending[1].resolve(analytics('unused'));
    pending[2].reject(new Error('unused calibration failure'));
    await settled();
    assert.deepStrictEqual(h.snapshot(), before);
  });

  for (const leave of ['route', 'days', 'revisit', 'destroy']) {
    for (const failure of [false, true]) {
      await test('early identity then ' + leave + ' rejects stale secondary ' + (failure ? 'errors' : 'results'), async () => {
        const h = harness();
        const old = h.visit('A');
        old[0].resolve(identity('A', 'old identity'));
        await settled();
        assert.strictEqual(h.snapshot().title, 'old identity');
        if (leave === 'route') complete(h.visit('B'), 'B');
        if (leave === 'days') complete(h.days(1), 'A', 'current window');
        if (leave === 'revisit') { complete(h.visit('B'), 'B'); complete(h.visit('A'), 'A', 'new visit'); }
        if (leave === 'destroy') h.page.destroy();
        await settled();
        const before = h.snapshot();
        if (failure) { old[1].reject(new Error('stale analytics')); old[2].reject(new Error('stale clock')); }
        else { old[1].resolve(analytics('stale')); old[2].resolve(calibration('A')); }
        await settled();
        assert.deepStrictEqual(h.snapshot(), before);
      });
    }
  }

  for (const [rx, tx, expected] of [
    ['3', '5', '166.7%'],
    [8, 0, '0.0%'],
    [10000, 1, '<0.1%'],
    [0, 0, '— (no RX reports)'],
  ]) {
    await test('TX / RX report ratio excludes unknown reports and shows ' + expected, async () => {
      const h = harness();
      const [info, data, clock] = h.visit('A');
      info.resolve(identity('A'));
      data.resolve({ ...analytics('sample'), reportsByDirection: { rx, tx, unknown: 12 } });
      clock.resolve([]);
      await settled();
      const html = h.elements.get('obsAnalytics').innerHTML.replace(/&lt;/g, '<');
      assert.ok(html.includes('TX / RX report ratio ' + expected), 'expected TX / RX report ratio ' + expected);
    });
  }

  await test('direction totals leave the retained duration to the selected range label', async () => {
    const h = harness();
    complete(h.visit('A'), 'A');
    await settled();
    const [info, data, clock] = h.days(30);
    assert.strictEqual(data.url, '/observers/A/analytics?days=30');
    info.resolve(identity('A'));
    data.resolve({ timeline: [{ label: 'retained', count: 4 }], reportsByDirection: { rx: 1, tx: 2, unknown: 1 } });
    clock.resolve([]);
    await settled();
    assert.match(h.elements.get('obsAnalytics').innerHTML,
      />Retained reports in the selected window · Received \(RX\) 1 · Transmitted \(TX\) 2 · Unknown 1</);
  });

  await test('direction totals include zeroes and omit unavailable counts', async () => {
    const h = harness();
    for (const reportsByDirection of [{ rx: '0', tx: 2, unknown: 1 }, undefined, { rx: 5, tx: 1 }, { rx: null, tx: 0, unknown: 0 }]) {
      const [info, data, clock] = h.visit('A');
      info.resolve(identity('A'));
      data.resolve({ ...analytics('sample'), reportsByDirection });
      clock.resolve([]);
      await settled();
      const html = h.elements.get('obsAnalytics').innerHTML;
      if (reportsByDirection?.tx === 2) {
        assert.match(html, /Received \(RX\) 0.*Transmitted \(TX\) 2.*Unknown 1/);
        assert.match(html, /TX \/ RX report ratio — \(no RX reports\)/);
      } else {
        assert.doesNotMatch(html, /Received \(RX\)/, 'missing counts must not imply zero');
        assert.doesNotMatch(html, /TX \/ RX/, 'incomplete direction counts cannot establish a report ratio');
      }
      assert.strictEqual(h.snapshot().charts.length, 4);
    }
  });

  await test('current success renders four charts and the last matching calibration without extra calls', async () => {
    const h = harness();
    complete(h.visit('A /?'), 'A /?', 'Current observer');
    await settled();
    assert.strictEqual(h.snapshot().title, 'Current observer');
    assert.strictEqual(h.snapshot().charts.length, 4);
    assert.match(h.snapshot().html, /2 seconds/);
    assert.doesNotMatch(h.snapshot().html, /99 seconds/);
    assert.deepStrictEqual(h.requests.map(r => r.url), [
      '/observers/A%20%2F%3F', '/observers/A%20%2F%3F/analytics?days=7', '/observers/clock-skew']);
    assert.strictEqual(h.requests[2].options.ttl, 30000);
  });

  for (const failure of [false, true]) {
    await test('A to B ignores late A ' + (failure ? 'failure' : 'success') + ' and preserves B charts', async () => {
      const h = harness();
      const old = h.visit('A');
      complete(h.visit('B'), 'B');
      await settled();
      const before = h.snapshot();
      if (failure) old[1].reject(new Error('old failure'));
      complete(old, 'A');
      await settled();
      assert.deepStrictEqual(h.snapshot(), before, 'late A must not change B content or chart instances');
    });
  }

  await test('A to B to A gives the second A visit ownership', async () => {
    const h = harness();
    const old = h.visit('A');
    complete(h.visit('B'), 'B');
    await settled();
    complete(h.visit('A'), 'A', 'A new visit');
    await settled();
    const before = h.snapshot();
    complete(old, 'A', 'A old visit');
    await settled();
    assert.deepStrictEqual(h.snapshot(), before, 'matching observer IDs do not make an old visit current');
  });

  for (const failure of [false, true]) {
    await test('rapid day changes ignore older ' + (failure ? 'errors' : 'results'), async () => {
      const h = harness();
      const week = h.visit('A');
      const day = h.days(1);
      const threeDays = h.days(3);
      complete(threeDays, 'A', 'three days');
      await settled();
      const before = h.snapshot();
      if (failure) day[0].reject(new Error('old day failed'));
      complete(day, 'A', 'one day');
      complete(week, 'A', 'seven days');
      await settled();
      assert.deepStrictEqual(h.snapshot(), before, 'only latest selected days may update the view');
      assert.deepStrictEqual(h.requests.filter(r => r.url.includes('/analytics')).map(r => r.url), [
        '/observers/A/analytics?days=7', '/observers/A/analytics?days=1', '/observers/A/analytics?days=3']);
    });
  }

  await test('stale success cannot clear the current request error', async () => {
    const h = harness();
    const old = h.visit('A');
    const current = h.visit('B');
    current[0].reject(new Error('<current error>'));
    complete(current, 'B');
    await settled();
    const before = h.snapshot();
    assert.strictEqual(before.error, 'Error: <current error>');
    assert.doesNotMatch(before.html, /<current error>/);
    complete(old, 'A');
    await settled();
    assert.deepStrictEqual(h.snapshot(), before, 'current error must remain visible');
  });

  for (const failure of [false, true]) {
    await test('destroy invalidates pending ' + (failure ? 'failure' : 'success') + ' even before DOM removal', async () => {
      const h = harness();
      complete(h.visit('A'), 'A');
      await settled();
      const pending = h.days(30);
      h.page.destroy();
      const before = h.snapshot();
      assert.ok(h.charts.every(c => c.destroyed), 'existing charts are cleaned up');
      if (failure) pending[0].reject(new Error('disposed failure'));
      complete(pending, 'A', 'disposed');
      await settled();
      assert.deepStrictEqual(h.snapshot(), before, 'destroyed page must receive no further writes');
    });
  }

  await test('optional clock calibration failure still renders current detail', async () => {
    const h = harness();
    const pending = h.visit('A');
    pending[2].reject(new Error('calibration unavailable'));
    complete(pending, 'A');
    await settled();
    assert.strictEqual(h.snapshot().title, 'A');
    assert.strictEqual(h.snapshot().charts.length, 4);
    assert.doesNotMatch(h.snapshot().html, /Clock Offset/);
  });

  await test('recent packets identify the observer direction and omit TX signal (#2674)', async () => {
    const h = harness();
    const pending = h.visit('A');
    const packet = { payload_type: 4, snr: 0, rssi: -96, path_json: '["aa"]' };
    pending[0].resolve(identity('A'));
    pending[1].resolve({ ...analytics('A'), recentPackets: [
      { ...packet, direction: 'tx', snr: 12 },
      { ...packet, direction: 'rx' },
      { ...packet, direction: null },
      { ...packet, direction: 'other' },
    ] });
    pending[2].resolve([]);
    await settled();
    const rows = h.elements.get('obsRecentPackets').innerHTML.match(/<tr [\s\S]+?<\/tr>/g);
    assert.strictEqual(rows.length, 4);
    assert.match(rows[0], />TX</);
    assert.doesNotMatch(rows[0], /12\.0|-96/);
    assert.match(rows[1], />RX</);
    for (const row of rows.slice(2)) {
      assert.match(row, /direction unknown/i);
      assert.doesNotMatch(row, />[TR]X</);
    }
    for (const row of rows.slice(1)) assert.match(row, /<td>0\.0<\/td>\s*<td>-96<\/td>/);
    assert.strictEqual(h.requests.length, 3);
  });

  await test('#2320 each visit requests the displayed seven-day default', async () => {
    const h = harness();
    complete(h.visit('A'), 'A');
    await settled();
    complete(h.days(30), 'A');
    await settled();
    const next = h.visit('B');
    assert.match(h.app.innerHTML, /value="7" selected/);
    assert.strictEqual(next[1].url, '/observers/B/analytics?days=7', 'new observer request must match displayed days');
    complete(next, 'B');
    await settled();
    complete(h.days(1), 'B');
    await settled();
    const revisit = h.visit('A');
    assert.strictEqual(revisit[1].url, '/observers/A/analytics?days=7', 'revisited observer request must match displayed days');
    complete(revisit, 'A');
    await settled();
    assert.strictEqual(h.requests.length, 15, 'three detail requests per load, without a corrective refetch');
  });
  console.log(`Observer detail ownership: ${passed} passed, ${failed} failed`);
  process.exitCode = failed ? 1 : 0;
})();
