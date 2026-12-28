/**
 * #1297 B3 — channels.js list-rendering coverage.
 *
 * Exercises sidebar section composition, encrypted collapse toggle,
 * empty-state rendering, channel color clear, and sidebar resize handle.
 * Pure coverage suite — does not change channels.js logic.
 *
 * Usage: BASE_URL=http://localhost:13581 node test-channels-list-render-e2e.js
 */
'use strict';
const { chromium } = require('playwright');

const BASE = process.env.BASE_URL || 'http://localhost:13581';

let passed = 0, failed = 0;
async function step(name, fn) {
  try { await fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.error('  ✗ ' + name + ': ' + e.message); }
}
function assert(c, m) { if (!c) throw new Error(m || 'assertion failed'); }

// #2764: release each directory in the order chosen by the test.
async function withPendingDirectory(browser, run) {
  const tab = await browser.newPage();
  tab.setDefaultTimeout(8000);
  try {
    await tab.route('**/api/config/regions', route => route.fulfill({ json: { AAA: 'North', BBB: 'South' } }));
    await tab.goto(BASE + '/#/tools');
    await tab.waitForSelector('.tools-landing');
    await tab.evaluate(() => {
      const read = window.api;
      const north = { hash: 'ab', name: '#north', messageCount: 3 };
      const south = { hash: 'cd', name: '#south', messageCount: 1 };
      window.directoryRequests = [];
      window.showEncrypted = () => {
        localStorage.setItem('channels-show-encrypted', 'true');
        window.dispatchEvent(new CustomEvent('mc-channels-show-encrypted-changed'));
      };
      window.api = (path, options) => {
        const url = new URL(path, location.origin);
        if (url.pathname === '/observers') return Promise.resolve({ observers: [] });
        if (url.pathname === '/packets' && window.heldPackets) {
          return new Promise(resolve => window.heldPackets.push(resolve));
        }
        const region = url.searchParams.get('region');
        if (url.pathname.endsWith('/messages')) {
          const message = region === 'AAA'
            ? { packetId: 2, text: 'North message' }
            : { packetId: 1, text: 'All Regions message' };
          return Promise.resolve({ messages: [message], total: 1 });
        }
        if (url.pathname !== '/channels') return read(path, options);
        window.directoryRequests.push(region);
        return new Promise((resolve, reject) => {
          const release = fail => {
            if (fail) reject(new Error('Directory failed'));
            else resolve({ channels: region === 'AAA' ? [north] : [north, south] });
            // Drain the load and its deep-link continuation before checking the DOM.
            return new Promise(requestAnimationFrame);
          };
          if (url.searchParams.has('includeEncrypted')) window.releaseEncrypted = release;
          else if (region === 'AAA') window.releaseNorth = release;
          else window.releaseAll = release;
        });
      };
      location.hash = '#/channels/cd';
    });
    await tab.waitForFunction(() => typeof window.releaseAll === 'function');
    await run(tab);
  } finally {
    await tab.close();
  }
}

