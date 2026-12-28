/**
 * E2E test (#1640): Observer comparison must be a first-class IA citizen.
 *
 * Asserts THREE new entry points to `#/compare`, beyond the pre-existing
 * 🔍 button on the observers page header:
 *
 *   (A) Observers page header — a labeled button reading "Compare observers"
 *       (text + icon, NOT a bare emoji).
 *   (B) Observer-detail page — a "Compare with…" affordance that opens
 *       #/compare?a=<this>&b=<picked> pre-populated.
 *   (D) Multi-select on observers table — checkbox-per-row, enabling a
 *       "Compare selected" button once exactly two observers are checked.
 *
 * Also asserts:
 *   - The compare page renders breadcrumb links back to BOTH observer
 *     detail pages.
 *   - The legacy deep-link `#/compare?a=...&b=...` continues to work.
 *
 * Usage: BASE_URL=http://localhost:13581 node test-issue-1640-compare-discovery-e2e.js
 */
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:3000';

let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  \u2705 ' + name); }
  catch (e) { failed++; console.error('  \u274c ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }
function bookmark(page) { return new URLSearchParams(new URL(page.url()).hash.split('?')[1]); }

async function pickTwoObserverIds(page) {
  await page.goto(BASE + '/#/observers', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#obsTable tbody tr', { timeout: 15000 });
  const ids = await page.$$eval('#obsTable tbody tr[data-value]', rows =>
    rows.slice(0, 2).map(r => decodeURIComponent(
      (r.getAttribute('data-value') || '').replace('#/observers/', '')
    ))
  );
  assert(ids.length === 2, 'need at least 2 observers in fixture, got ' + ids.length);
  return ids;
}

async function run() {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage']
  });
  const ctx = await browser.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(15000);
  page.on('pageerror', e => console.error('  pageerror:', e.message));

  console.log('\nRunning #1640 compare-discovery E2E tests against ' + BASE + '\n');

  const [idA, idB] = await pickTwoObserverIds(page);

  // ── Entry point A: labeled "Compare observers" on observers page ──
  await step('(A) Observers page header has labeled "Compare observers" button', async () => {
    await page.goto(BASE + '/#/observers', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#obsTable tbody tr', { timeout: 15000 });
    const btn = await page.$('[data-action="compare-observers"]');
    assert(btn, 'expected element with data-action="compare-observers" in observers page header');
    const text = (await btn.textContent() || '').trim();
    assert(/compare/i.test(text),
      'compare button must have visible text mentioning "Compare", got "' + text + '"');
  });

  await step('(A) Clicking "Compare observers" navigates to #/compare', async () => {
    await page.goto(BASE + '/#/observers', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-action="compare-observers"]', { timeout: 10000 });
    await page.click('[data-action="compare-observers"]');
    await page.waitForFunction(() => location.hash.startsWith('#/compare'), null, { timeout: 5000 });
    assert(/^#\/compare/.test(await page.evaluate(() => location.hash)),
      'expected hash to become #/compare');
  });

  // ── Entry point B: observer-detail "Compare with…" picker ──
  await step('(B) Observer detail page exposes a "Compare with…" affordance', async () => {
    await page.goto(BASE + '/#/observers/' + idA, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#obsTitle', { timeout: 15000 });
    // Give detail page a moment to finish rendering.
    await page.waitForSelector('[data-action="compare-with-picker"]', { timeout: 10000 });
    const picker = await page.$('[data-action="compare-with-picker"]');
    assert(picker, 'expected [data-action="compare-with-picker"] (select) on observer-detail');
    const options = await picker.$$('option');
    assert(options.length >= 2, 'compare-with picker should be populated with other observers');
  });

  await step('(B) Picking another observer + Compare navigates to #/compare?a=<idA>&b=<other>', async () => {
    await page.goto(BASE + '/#/observers/' + idA, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-action="compare-with-picker"]', { timeout: 10000 });
    await page.selectOption('[data-action="compare-with-picker"]', idB);
    await page.click('[data-action="compare-with-go"]');
    await page.waitForFunction((idA) =>
      location.hash.indexOf('#/compare') === 0 &&
      location.hash.indexOf('a=' + idA) >= 0, idA, { timeout: 5000 });
    const h = await page.evaluate(() => location.hash);
    assert(h.indexOf('b=' + idB) >= 0, 'expected deep-link to carry b=<picked>, got: ' + h);
  });

  for (const width of [1440, 880]) {
    await step('Comparison cells stay separate from observer row activation at ' + width + 'px (#2759)', async () => {
      const list = await browser.newPage({ viewport: { width, height: 900 } });
      try {
        await list.goto(BASE + '/#/compare');
        await list.evaluate(() => {
          const policy = document.createElement('meta');
          policy.httpEquiv = 'Content-Security-Policy';
          policy.content = "script-src-attr 'none'";
          document.head.appendChild(policy);
        });
        await pickTwoObserverIds(list);
        const row = list.locator('#obsTable tbody tr[data-value]').first();
        const boxes = list.locator('#obsTable tbody input[data-compare-select]');
        const onList = async () => new URL(list.url()).hash === '#/observers' && await list.locator('.slide-over-panel').isHidden();

        await boxes.first().press('Space');
        assert(await onList() && await row.locator('input:checked').count() === 1,
          'Space must check the first observer without opening its detail or preview');
        await boxes.first().press('Enter');
        assert(await onList() && await boxes.first().isChecked(),
          'Enter on a checked observer must preserve the selection and stay on the list');
        await boxes.nth(1).click();
        assert(await onList() && await list.locator('[data-action="compare-selected"]').isEnabled(),
          'selecting a second observer must enable Compare selected');
        await row.locator('td.col-compare-select').click({ position: { x: 3, y: 3 } });
        assert(await onList() && await list.locator('#obsTable input:checked').count() === 2,
          'clicking beside a checkbox must keep the list and both selections');

        const detail = await row.getAttribute('data-value');
        await row.press('Space');
        if (width === 880) {
          const preview = list.locator('.slide-over-panel');
          await preview.waitFor();
          assert(new URL(list.url()).hash === '#/observers' && await preview.locator('a.btn-primary').getAttribute('href') === detail,
            'Space on a narrow row must preview that observer over the list');
          await list.keyboard.press('Escape');
          await preview.waitFor({ state: 'hidden' });
        } else {
          assert(new URL(list.url()).hash === detail, 'Space on a desktop row must open its detail');
          await pickTwoObserverIds(list);
        }
        await row.locator('[data-testid="obs-cell-name"]').click();
        assert(new URL(list.url()).hash === detail, 'clicking the observer name must still open its detail');
      } finally {
        await list.close();
      }
    });
  }

  // ── Entry point D: multi-select on observers table ──
  await step('(D) Observers table renders one checkbox per row + "Compare selected" button', async () => {
    await page.goto(BASE + '/#/observers', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#obsTable tbody tr', { timeout: 15000 });
    const boxes = await page.$$('#obsTable tbody input[type="checkbox"][data-compare-select]');
    assert(boxes.length >= 2,
      'expected per-row checkboxes ([data-compare-select]); got ' + boxes.length);
    const btn = await page.$('[data-action="compare-selected"]');
    assert(btn, 'expected [data-action="compare-selected"] button');
    const disabled = await btn.evaluate(el => el.disabled || el.getAttribute('aria-disabled') === 'true');
    assert(disabled, '"Compare selected" must be disabled when 0 rows are selected');
  });

  await step('(D) Selecting exactly two rows enables "Compare selected" and navigates correctly', async () => {
    await page.goto(BASE + '/#/observers', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#obsTable tbody tr', { timeout: 15000 });
    const boxes = await page.$$('#obsTable tbody input[type="checkbox"][data-compare-select]');
    await boxes[0].check();
    await boxes[1].check();
    const btn = await page.$('[data-action="compare-selected"]');
    const stillDisabled = await btn.evaluate(el => el.disabled || el.getAttribute('aria-disabled') === 'true');
    assert(!stillDisabled, '"Compare selected" must be enabled when exactly 2 rows are checked');
    await btn.click();
    await page.waitForFunction(() => location.hash.indexOf('#/compare?') === 0, null, { timeout: 5000 });
    const h = await page.evaluate(() => location.hash);
    assert(/a=[^&]+&b=[^&]+/.test(h),
      'expected hash to carry both ?a=&b= deep-link params, got: ' + h);
  });

  await step('(D) Selecting a third row disables "Compare selected" again', async () => {
    await page.goto(BASE + '/#/observers', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#obsTable tbody tr', { timeout: 15000 });
    const boxes = await page.$$('#obsTable tbody input[type="checkbox"][data-compare-select]');
    if (boxes.length < 3) return; // fixture might only have 2; skip silently
    await boxes[0].check();
    await boxes[1].check();
    await boxes[2].check();
    const btn = await page.$('[data-action="compare-selected"]');
    const disabled = await btn.evaluate(el => el.disabled || el.getAttribute('aria-disabled') === 'true');
    assert(disabled, '"Compare selected" must re-disable when count !== 2');
  });

  // ── Compare page breadcrumbs to both observer detail pages ──
  await step('Compare page renders breadcrumb links back to both observer detail pages', async () => {
    await page.goto(BASE + '/#/compare?a=' + idA + '&b=' + idB, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.compare-page', { timeout: 15000 });
    await page.waitForSelector('[data-role="compare-breadcrumbs"]', { timeout: 10000 });
    const linkA = await page.$('[data-role="compare-breadcrumbs"] a[href="#/observers/' + idA + '"]');
    const linkB = await page.$('[data-role="compare-breadcrumbs"] a[href="#/observers/' + idB + '"]');
    assert(linkA, 'expected breadcrumb anchor → #/observers/<idA>');
    assert(linkB, 'expected breadcrumb anchor → #/observers/<idB>');
  });

  // ── Legacy deep-link regression guard ──
  await step('Legacy deep-link #/compare?a=...&b=... still pre-populates both selects', async () => {
    await page.goto(BASE + '/#/compare?a=' + idA + '&b=' + idB, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#compareObsA', { timeout: 15000 });
    const valA = await page.$eval('#compareObsA', el => el.value);
    const valB = await page.$eval('#compareObsB', el => el.value);
    assert(valA === idA, 'compareObsA should be pre-selected to a=, got ' + valA);
    assert(valB === idB, 'compareObsB should be pre-selected to b=, got ' + valB);
  });

  await step('Comparison excludes TX-only evidence but keeps shared receptions (#667)', async () => {
    const comparisonPage = await ctx.newPage();
    const requests = [];
    // Both API rows may display a different observer's representative direction.
    const txOnlyA = { hash: 'a-tx-b-rx', direction: 'rx', observer_id: idB, payload_type: 4, route_type: 1 };
    const sharedRx = { hash: 'shared-rx', direction: 'tx', observer_id: idB, payload_type: 4, route_type: 1 };
    await comparisonPage.route('**/api/packets?**', async route => {
      const query = new URL(route.request().url()).searchParams;
      if (![idA, idB].includes(query.get('observer'))) return route.continue();
      requests.push(query);
      const packets = query.get('observer') === idA && query.get('excludeTx') === 'true'
        ? [sharedRx] : [txOnlyA, sharedRx];
      await route.fulfill({ json: { packets, total: packets.length, limit: 10000, offset: 0 } });
    });
    try {
      await comparisonPage.goto(BASE + '/#/compare?a=' + encodeURIComponent(idA) + '&b=' + encodeURIComponent(idB), { waitUntil: 'domcontentloaded' });
      await comparisonPage.waitForSelector('.compare-summary-text');
      const summary = await comparisonPage.locator('.compare-summary-text').innerText();
      assert(/saw 1 unique packets and .* saw 2 unique packets/.test(summary), 'expected reception totals 1 and 2, got: ' + summary);
      assert(/1 \(50\.0%\) were seen by both observers/.test(summary), 'TX-only evidence must not count as a shared reception: ' + summary);
      assert(!/Perfect overlap/.test(summary), 'TX-only evidence must not produce perfect overlap');
      assert(requests.length === 2 && requests.every(q => q.get('excludeTx') === 'true'), 'comparison must use exactly two receive-only bulk requests');
    } finally {
      await comparisonPage.close();
    }
  });

  for (const invalidB of ['', idA]) {
    await step((invalidB ? 'Duplicating' : 'Clearing') + ' a pending pair clears obsolete results and updates its bookmark', async () => {
      const pair = await ctx.newPage();
      let release;
      const paused = new Promise(resolve => { release = resolve; });
      const isFor = (request, id) => {
        const url = new URL(request.url());
        return url.pathname === '/api/packets' && url.searchParams.get('observer') === id;
      };
      await pair.route('**/api/packets?**', async route => {
        if (![idA, idB].some(id => isFor(route.request(), id))) return route.continue();
        await paused;
        return route.fulfill({ json: { packets: [] } });
      });
      try {
        await Promise.all([
          pair.waitForRequest(r => isFor(r, idA)), pair.waitForRequest(r => isFor(r, idB)),
          pair.goto(BASE + '/#/compare?a=' + idA + '&b=' + idB + '&theme=dark', { waitUntil: 'domcontentloaded' })
        ]);
        const picker = pair.locator('#compareObsB');
        const content = pair.locator('#compareContent');
        await picker.selectOption(invalidB);
        const pendingText = await content.innerText();
        release();
        await pair.waitForLoadState('networkidle');
        assert(/(?:choose|select).*observers?/i.test(pendingText), 'expected an idle prompt while requests are pending, got: ' + pendingText);
        assert(await content.innerText() === pendingText, 'late packets replaced the idle prompt');
        const params = bookmark(pair);
        assert(params.get('a') === idA && params.get('b') === (invalidB || null) && params.get('theme') === 'dark',
          'bookmark must restore the current selections and shared theme, got: ' + params);

        await picker.selectOption(idB);
        await pair.locator('.compare-summary-text').waitFor();
        await picker.selectOption(invalidB);
        assert(await content.innerText() === pendingText, 'invalidating a completed pair must also clear its results');
      } finally {
        release();
        await pair.close();
      }
    });
  }

  await step('Pin a reference, compare every peer and keep explicit pair links (#671)', async () => {
    const fleet = await ctx.newPage();
    const requests = [];
    const packets = [];
    const roster = [{ id: 'ref', name: 'Reference' }, { id: 'peer', name: 'Peer' }, { id: 'quiet', name: 'Quiet' }];
    await fleet.route('**/api/observers', route => route.fulfill({ json: { observers: roster } }));
    await fleet.route('**/api/packets?**', route => {
      const q = new URL(route.request().url()).searchParams;
      if (q.has('observer')) packets.push(q.get('observer'));
      return route.fulfill({ json: { packets: [] } });
    });
    await fleet.route('**/api/analytics/observer-comparison?**', route => {
      const ref = new URL(route.request().url()).searchParams.get('ref');
      requests.push(ref);
      return route.fulfill({ json: ref === 'ref' ? { referenceTotal: 5, peers: [
        { id: 'peer', name: 'Peer', total: 6, shared: 4, snrDelta: 1, snrPairs: 2 },
        { id: 'quiet', name: 'Quiet', total: 0, shared: 0, snrDelta: null, snrPairs: 0 }
      ] } : { referenceTotal: 0, peers: [
        { id: 'ref', name: 'Reference', total: 5, shared: 0, snrDelta: null, snrPairs: 0 }
      ] } });
    });
    const rows = fleet.getByRole('table', { name: 'Reference comparison' }).locator('tbody tr');
    try {
      await fleet.goto(BASE + '/#/compare');
      await fleet.waitForSelector('#compareObsA');
      const enter = fleet.getByRole('link', { name: 'Reference comparison', exact: true });
      assert(await enter.count() === 1, 'Compare must offer a keyboard-accessible reference comparison');
      await enter.focus();
      await enter.press('Enter');
      const picker = fleet.getByLabel('Reference observer', { exact: true });
      await picker.selectOption('ref');
      await rows.first().waitFor();
      assert(bookmark(fleet).get('ref') === 'ref', 'missing shareable reference');
      const cells = i => rows.nth(i).locator('td').allTextContents();
      assert(JSON.stringify(await cells(0)) === JSON.stringify(['Peer','6','4','80.0%','66.7%','+1.0 dB','2']), 'peer overlaps or paired SNR are incorrect');
      assert(JSON.stringify(await cells(1)) === JSON.stringify(['Quiet','0','0','0.0%','—','—','0']), 'quiet observer or missing denominator/SNR handled incorrectly');
      assert(requests.join() === 'ref' && !packets.length, 'fleet must use a single aggregate request');

      await fleet.goto(BASE + '/#/compare?a=peer&b=ref');
      await fleet.waitForSelector('.compare-summary-text');
      assert((await fleet.inputValue('#compareObsA')) === 'peer' && (await fleet.inputValue('#compareObsB')) === 'ref', 'saved pin must preserve explicit pair links');
      await fleet.getByRole('link', { name: 'Reference comparison', exact: true }).click();
      await rows.first().waitFor();
      assert((await picker.inputValue()) === 'ref', 'returning to fleet must restore the pinned reference');
      await fleet.goto(BASE + '/#/compare?ref=quiet');
      await rows.first().waitFor();
      assert((await picker.inputValue()) === 'quiet' && (await cells(0))[3] === '—', 'an explicit empty reference must override a saved pin and keep its zero denominator undefined');
    } finally {
      await fleet.close();
    }
  });

  const regional = await browser.newPage();
  const ids = ['1', '2'].map(suffix => 'a'.repeat(63) + suffix);
  const stations = ids.map(id => ({ id, name: 'Station', iata: 'BBB' }));
  const roster = [{ id: 'ref', name: 'Reference', iata: 'AAA' }, ...stations, { id: 'quiet', name: 'Quiet', iata: 'BBB' }];
  const peers = [
    { ...stations[0], total: 3, shared: 2, snrPairs: 2, snrDelta: 0 },
    { ...stations[1], total: 1, shared: 1, snrPairs: 1, snrDelta: -3 },
    { id: 'quiet', name: 'Quiet', total: 0, shared: 0, snrPairs: 0, snrDelta: null }
  ];
  const requests = [];
  let rejectNext = 0;
  await regional.route('**/api/observers', r => r.fulfill({ json: { observers: roster } }));
  await regional.route('**/api/config/regions', r => r.fulfill({ json: { AAA: 'Reference only', BBB: 'Other receivers' } }));
  await regional.route('**/api/analytics/observer-comparison?**', route => {
    const params = new URL(route.request().url()).searchParams;
    requests.push(params);
    if (rejectNext) {
      const status = rejectNext;
      rejectNext = 0;
      return route.fulfill({ status, headers: status === 429 ? { 'Retry-After': '60' } : {},
        json: { error: status === 429 ? 'other reference comparisons are running' : 'Observer not found' } });
    }
    return route.fulfill({ json: { referenceTotal: 5, peers: params.get('region') === 'AAA' ? [] : peers } });
  });
  const table = regional.getByRole('table', { name: 'Reference comparison' });
  const reference = regional.getByLabel('Reference observer', { exact: true });
  try {
    await step('Fleet choices and measurements distinguish observers sharing a name and region', async () => {
      await regional.goto(BASE + '/#/compare?ref=ref&region=All');
      await table.waitFor();
      const rows = await table.locator('tbody tr').evaluateAll(trs => trs.map(tr => Array.from(tr.cells, td => td.textContent)));
      assert(rows[0][5] === '0.0 dB' && rows[1][5] === '-3.0 dB' && rows[2][5] === '—', 'zero, negative and missing SNR must remain distinct');
      const options = await reference.locator('option').evaluateAll(opts => Object.fromEntries(opts.map(o => [o.value, o.text])));
      for (const [i, id] of ids.entries()) {
        const suffix = id.slice(-1);
        assert([options[id], rows[i][0]].every(label => label.includes('Station') && label.includes(suffix) && !label.includes(ids[1 - i].slice(-1))),
          'each same-name picker option and result row must identify its receiver, got ' + options[id] + ' and ' + rows[i][0]);
      }
    });

    await step('A region with no peers keeps the reference total, bookmark and shared display settings on reload', async () => {
      await regional.goto(BASE + '/#/compare?ref=ref&region=All&theme=dark&embed=1');
      await table.waitFor();
      const region = regional.getByRole('checkbox', { name: 'Reference only' });
      const empty = regional.locator('#compareContent [role="status"]').filter({ hasText: 'No other observers in the selected regions' });
      await region.click();
      await empty.waitFor();
      const checkEmpty = async () => {
        const q = requests[requests.length - 1];
        assert(q.get('ref') === 'ref' && q.get('region') === 'AAA', 'wrong aggregate request: ' + q);
        assert(await reference.inputValue() === 'ref' && await region.getAttribute('aria-checked') === 'true', 'reference and region must match the bookmark');
        assert((await empty.innerText()).includes('Reference received 5 distinct transmissions') && await table.isHidden(), 'empty region must show the reference total and hide the table');
      };
      await checkEmpty();
      assert(bookmark(regional).get('region') === 'AAA', 'chosen region must be in the bookmark');
      // A shared link must work even when the recipient has no saved region or pin.
      await regional.evaluate(() => localStorage.clear());
      const beforeReload = requests.length;
      await regional.reload({ waitUntil: 'domcontentloaded' });
      await empty.waitFor();
      await checkEmpty();
      assert(requests.length === beforeReload + 1, 'reloading the bookmark must issue one regional comparison');
      const hasDisplaySettings = () => bookmark(regional).get('theme') === 'dark' && bookmark(regional).get('embed') === '1';
      assert(hasDisplaySettings() && await regional.locator('html').getAttribute('data-theme') === 'dark',
        'reloaded comparison lost its shareable display settings: ' + regional.url());
      await regional.getByRole('link', { name: 'Pairwise comparison' }).click();
      await regional.locator('#compareObsA').waitFor();
      assert(hasDisplaySettings() && !bookmark(regional).has('ref'), 'switching to pairwise must preserve shared settings and clear the reference');
      await regional.getByRole('link', { name: 'Reference comparison' }).click();
      await reference.waitFor();
      assert(hasDisplaySettings(), 'switching back to the fleet must preserve shared settings');
    });

    await regional.clock.install();
    const status = regional.locator('#compareContent [role="status"]');
    const retry = regional.getByRole('button', { name: /retry|try again/i });
    async function expectBusy() {
      await status.filter({ hasText: /busy|running|429/i }).waitFor();
      assert(/busy|running/i.test(await status.innerText()) && await retry.isVisible(),
        'expected a busy status and a retry button, got: ' + await status.innerText());
    }

    await step('Retry a busy comparison against the fixture server with the same pin and region', async () => {
      const real = await browser.newPage();
      try {
        const { observers } = await (await real.request.get(BASE + '/api/observers')).json();
        const peer = observers.find(o => o.id !== idA && o.iata && o.iata.trim());
        const region = peer ? peer.iata.trim().toUpperCase() : 'All';
        const endpoint = '**/api/analytics/observer-comparison?**';
        const attempts = [];
        real.on('request', r => {
          if (new URL(r.url()).pathname === '/api/analytics/observer-comparison') attempts.push(r.url());
        });
        await real.clock.install();
        // Only the initial 429 is injected. The retry uses the real fixture roster and aggregate.
        await real.route(endpoint, r => r.fulfill({ status: 429, headers: { 'Retry-After': '60' },
          json: { error: 'analytics readers busy' } }), { times: 1 });
        await real.goto(BASE + '/#/compare?ref=' + encodeURIComponent(idA) + '&region=' + encodeURIComponent(region) + '&theme=dark');
        const button = real.getByRole('button', { name: /retry|try again/i });
        await button.waitFor();
        const pinned = real.url();
        await real.clock.fastForward(30000);
        assert(await button.isDisabled(), 'retry must stay disabled during the advertised wait');
        await real.clock.fastForward(31000);
        assert(await button.isEnabled() && attempts.length === 1, 'retry must become available without polling');
        const [response] = await Promise.all([real.waitForResponse(endpoint), button.press('Enter')]);
        assert(response.status() === 200, 'fixture retry returned HTTP ' + response.status());
        const aggregate = await response.json();
        const rows = real.getByRole('table', { name: 'Reference comparison' }).locator('tbody tr');
        await rows.first().waitFor();
        const query = new URL(response.url()).searchParams;
        assert(attempts.length === 2 && attempts[0] === attempts[1] && query.get('ref') === idA &&
          (query.get('region') || 'All') === region, 'retry changed the pin or region: ' + attempts);
        assert(await rows.count() === aggregate.peers.length && await real.getByLabel('Reference observer', { exact: true }).inputValue() === idA &&
          real.url() === pinned && bookmark(real).get('theme') === 'dark' && await button.isHidden(), 'retry did not restore the comparison');
        const total = aggregate.referenceTotal.toLocaleString('en-US');
        assert((await real.locator('#compareContent [role="status"]').innerText()).includes('received ' + total + ' distinct transmissions'),
          'rendered reference total differs from the fixture response');
      } finally {
        await real.close();
      }
    });

    for (const change of ['pin', 'region', 'mode', 'page']) {
      await step('Discard the busy comparison retry after changing ' + change, async () => {
        const before = requests.length;
        rejectNext = 429;
        await regional.goto(BASE + '/#/compare?ref=ref&region=BBB');
        await expectBusy();
        if (change === 'pin') {
          rejectNext = 404;
          await reference.selectOption('quiet');
          await status.filter({ hasText: /Error loading receiver comparison.*404/ }).waitFor();
        } else if (change === 'region') {
          await regional.clock.fastForward(30000);
          rejectNext = 429;
          await regional.getByRole('checkbox', { name: 'Other receivers' }).click();
          await expectBusy();
          await regional.clock.fastForward(31000);
          assert(await retry.isDisabled(), 'the old deadline must not enable retry for the new region');
          await regional.clock.fastForward(30000);
          assert(await retry.isEnabled() && requests.length === before + 2, 'the new region must get its own retry');
          return;
        } else {
          const pairwise = change === 'mode';
          await regional.getByRole('link', { name: pairwise ? 'Pairwise comparison' : 'Back', exact: true }).click();
          await regional.locator(pairwise ? '#compareObsA' : '#obsTable').waitFor();
        }
        await regional.clock.fastForward(61000);
        const expected = change === 'pin' ? 2 : 1;
        assert(await retry.isHidden() && requests.length === before + expected,
          'old retry reappeared or issued an extra comparison after changing ' + change);
      });
    }
  } finally {
    await regional.close();
  }

  await browser.close();
  console.log('\n' + passed + ' passed, ' + failed + ' failed');
  if (failed) process.exit(1);
}

run().catch(e => { console.error(e); process.exit(1); });
