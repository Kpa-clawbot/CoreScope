/* #2316: real SPA navigation, deferred HTTP responses, and real Chart instances. */
'use strict';
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const { chromium } = require('playwright');
const BASE = process.env.BASE_URL || 'http://localhost:3000';
assert.ok(['localhost', '127.0.0.1', '[::1]'].includes(new URL(BASE).hostname), 'Use a local fixture server');
const IDS = { A: 'AA'.repeat(32), B: 'BB'.repeat(32) };
const ARTIFACTS = process.env.ARTIFACT_DIR;
if (ARTIFACTS) fs.mkdirSync(ARTIFACTS, { recursive: true });
const cases = [];
function test(name, run, options = {}) { cases.push({ name, run, options }); }

async function setup(browser, viewport, theme, options) {
  const context = await browser.newContext({ viewport, colorScheme: theme });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const pending = new Map();
  const ready = new Map();
  const visits = { A: 0, B: 0 };
  const network = [];
  let holdClock = false;
  if (options.packetRetentionHours) {
    await page.route('**/api/config/client', async route => {
      const response = await route.fetch();
      const config = await response.json();
      await route.fulfill({ response, json: { ...config, packetRetentionHours: options.packetRetentionHours } });
    });
  }
  function observer(letter, visit = 0) {
    const suffix = options.longMetadata && letter === 'B' ? ' with a long comparison label' : '';
    return { id: IDS[letter], name: 'Observer ' + letter + suffix + (visit ? ' visit ' + visit : ''),
      last_seen: letter === 'B' ? new Date().toISOString() : null, packet_count: 5,
      model: 'Test radio', radio: options.longMetadata ? '910.5250244,62.5,7,5' : '910.0,250,10,5' };
  }
  await page.route('**/api/observers**', async route => {
    const url = new URL(route.request().url());
    const key = url.pathname + url.search;
    network.push(key);
    if (url.pathname === '/api/observers') {
      return route.fulfill({ json: { observers: ['A', 'B'].map(letter => observer(letter)), server_time: new Date().toISOString() } });
    }
    if (url.pathname === '/api/observers/clock-skew') {
      if (holdClock) {
        pending.set('clock', route);
        if (ready.has('clock')) ready.get('clock')();
        return;
      }
      return route.fulfill({ json: [
        { observerID: IDS.A, offsetSec: 1, samples: 11 },
        { observerID: IDS.B, offsetSec: 2, samples: 22 },
        { observerID: IDS.A, offsetSec: 3, samples: 33 },
      ] });
    }
    for (const letter of ['A', 'B']) {
      if (url.pathname === '/api/observers/' + IDS[letter]) {
        if (options.identityFailure) return route.fulfill({ status: 404, json: { error: 'fixture identity failure' } });
        return route.fulfill({ json: observer(letter, ++visits[letter]) });
      }
      if (url.pathname === '/api/observers/' + IDS[letter] + '/analytics') {
        const key = letter + ':' + url.searchParams.get('days');
        pending.set(key, route);
        if (ready.has(key)) ready.get(key)();
        return;
      }
    }
    return route.continue();
  });
  await page.goto(BASE + '/?theme=' + theme + '#/observers', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#obsTable tbody tr[data-value]');
  // The list also requests calibration. Hold only the detail request, after
  // clearing that completed list cache entry (preserve real in-flight dedup).
  holdClock = !!options.holdClock;
  if (holdClock) await page.evaluate(() => invalidateApiCache('/observers/clock-skew'));
  // Observe the real api() promises (including its in-flight deduplication),
  // so assertions wait for loadDetail's continuations, never a guessed sleep.
  await page.evaluate(() => {
    const original = api;
    window.__observerRequests = [];
    api = function (...args) {
      const promise = original(...args);
      window.__observerRequests.push({ path: args[0], promise });
      return promise;
    };
  });
  async function open(letter) {
    if (holdClock && await page.locator('#obsTitle').count()) {
      // Navigate through the real router without making the list wait for
      // this deliberately held, shared calibration request.
      await page.evaluate(id => { location.hash = '#/observers/' + id; }, IDS[letter]);
    } else {
      if (await page.locator('#obsTitle').count()) {
        await page.locator('a[title="Back to Observers"]').click();
      }
      await page.locator('#obsTable tbody tr[data-value="#/observers/' + IDS[letter] + '"]').click();
      if (viewport.width < 768) {
        await page.locator('.slide-over-panel a').filter({ hasText: 'Open full detail' }).click();
        await page.keyboard.press('Escape');
        await page.locator('.slide-over-panel[data-state="open"]').waitFor({ state: 'hidden' });
      }
    }
    await page.waitForSelector('#obsDaysSelect');
    await page.waitForFunction(id => window.__observerRequests.some(r => r.path.startsWith('/observers/' + id + '/analytics')), IDS[letter]);
    await page.evaluate(id => Promise.allSettled(window.__observerRequests.filter(r => r.path === '/observers/' + id).map(r => r.promise)), IDS[letter]);
  }
  async function held(key) {
    // Wait until this exact route is intercepted, without a timing assumption.
    if (!pending.has(key)) {
      let timeout;
      try {
        await new Promise((resolve, reject) => {
          ready.set(key, resolve);
          timeout = setTimeout(() => reject(new Error('Missing held request: ' + key)), 10000);
        });
      } finally { clearTimeout(timeout); ready.delete(key); }
    }
    const route = pending.get(key);
    assert.ok(route, 'request is held: ' + key);
    pending.delete(key);
    return route;
  }
  async function settled(path) {
    await page.evaluate(async path => {
      await Promise.allSettled(window.__observerRequests.filter(r => r.path === path).map(r => r.promise));
      await new Promise(requestAnimationFrame);
    }, path);
  }
  async function releaseClock(status = 200) {
    const route = await held('clock');
    await route.fulfill({ status, json: status === 200 ? [
      { observerID: IDS.A, offsetSec: 3, samples: 33 },
      { observerID: IDS.B, offsetSec: 2, samples: 22 },
    ] : { error: 'fixture calibration failure' } });
    await settled('/observers/clock-skew');
  }
  async function release(letter, days, status = 200, analytics) {
    const route = await held(letter + ':' + days);
    const label = letter + ' ' + days + ' days';
    await route.fulfill({ status, json: status === 200 ? analytics || {
      timeline: [{ label, count: days }], packetTypes: { 4: days },
      nodesTimeline: [{ label, count: 1 }], snrDistribution: [{ range: '0 to 5', count: days }], recentPackets: [],
    } : { error: 'fixture failure' } });
    await settled('/observers/' + IDS[letter] + '/analytics?days=' + days);
  }
  async function snapshot() {
    return page.evaluate(() => ({
      title: document.getElementById('obsTitle')?.textContent,
      content: document.getElementById('obsDetailContent')?.innerHTML,
      charts: Object.values(Chart.instances).map(chart => ({ id: chart.id, labels: chart.data.labels, connected: chart.canvas.isConnected })),
    }));
  }
  async function current(letter, days, visit = visits[letter]) {
    const state = await snapshot();
    assert.strictEqual(state.title, 'Observer ' + letter + ' visit ' + visit);
    assert.strictEqual(state.charts.length, 4, 'only four current charts, no detached stale charts');
    assert.ok(state.charts.every(chart => chart.connected));
    assert.strictEqual(state.charts[0].labels[0], letter + ' ' + days + ' days');
    assert.match(state.content, letter === 'B' ? /Online/ : /Offline/);
    assert.match(state.content, letter === 'B' ? /22 samples/ : /33 samples/);
    assert.strictEqual(await page.locator('#obsDaysSelect').inputValue(), String(days));
  }
  return { page, context, errors, open, release, releaseClock, snapshot, current, network };
}

for (const first of ['analytics', 'clock']) test('progressive-' + first + '-first', async h => {
  await h.open('B');
  assert.strictEqual(await h.page.locator('#obsTitle').textContent(), 'Observer B visit 1',
    'identity must be visible with both secondary responses held');
  const info = h.page.locator('.obs-info-grid');
  assert.match(await info.innerText(), /Online/);
  assert.match(await info.innerText(), /Test radio/);
  assert.match(await info.innerText(), /910.0 MHz/);
  assert.strictEqual((await h.snapshot()).charts.length, 0);
  assert.strictEqual(await h.page.locator('#obsAnalytics').getAttribute('aria-busy'), 'true');
  await h.page.evaluate(() => { window.__observerMetadata = document.querySelector('.obs-info-grid'); });
  if (ARTIFACTS) await h.page.screenshot({ path: path.join(ARTIFACTS, h.label + '-pending.png'), fullPage: true });
  if (first === 'analytics') {
    await h.release('B', 7);
    assert.strictEqual((await h.snapshot()).charts.length, 4, 'analytics does not wait for calibration');
    await h.releaseClock();
  } else {
    await h.releaseClock();
    assert.match((await h.snapshot()).content, /22 samples/, 'calibration does not wait for analytics');
    assert.strictEqual((await h.snapshot()).charts.length, 0);
    await h.release('B', 7);
  }
  await h.current('B', 7);
  assert.strictEqual(await h.page.locator('#obsAnalytics').getAttribute('aria-busy'), 'false');
  assert.strictEqual(await h.page.evaluate(() => window.__observerMetadata === document.querySelector('.obs-info-grid')), true,
    'secondary replies preserve the actual metadata DOM node');
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, 1);
  assert.strictEqual(h.network.filter(url => url === '/api/observers/clock-skew').length, 2,
    'one list calibration request plus one detail request');
  if (ARTIFACTS) await h.page.screenshot({ path: path.join(ARTIFACTS, h.label + '-complete.png'), fullPage: true });
}, { holdClock: true });