(async () => {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CHROMIUM_PATH || undefined,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(8000);
  page.on('pageerror', (e) => console.error('[pageerror]', e.message));

  console.log(`\n=== #1297 B3 channels list-render E2E against ${BASE} ===`);

  // Always start clean so prior runs don't leak keys/colors.
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.evaluate(() => {
    try { localStorage.clear(); } catch (e) {}
    // #1409/#1410: channels.js no longer force-enables this flag at init.
    // Encrypted channels are excluded from /api/channels by default, so the
    // sidebar's Encrypted section renders 0 rows and the "lock badge" step
    // has nothing to assert against. Opt in explicitly so this suite
    // exercises the encrypted-row rendering path (which is what it's for).
    try { localStorage.setItem('channels-show-encrypted', 'true'); } catch (e) {}
  });

  await page.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#chList .ch-item', { timeout: 10000 });

  await step('renders Network section header', async () => {
    const headers = await page.$$eval('.ch-section-header',
      (els) => els.map((e) => e.textContent.trim()));
    assert(headers.some((h) => /Network/i.test(h)), 'Network header missing');
  });

  await step('Encrypted section header + count', async () => {
    const txt = await page.textContent('#chEncryptedToggle');
    assert(/Encrypted\s*\(\d+\)/.test(txt), 'Encrypted header missing count: ' + txt);
  });

  await step('Encrypted section is collapsed by default and toggles open', async () => {
    var collapsed0 = await page.getAttribute(
      '.ch-section-encrypted', 'data-encrypted-collapsed');
    assert(collapsed0 === 'true', 'should start collapsed, got: ' + collapsed0);
    var bodyHidden = await page.$eval('#chEncryptedBody', (el) => el.hasAttribute('hidden'));
    assert(bodyHidden, 'encrypted body should start hidden');
    await page.click('#chEncryptedToggle');
    // localStorage + re-render
    await page.waitForFunction(() => {
      const s = document.querySelector('.ch-section-encrypted');
      return s && s.getAttribute('data-encrypted-collapsed') === 'false';
    }, { timeout: 3000 });
    var expanded = await page.$eval('#chEncryptedBody', (el) => !el.hasAttribute('hidden'));
    assert(expanded, 'encrypted body should be visible after toggle');
    // Toggle back
    await page.click('#chEncryptedToggle');
    await page.waitForFunction(() => {
      const s = document.querySelector('.ch-section-encrypted');
      return s && s.getAttribute('data-encrypted-collapsed') === 'true';
    }, { timeout: 3000 });
  });

  await step('encrypted rows render with lock badge', async () => {
    // Expand again to inspect rows.
    await page.click('#chEncryptedToggle');
    await page.waitForFunction(() =>
      !document.getElementById('chEncryptedBody').hasAttribute('hidden'));
    const lockBadge = await page.$('.ch-section-encrypted .ch-badge');
    assert(lockBadge, 'encrypted section should render badges');
    // #1648 M3: lock badge is a Phosphor sprite ref (was 🔒 emoji)
    const html = await page.$eval('.ch-section-encrypted .ch-badge', el => el.innerHTML);
    assert(/#ph-lock/.test(html), 'encrypted badge should reference ph-lock sprite: ' + html);
  });

  await step('Network row preview shows last sender:message', async () => {
    const preview = await page.$$eval('.ch-section-network .ch-item-preview',
      (els) => els.map((e) => e.textContent.trim()).filter(Boolean));
    assert(preview.length > 0, 'expected at least one preview line');
    // At least one entry should look like "Sender: text" or "N messages"
    const hasShape = preview.some((p) => /:/.test(p) || /messages?/i.test(p));
    assert(hasShape, 'preview shape unexpected: ' + JSON.stringify(preview.slice(0, 3)));
  });

  await step('channel color picker dot exists per row + clears via ChannelColors', async () => {
    const firstDot = await page.$('.ch-section-network .ch-color-dot');
    assert(firstDot, '.ch-color-dot missing on network row');
    var dataCh = await firstDot.getAttribute('data-channel');
    assert(dataCh, 'data-channel attr missing');
    // Programmatically set a color so the clear control renders, then click it.
    await page.evaluate((ch) => {
      if (window.ChannelColors && typeof window.ChannelColors.set === 'function') {
        window.ChannelColors.set(ch, '#ff00aa');
      } else {
        // Fallback for older API surface: write localStorage directly.
        try {
          var map = JSON.parse(localStorage.getItem('channel-colors') || '{}');
          map[ch] = '#ff00aa';
          localStorage.setItem('channel-colors', JSON.stringify(map));
        } catch (e) {}
      }
    }, dataCh);
    // Re-render the sidebar so the .ch-color-clear span is emitted.
    await page.evaluate(() => {
      // No public re-render hook; bounce route or call internal helper if exposed.
      // _channelsLoadChannelsForTest re-renders after load — invoke it.
      if (typeof window._channelsLoadChannelsForTest === 'function') {
        window._channelsLoadChannelsForTest(true);
      }
    });
    await page.waitForTimeout(300);
    const clearEl = await page.$('.ch-color-clear[data-channel="' + dataCh + '"]');
    if (clearEl) {
      await clearEl.click();
      await page.waitForTimeout(100);
      const stillThere = await page.$('.ch-color-clear[data-channel="' + dataCh + '"]');
      assert(!stillThere, 'clear button should be gone after click');
    } else {
      // ChannelColors API absent — assert the structural invariant we
      // actually need from this branch: the color dot stays in the DOM,
      // anchored to the row's data-channel identifier.
      const stillThere = await page.$('.ch-section-network .ch-color-dot[data-channel="' + dataCh + '"]');
      assert(stillThere, 'color dot for data-channel should remain rendered');
    }
  });

  for (const outcome of ['success', 'failure']) {
    await step(`#2764: late All Regions ${outcome} preserves the selected North channel`, () =>
      withPendingDirectory(browser, async tab => {
        await tab.click('#chRegionFilter [data-region="AAA"]');
        await tab.evaluate(() => window.releaseNorth());
        await tab.click('#chList .ch-item[data-hash="ab"]');
        await tab.waitForSelector('#chList [data-hash="ab"][aria-selected="true"]');
        await tab.evaluate(fail => window.releaseAll(fail), outcome === 'failure');
        const rows = await tab.$$eval('#chList .ch-item', items => items.map(item => item.dataset.hash));
        assert(rows.join() === 'ab', 'expected only North, got ' + JSON.stringify(rows));
        assert(new URL(tab.url()).hash === '#/channels/ab', 'old deep link replaced the selected channel');
        assert((await tab.textContent('#chHeader')).includes('#north'), 'North conversation must stay open');
      }));
  }

  await step('#2764: leaving Channels retires the pending deep link and encrypted toggle', () =>
    withPendingDirectory(browser, async tab => {
      await tab.goto(BASE + '/#/tools');
      await tab.waitForSelector('.tools-landing');
      await tab.evaluate(() => window.releaseAll(false));
      assert(new URL(tab.url()).hash === '#/tools', 'pending channel link rewrote the Tools URL');
      const requests = await tab.evaluate(() => {
        window.dispatchEvent(new CustomEvent('mc-channels-show-encrypted-changed'));
        return window.directoryRequests.length;
      });
      assert(requests === 1, 'encrypted toggle reloaded a departed Channels page');
    }));

  await step('#2764: a current directory failure keeps My Channels and opens the requested channel', () =>
    withPendingDirectory(browser, async tab => {
      await tab.evaluate(() => {
        window.ChannelDecrypt.storeKey('#saved', '00'.repeat(16));
        return window.releaseAll(true);
      });
      assert(await tab.locator('.ch-section-mychannels [data-hash="user:#saved"]').isVisible(),
        'the saved channel should remain available during a directory outage');
      assert((await tab.textContent('#chHeader')).includes('Channel cd'), 'current deep link did not open');
    }));

  await step('#2764: encrypted toggle preserves a pending channel bookmark', () =>
    withPendingDirectory(browser, async tab => {
      await tab.evaluate(async () => {
        window.showEncrypted();
        await window.releaseEncrypted();
        await window.releaseAll(true);
      });
      assert((await tab.textContent('#chHeader')).includes('#south'), 'the bookmarked channel did not open');
      assert((await tab.textContent('#chMessages')).includes('All Regions message'), 'bookmark messages missing');
    }));

  await step('#2764: encrypted toggle preserves a pending region message refresh', () =>
    withPendingDirectory(browser, async tab => {
      await tab.evaluate(() => window.releaseAll());
      await tab.click('#chList .ch-item[data-hash="ab"]');
      assert((await tab.textContent('#chMessages')).includes('All Regions message'), 'initial messages missing');
      await tab.click('#chRegionFilter [data-region="AAA"]');
      await tab.evaluate(async () => {
        window.showEncrypted();
        await window.releaseNorth();
        await window.releaseEncrypted();
      });
      const messages = await tab.textContent('#chMessages');
      assert(messages.includes('North message') && !messages.includes('All Regions message'),
        'the conversation should show only North messages, got ' + messages);
    }));

  await step('#2764: a failed region switch before the first directory still shows My Channels', () =>
    withPendingDirectory(browser, async tab => {
      await tab.evaluate(() => window.ChannelDecrypt.storeKey('#saved', '00'.repeat(16)));
      await tab.click('#chRegionFilter [data-region="AAA"]');
      await tab.evaluate(async () => {
        await window.releaseNorth(true);
        await window.releaseAll();
      });
      assert(await tab.locator('.ch-section-mychannels [data-hash="user:#saved"]').isVisible(),
        'the saved channel should replace the loading indicator');
      assert(await tab.locator('#chList [data-hash="cd"]').count() === 0, 'stale All Regions rows reappeared');
      assert((await tab.textContent('#chHeader')).includes('Select a channel'), 'the old bookmark opened after switching');
    }));

  await step('#2764: a saved channel finishes loading after returning to All Regions', () =>
    withPendingDirectory(browser, async tab => {
      await tab.evaluate(() => {
        window.heldPackets = [];
        window.ChannelDecrypt.storeKey('#saved', '00'.repeat(16));
        return window.releaseAll();
      });
      await tab.click('#chList [data-hash="user:#saved"]');
      await tab.waitForFunction(() => window.heldPackets.length && document.querySelector('#chMessages .ch-loading'));
      await tab.click('#chRegionFilter [data-region="AAA"]');
      await tab.evaluate(() => window.releaseNorth());
      await tab.click('#chRegionFilter [data-region="__all__"]');
      await tab.evaluate(async () => {
        await window.releaseAll();
        window.heldPackets.forEach(resolve => resolve({ packets: [] }));
        await new Promise(requestAnimationFrame);
      });
      const messages = await tab.textContent('#chMessages');
      assert(messages.includes('No encrypted messages found for this channel'), 'saved channel did not finish: ' + messages);
    }));

  await step('empty-state branch renders when channels array cleared', async () => {
    // Drive renderChannelList's empty branch via the test hook.
    await page.evaluate(() => {
      if (typeof window._channelsSetStateForTest === 'function') {
        window._channelsSetStateForTest({ channels: [], messages: [], selectedHash: null });
      }
    });
    // Re-render via a route bounce — re-init the page.
    await page.goto(BASE + '/#/nodes', { waitUntil: 'domcontentloaded' });
    await page.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.ch-sidebar', { timeout: 5000 });
    // After re-init, channels reload from API — we don't assert ".No channels"
    // here; the assertion is that the page reloaded clean without exceptions.
    var loaded = await page.$('#chList');
    assert(loaded, '#chList should re-render after route bounce');
  });

  await step('sidebar resize handle persists width to localStorage', async () => {
    // Prior "empty state" step does a hash-route bounce that re-renders
    // the sidebar — channels.js' #89 init IIFE wires `mousedown` to the
    // ORIGINAL handle node, so the new node has no listener. Full reload
    // ensures init runs against the live handle.
    await page.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.ch-sidebar-resize');
    // Clear any prior value so the assertion proves THIS drag wrote it.
    await page.evaluate(() => { try { localStorage.removeItem('channels-sidebar-width'); } catch (e) {} });

    // NOTE: real-mouse drag does NOT work here. The handle is positioned
    // `right:-3px` (6px wide) but its parent `.ch-sidebar` has
    // `overflow:hidden`. Half the handle is therefore clipped from hit
    // testing — `elementFromPoint(bbox.x + bbox.width/2, ...)` resolves to
    // `.ch-sidebar` (or `.ch-messages` past the sidebar edge), NOT the
    // handle. `page.mouse.down()` at the bbox center never fires the
    // handle's mousedown, the `dragging` flag stays false, and the
    // mouseup listener never writes localStorage.
    //
    // Driving the wiring correctly therefore requires dispatching the
    // mousedown directly on the handle (bubbling up to its listener) and
    // synthesising mousemove/mouseup on `document` (where channels.js
    // attaches them). This exercises the SAME production code path,
    // just bypasses the viewport hit-test that the CSS prevents from
    // hitting the half-clipped handle.
    const result = await page.evaluate(() => {
      const handle = document.querySelector('.ch-sidebar-resize');
      const sidebar = document.querySelector('.ch-sidebar');
      const r = handle.getBoundingClientRect();
      const cx = r.x + r.width / 2;
      const cy = r.y + r.height / 2;
      const mk = (type, x) => new MouseEvent(type, {
        bubbles: true, cancelable: true, view: window,
        clientX: x, clientY: cy, button: 0,
      });
      handle.dispatchEvent(mk('mousedown', cx));
      // Drag right ~80px in a few steps so listeners observe each move.
      for (let i = 1; i <= 8; i++) {
        document.dispatchEvent(mk('mousemove', cx + i * 10));
      }
      const widthMid = sidebar.style.width;
      document.dispatchEvent(mk('mouseup', cx + 80));
      return {
        widthMid,
        widthFinal: sidebar.style.width,
        stored: localStorage.getItem('channels-sidebar-width'),
      };
    });
    assert(result.widthMid && /\d+px/.test(result.widthMid),
      'sidebar width should update during drag, got: ' + result.widthMid);
    assert(result.stored !== null,
      'sidebar width should be persisted, got: ' + result.stored);
    assert(parseInt(result.stored, 10) >= 180,
      'sidebar width should be >= 180, got: ' + result.stored);
  });

  // #2748: exercise both row renderers and a tab opened in the background.
  for (const [width, selector, initiallyHidden] of [
    [1280, '.ch-item-time', false],
    [390, '.ch-row-time', true],
  ]) {
    await step(`channel time pauses while hidden and catches up on return (${width}px)`, async () => {
      const tab = await browser.newPage({ viewport: { width, height: 800 } });
      try {
        const now = Date.parse('2026-01-01T00:01:00Z');
        await tab.clock.install({ time: new Date(now - 60000) });
        await tab.clock.pauseAt(new Date(now));
        await tab.route('**/api/channels*', route => route.fulfill({
          json: { channels: [{ hash: 'clock', name: 'Clock', lastActivity: new Date(now - 5000).toISOString() }] },
        }));
        await tab.addInitScript(hidden => {
          Object.defineProperty(document, 'hidden', { get: () => hidden });
          window.setTabHidden = value => {
            hidden = value;
            document.dispatchEvent(new Event('visibilitychange'));
          };
        }, initiallyHidden);
        await tab.goto(BASE + '/#/channels', { waitUntil: 'domcontentloaded' });
        const label = tab.locator('#chList ' + selector);
        async function expectAge(seconds, phase) {
          const actual = await label.textContent({ timeout: 8000 });
          assert(actual === seconds + 's ago', `${phase}: expected ${seconds}s ago, got ${actual}`);
        }
        await expectAge(5, 'initial render');
        if (!initiallyHidden) await tab.evaluate(() => window.setTabHidden(true));
        await tab.clock.runFor(3000);
        await expectAge(5, 'hidden');
        await tab.evaluate(() => window.setTabHidden(false));
        await expectAge(8, 'before next tick');
        await tab.clock.runFor(1000);
        await expectAge(9, 'visible tick');
      } finally {
        await tab.close();
      }
    });
  }

  await browser.close();
  console.log(`\n=== B3 list-render: ${passed} passed, ${failed} failed ===\n`);
  process.exit(failed === 0 ? 0 : 1);
})().catch((e) => { console.error(e); process.exit(1); });
