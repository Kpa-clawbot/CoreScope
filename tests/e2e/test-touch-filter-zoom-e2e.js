// #2507: measure the fields Safari focuses and pinch the real Home page in Chromium.
'use strict';

const assert = require('node:assert/strict');
const { chromium } = require('playwright');
const BASE = process.env.BASE_URL || 'http://localhost:3000';

// Dispatch two actual touch contacts so the browser consults touch-action.
// Programmatic page scaling would succeed even when the page blocks pinch.
async function pinchSearch(page) {
  const box = await page.locator('#homeSearch').boundingBox();
  const x = box.x + box.width / 2;
  const y = box.y + box.height / 2;
  const session = await page.context().newCDPSession(page);
  const before = await page.evaluate(() => visualViewport.scale);
  for (let spread = 24; spread <= 84; spread += 6) {
    await session.send('Input.dispatchTouchEvent', {
      type: spread === 24 ? 'touchStart' : 'touchMove',
      touchPoints: [{ x: x - spread, y, id: 0 }, { x: x + spread, y, id: 1 }],
    });
    await page.evaluate(() => new Promise(requestAnimationFrame));
  }
  await session.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  await page.evaluate(() => new Promise(requestAnimationFrame));
  return (await page.evaluate(() => visualViewport.scale)) / before;
}

async function run() {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  const failures = [];
  async function checkFields(page, ids, expected, minimum) {
    for (const id of ids) {
      const field = page.locator('#' + id);
      await field.waitFor({ state: 'visible' });
      await field.focus();
      const px = await field.evaluate(el => parseFloat(getComputedStyle(el).fontSize));
      if (minimum ? px < expected : px !== expected) {
        failures.push(id + ': got ' + px + 'px, expected ' + (minimum ? 'at least ' : '') + expected + 'px');
      }
    }
  }

  try {
    for (const touch of [true, false]) {
      const page = await browser.newPage({
        viewport: touch ? { width: 390, height: 844 } : { width: 1280, height: 900 },
        hasTouch: touch, isMobile: touch, deviceScaleFactor: touch ? 3 : 1,
      });
      await page.goto(BASE + '/#/home');
      await page.locator('#chooseExp').click();
      assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), touch);
      const root = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).fontSize));
      await checkFields(page, ['homeSearch'], touch ? 16 : root, touch);
      await page.goto(BASE + '/#/nodes');
      const nodes = ['nodeSearch', 'nodeLastHeard', 'nodeSilentFor'];
      await checkFields(page, nodes, touch ? 16 : 13, touch);
      if (touch) {
        await page.evaluate(() => document.documentElement.style.setProperty('--fs-md', '22px'));
        await checkFields(page, nodes, 22, true);
        await page.locator('#nodeSearch').evaluate(el => { el.style.fontSize = '24px'; });
        await checkFields(page, ['nodeSearch'], 24, true);
        await page.evaluate(() => document.documentElement.style.removeProperty('--fs-md'));
      }

      await page.goto(BASE + '/#/packets');
      if (touch) {
        await page.locator('#filterToggleBtn').waitFor({ state: 'attached' });
        await page.locator('.filter-toggle-btn-mirror').tap();
      }
      await checkFields(page, ['fHash', 'fTimeWindow'], touch ? 16 : 13, touch);
      if (touch) {
        await page.goto(BASE + '/#/home');
        await page.locator('#homeSearch').waitFor();
        const scale = await pinchSearch(page);
        if (scale <= 1.05) failures.push('Home page pinch: viewport scale changed by only ' + scale + 'x');
      }
      await page.close();
    }
    assert.deepEqual(failures, [], 'Search and filter zoom regressions');
    console.log('Touch field sizes, native page pinch, larger fonts and desktop controls pass.');
  } finally {
    await browser.close();
  }
}

run().catch(err => { console.error(err); process.exitCode = 1; });