test('window-direction-counts', async h => {
  await h.page.evaluate(() => window.MeshConfigReady);
  await h.open('A');
  const counts = h.page.locator('#obsDirectionCounts');
  const total = h.page.locator('.obs-info-grid .stat-card').filter({ hasText: 'Total Packets' });
  const range = h.page.locator('#obsDaysSelect');
  for (const [days, label, rx, tx, unknown, expectedRatio] of [
    [7, '7 Days', 22, 1, 2, '4.5%'],
    [1, '24 Hours', 0, 1, 0, '— (no RX reports)'],
    [30, 'All data (up to 14 days)', 41, 5, 3, '12.2%'],
  ]) {
    if (days !== 7) await range.selectOption(String(days));
    await h.release('A', days, 200, {
      timeline: [{ label, count: rx + tx + unknown }], reportsByDirection: { rx, tx, unknown },
    });
    assert.strictEqual(await range.inputValue(), String(days));
    assert.strictEqual(await range.locator('option:checked').textContent(), label);
    const ratio = h.page.locator('#obsAnalytics').getByText(/^TX \/ RX report ratio /);
    assert.ok(await ratio.isVisible(), 'show the retained TX / RX report ratio for ' + label);
    assert.strictEqual(await ratio.innerText(), 'TX / RX report ratio ' + expectedRatio);
    assert.strictEqual(await counts.count(), 1, 'show the full window direction counts');
    assert.strictEqual(await counts.innerText(),
      `Retained reports in the selected window · Received (RX) ${rx} · Transmitted (TX) ${tx} · Unknown ${unknown}`);
    assert.strictEqual(await total.locator('.stat-value').innerText(), '5', 'the window leaves Total Packets unchanged');
    assert.match(await total.innerText(), /running count of packet reports.*independent of the selected window/i);
  }
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, 3, 'one analytics request per selection');
}, { packetRetentionHours: 336 });

