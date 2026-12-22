// Run against a loopback demo with a single camera named "live" and channel 0.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  const base = 'http://127.0.0.1:' + (process.argv[2] || 18083) + '/ui/';
  try {
    for (const width of [1920, 390]) {
      const mobile = width === 390;
      const height = mobile ? 844 : 1080;
      const page = await browser.newPage({ viewport: { width, height }, isMobile: mobile, hasTouch: mobile });
      page.setDefaultTimeout(10000);
      const box = selector => page.locator(selector).first().boundingBox();
      await page.goto(base + 'stream/list');
      const left = (await box('main h1')).x;
      assert(left < width / 5);
      const card = await box('.camera-card');
      assert.equal(card.x, left);
      assert(card.width <= 560);
      await page.click('[data-actions] summary');
      await page.click('[data-ask-delete]');
      await page.click('[data-cancel-delete]');
      await page.click('.caption a');
      await page.waitForSelector('#stage[data-state=live]');
      const player = await box('[data-player]');
      assert.equal(player.x, mobile ? 0 : left);
      assert(player.width <= 802);
      if (!mobile) {
        assert.equal((await box('.player-heading')).x, left);
        await page.click('[data-sidebar]');
        await page.waitForSelector('aside nav', { state: 'hidden' });
        await page.click('[data-sidebar]');
        await page.waitForSelector('aside nav');
      }
      await page.click('[data-full]');
      await page.waitForSelector('#stage:fullscreen');
      const viewport = { x: 0, y: 0, width, height };
      assert.deepEqual(await box('#stage'), viewport);
      await page.evaluate(() => document.exitFullscreen());
      await page.goto(base + 'player/mse/live/0?embed=1');
      assert.deepEqual(await box('#stage'), viewport);
      for (const route of ['stream/add', 'stream/edit/live', 'settings']) {
        await page.goto(base + route);
        await page.waitForSelector('form:not([inert])');
        assert.equal((await box('main h1')).x, left);
        assert.equal((await box('form button[type=submit]')).x, left);
        assert((await box('form')).width <= 720);
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
        assert.equal(await page.locator('.topbar [aria-current=page]').count(), 1);
      }
      await page.close();
      console.log(width, 'passed');
    }
  } finally {
    await browser.close();
  }
})();