test('analytics-error-keeps-identity', async h => {
  await h.open('B');
  await h.release('B', 7, 500);
  assert.strictEqual(await h.page.locator('#obsTitle').textContent(), 'Observer B visit 1');
  assert.match(await h.page.locator('.obs-info-grid').innerText(), /Online/);
  assert.match(await h.page.locator('#obsAnalytics').innerText(), /Error: API 500:/);
  await h.releaseClock();
  assert.match((await h.snapshot()).content, /22 samples/);
  assert.strictEqual((await h.snapshot()).charts.length, 0);
}, { holdClock: true });

test('calibration-error-keeps-identity', async h => {
  await h.open('B');
  await h.releaseClock(500);
  assert.match(await h.page.locator('.obs-info-grid').innerText(), /Test radio/);
  await h.release('B', 7);
  assert.strictEqual((await h.snapshot()).charts.length, 4);
  assert.strictEqual(await h.page.locator('.skew-detail-section').count(), 0);
}, { holdClock: true });

test('identity-error-with-late-secondary-results', async h => {
  await h.open('B');
  const before = await h.snapshot();
  assert.match(before.content, /Error: API 404:/);
  await h.release('B', 7);
  await h.releaseClock();
  assert.deepStrictEqual(await h.snapshot(), before, 'secondary success cannot hide a failed identity');
}, { holdClock: true, identityFailure: true });

test('early-identity-route-with-held-calibration', async h => {
  await h.open('A');
  assert.strictEqual(await h.page.locator('#obsTitle').textContent(), 'Observer A visit 1');
  await h.open('B');
  await h.release('B', 7);
  await h.releaseClock();
  await h.current('B', 7);
  const before = await h.snapshot();
  await h.release('A', 7);
  assert.deepStrictEqual(await h.snapshot(), before, 'old observer cannot mutate independently completed sections');
}, { holdClock: true });

test('late-success', async h => {
  await h.open('A');
  await h.open('B');
  await h.release('B', 7);
  await h.current('B', 7);
  const before = await h.snapshot();
  await h.release('A', 7);
  assert.deepStrictEqual(await h.snapshot(), before, 'late A must not replace B content, status, calibration or charts');
});

test('late-error', async h => {
  await h.open('A');
  await h.open('B');
  await h.release('B', 7);
  const before = await h.snapshot();
  await h.release('A', 7, 500);
  assert.deepStrictEqual(await h.snapshot(), before, 'late A failure must not replace B with an error');
});

test('same-observer-revisit', async h => {
  await h.open('A');
  await h.open('B');
  await h.release('B', 7);
  await h.open('A');
  await h.release('A', 7); // Both A visits share this real api() in-flight promise.
  await h.current('A', 7, 2);
  assert.strictEqual(h.network.filter(url => url.endsWith('/' + IDS.A + '/analytics?days=7')).length, 1,
    'same-observer revisit retains existing in-flight request deduplication');
});

for (const status of [200, 500]) test('rapid-days-' + status, async h => {
  await h.open('A');
  await h.page.selectOption('#obsDaysSelect', '1');
  await h.page.selectOption('#obsDaysSelect', '3');
  await h.release('A', 3);
  await h.current('A', 3);
  const before = await h.snapshot();
  await h.release('A', 1, status);
  assert.deepStrictEqual(await h.snapshot(), before, 'older window response must not replace latest results');
  await h.release('A', 7);
  assert.deepStrictEqual(await h.snapshot(), before, 'older window success must not replace latest results');
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, 3, 'exactly one analytics request per selection');
});

test('current-error', async h => {
  await h.open('A');
  await h.open('B');
  await h.release('B', 7, 500);
  const before = await h.snapshot();
  assert.match(before.content, /Error: API 500:/, 'current error stays visible');
  assert.strictEqual(before.charts.length, 0);
  await h.release('A', 7);
  assert.deepStrictEqual(await h.snapshot(), before, 'stale success must not clear current error');
});

test('visit-default-days', async h => {
  await h.open('A');
  await h.release('A', 7);
  await h.page.selectOption('#obsDaysSelect', '30');
  await h.release('A', 30);
  await h.current('A', 30);
  await h.open('B');
  async function assertDefault() {
    assert.strictEqual(await h.page.locator('#obsDaysSelect').inputValue(), '7');
    const requested = await h.page.evaluate(() => window.__observerRequests.filter(r => r.path.includes('/analytics?')).at(-1).path);
    assert.ok(requested.endsWith('?days=7'), 'new visit must request displayed 7 days; got ' + requested);
  }
  await assertDefault();
  await h.release('B', 7);
  await h.current('B', 7);
  await h.page.selectOption('#obsDaysSelect', '1');
  await h.release('B', 1);
  await h.current('B', 1);
  await h.open('A');
  await assertDefault();
  await h.release('A', 7);
  await h.current('A', 7);
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, 5, 'no corrective refetch on either new visit');
});

// #2342: comparison results can precede the router's heading focus frame.
for (const lateFocus of [false, true]) test('dispose-and-controls' + (lateFocus ? '-late-focus' : ''), async h => {
  await h.open('A');
  await h.release('A', 7);
  await h.current('A', 7);
  await h.page.selectOption('#obsCompareWithPicker', IDS.B);
  assert.strictEqual(await h.page.locator('[data-action="compare-with-go"]').isEnabled(), true);
  await h.page.selectOption('#obsDaysSelect', '30');
  if (lateFocus) await h.page.evaluate(() => {
    const init = pages.compare.init;
    const requestFrame = window.requestAnimationFrame;
    pages.compare.init = function (...args) {
      pages.compare.init = init;
      init(...args);
      // navigate() queues heading focus immediately after page init. Hold
      // that real callback until the baseline capture has been requested.
      window.requestAnimationFrame = callback => {
        window.requestAnimationFrame = requestFrame;
        window.__releaseComparisonFocus = () => requestFrame(callback);
        return 0;
      };
    };
  });
  await h.page.locator('[data-action="compare-with-go"]').click();
  await h.page.waitForFunction(ids => location.hash.startsWith('#/compare?a=' + ids.A + '&b=' + ids.B), IDS);
  await h.page.waitForSelector('#compareContent .compare-results');
  assert.strictEqual((await h.snapshot()).charts.length, 0, 'leaving detail destroys its charts');
  const baseline = (async () => {
    // Results do not imply route focus has run; the heading may be hidden on mobile.
    await h.page.locator('.compare-page h2[tabindex="-1"]').waitFor({ state: 'attached' });
    return h.page.evaluate(() => document.getElementById('app').innerHTML);
  })();
  if (lateFocus) {
    assert.strictEqual(await h.page.locator('.compare-page h2').getAttribute('tabindex'), null,
      'comparison results can render before route focus');
    await h.page.evaluate(() => window.__releaseComparisonFocus());
  }
  const before = await baseline;
  await h.release('A', 30);
  assert.strictEqual(await h.page.locator('#app').innerHTML(), before, 'disposed request cannot change comparison page');
  assert.strictEqual((await h.snapshot()).charts.length, 0);
});

async function trackChartLayout(page) {
  await page.evaluate(() => {
    window.__observerChartLayout = () => {
      const box = element => {
        const rect = element.getBoundingClientRect();
        return { left: rect.left, right: rect.right, top: rect.top, width: rect.width, height: rect.height };
      };
      const grid = document.querySelector('.obs-charts');
      return {
        documentWidth: document.documentElement.scrollWidth,
        grid: box(grid),
        cards: [...grid.children].map(box),
        charts: [...grid.querySelectorAll('canvas')].map(canvas => {
          const chart = Chart.getChart(canvas);
          const parent = canvas.parentElement;
          const style = getComputedStyle(parent);
          return { id: canvas.id, ...box(canvas), connected: canvas.isConnected,
            responsive: chart?.options.responsive, chartWidth: chart?.width,
            parent: box(parent), contentWidth: parent.getBoundingClientRect().width
              - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
              - parseFloat(style.borderLeftWidth) - parseFloat(style.borderRightWidth) };
        }),
      };
    };
  });
}

test('charts-fit-and-resize', async h => {
  await h.open('A');
  await h.release('A', 7);
  await h.current('A', 7);
  assert.strictEqual(await h.page.locator('#obsSnrChart').getAttribute('aria-describedby'), 'obsSnrSummary');
  assert.strictEqual(await h.page.locator('#obsSnrSummary').innerText(), '7 SNR readings');
  const originalViewport = h.page.viewportSize();
  await trackChartLayout(h.page);
  async function checkLayout(width, columns) {
    await h.page.setViewportSize({ width, height: originalViewport.height });
    // Chart.js may need several ResizeObserver deliveries to finish a resize.
    // Wait for real canvas dimensions, without changing the charts ourselves.
    await h.page.waitForFunction(() => {
      const layout = window.__observerChartLayout();
      return layout.charts.length === 4 && layout.charts.every(chart =>
        Math.abs(chart.width - chart.contentWidth) <= 1 && Math.abs(chart.chartWidth - chart.width) <= 1);
    });
    const layout = await h.page.evaluate(() => window.__observerChartLayout());
    assert.ok(layout.documentWidth <= width, 'observer charts must not widen the document at ' + width
      + 'px: got ' + layout.documentWidth + 'px');
    assert.strictEqual(layout.cards.length, 4);
    assert.strictEqual(layout.charts.length, 4);
    assert.strictEqual(layout.cards.filter(card => Math.abs(card.top - layout.cards[0].top) < 1).length,
      columns, 'fluid column count at ' + width + 'px');
    for (const card of layout.cards) {
      assert.ok(card.width > 0 && card.left >= layout.grid.left - 1 && card.right <= layout.grid.right + 1,
        'chart card must fit its grid at ' + width + 'px');
    }
    for (const chart of layout.charts) {
      assert.ok(chart.connected && chart.responsive && chart.width > 0 && chart.height > 0,
        chart.id + ' must remain a live responsive chart');
      assert.ok(chart.left >= chart.parent.left - 1 && chart.right <= chart.parent.right + 1,
        chart.id + ' canvas must fit its parent at ' + width + 'px');
      assert.ok(Math.abs(chart.width - chart.contentWidth) <= 1 && Math.abs(chart.chartWidth - chart.width) <= 1,
        chart.id + ' must resize to its available content width at ' + width + 'px');
    }
  }
  const initialRequests = h.network.filter(url => url.includes('/analytics?')).length;
  for (const [width, columns] of [[320, 1], [375, 1], [390, 1], [760, 1], [900, 2], [1400, 3], [390, 1]]) {
    await checkLayout(width, columns);
  }
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, initialRequests,
    'viewport resizing must not fetch analytics again');
  await h.page.selectOption('#obsDaysSelect', '30');
  await h.release('A', 30);
  await h.current('A', 30);
  await checkLayout(390, 1);
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, initialRequests + 1,
    'time-range reload keeps one analytics request per selection');
  await h.page.locator('a[title="Back to Observers"]').click();
  await h.page.waitForSelector('#obsTable tbody tr[data-value]');
  assert.strictEqual((await h.snapshot()).charts.length, 0, 'leaving the resized detail destroys its charts');
});

test('recent-packet-direction', async h => {
  await h.open('A');
  const packet = { timestamp: new Date().toISOString(), payload_type: 4, hash: 'abcd1234', path_json: '["aabb"]' };
  await h.release('A', 7, 200, { recentPackets: [
    { ...packet, direction: 'tx', snr: 5, rssi: -85 },
    { ...packet, direction: 'rx', snr: 0, rssi: -97 },
  ] });
  const rows = h.page.locator('#obsRecentPackets tbody tr');
  assert.doesNotMatch(await h.page.locator('#obsAnalytics').innerText(), /TX \/ RX/,
    'older responses without direction counts cannot establish the window ratio from recent packets');
  const tx = rows.nth(0).locator('td'), rx = rows.nth(1).locator('td');
  assert.match(await tx.nth(1).innerText(), /\bTX\b/);
  assert.match(await rx.nth(1).innerText(), /\bRX\b/);
  assert.deepStrictEqual((await tx.allTextContents()).slice(3), ['—', '—', '1']);
  assert.deepStrictEqual((await rx.allTextContents()).slice(3), ['0.0', '-97', '1']);
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, 1);
  await Promise.all([
    h.page.waitForRequest(r => new URL(r.url()).pathname === '/api/packets/abcd1234'),
    rows.nth(1).press('Enter'),
  ]);
  assert.strictEqual(new URL(h.page.url()).hash.split('?')[0], '#/packets/abcd1234');
});

test('empty-charts-and-long-metadata-fit', async h => {
  await h.open('A');
  await trackChartLayout(h.page);
  const height = h.page.viewportSize().height;
  const overflow = [];
  const variants = [
    { days: 7, name: 'empty-snr', charts: 3, summary: 'No SNR readings for the reports in this period.', data: {
      timeline: [{ label: 'One packet', count: 1 }], packetTypes: { 5: 1 },
      nodesTimeline: [{ label: 'One node', count: 1 }], snrDistribution: [], recentPackets: [],
    } },
    { days: 3, name: 'empty-datasets', charts: 1, summary: 'No reports in this period.', data: {
      timeline: [], packetTypes: {}, nodesTimeline: [], snrDistribution: [], recentPackets: [],
    } },
    { days: 1, name: 'missing-datasets', charts: 0, summary: 'SNR readings unavailable.', data: { recentPackets: [] } },
  ];
  for (const variant of variants) {
    if (variant.days !== 7) await h.page.selectOption('#obsDaysSelect', String(variant.days));
    await h.release('A', variant.days, 200, variant.data);
    assert.strictEqual((await h.snapshot()).charts.length, variant.charts, variant.name);
    assert.strictEqual(await h.page.locator('#obsSnrChart').getAttribute('aria-hidden'), 'true', variant.name);
    assert.strictEqual(await h.page.locator('#obsSnrSummary').innerText(), variant.summary, variant.name);
    for (const width of [320, 375, 390, 1400, 320]) {
      await h.page.setViewportSize({ width, height });
      await h.page.waitForFunction(() => window.__observerChartLayout().charts.every(chart =>
        chart.chartWidth == null || (Math.abs(chart.width - chart.contentWidth) <= 1
          && Math.abs(chart.chartWidth - chart.width) <= 1)));
      const layout = await h.page.evaluate(() => window.__observerChartLayout());
      assert.strictEqual(layout.charts.length, 4, 'all four canvases remain present without data');
      assert.ok(layout.charts.every(chart => chart.width > 0 && chart.height > 0 && chart.connected));
      const prefix = variant.name + '@' + width + ': ';
      if (layout.documentWidth > width) overflow.push(prefix + 'document=' + layout.documentWidth);
      for (const chart of layout.charts) {
        if (chart.width > chart.contentWidth + 1 || chart.left < chart.parent.left - 1 || chart.right > chart.parent.right + 1) {
          overflow.push(prefix + chart.id);
        }
      }
      const metadataOverflow = await h.page.evaluate(() => {
        const elements = document.querySelectorAll('.obs-info-grid .stat-value, .compare-with-group, .compare-with-group select, .compare-with-group button');
        return [...elements].filter(el => {
          const rect = el.getBoundingClientRect();
          return rect.left < 0 || rect.right > innerWidth || el.scrollWidth > el.clientWidth + 1;
        }).map(el => el.id || el.className);
      });
      overflow.push(...metadataOverflow.map(name => prefix + name));
    }
  }
  assert.match(await h.page.locator('.obs-info-grid').innerText(), /910\.5250244 MHz · SF7 · BW62\.5 · CR5/);
  await h.page.selectOption('#obsCompareWithPicker', IDS.B);
  assert.strictEqual(await h.page.locator('[data-action="compare-with-go"]').isEnabled(), true);
  assert.strictEqual(h.network.filter(url => url.includes('/analytics?')).length, variants.length,
    'resizing empty charts does not add requests');
  assert.deepStrictEqual(overflow, [], 'observer detail overflow: ' + [...new Set(overflow)].join('; '));
  if (ARTIFACTS) await h.page.screenshot({ path: path.join(ARTIFACTS, h.label + '.png'), fullPage: true });
}, { longMetadata: true });

(async () => {
  const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-dev-shm-usage'] });
  let passed = 0, failed = 0;
  try {
    for (const [device, viewport] of Object.entries({ desktop: { width: 1400, height: 900 }, mobile: { width: 390, height: 844 } })) {
      for (const theme of ['light', 'dark']) {
        for (const { name, run, options } of cases) {
          const label = device + '-' + theme + '-' + name;
          const h = await setup(browser, viewport, theme, options);
          h.label = label;
          try {
            await run(h);
            assert.deepStrictEqual(h.errors, [], 'no uncaught browser errors');
            assert.strictEqual(await h.page.getAttribute('html', 'data-theme'), theme);
            if (ARTIFACTS && name === 'rapid-days-200') await h.page.screenshot({ path: path.join(ARTIFACTS, label + '.png'), fullPage: true });
            passed++;
            console.log('PASS ' + label);
          } catch (error) {
            failed++;
            console.error('FAIL ' + label + ': ' + error.message.split('\n')[0]);
            if (ARTIFACTS) await h.page.screenshot({ path: path.join(ARTIFACTS, label + '-failed.png'), fullPage: true });
          } finally { await h.context.close(); }
        }
      }
    }
  } finally { await browser.close(); }
  console.log(`Observer ownership E2E: ${passed} passed, ${failed} failed`);
  process.exitCode = failed ? 1 : 0;
})().catch(error => { console.error(error); process.exitCode = 1; });
