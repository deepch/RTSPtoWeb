// Run against the single-camera fixture used by pages.cjs.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  const base = 'http://127.0.0.1:' + (process.argv[2] || 18083);
  try {
    for (const width of [1440, 768, 390, 320]) {
      const page = await browser.newPage({ viewport: { width, height: 900 } });
      await page.goto(base + '/');
      const theme = page.locator('#theme');
      assert.equal(await theme.getAttribute('aria-pressed'), 'false');
      await page.waitForSelector('.tile[data-state=live]');
      let opens = 0;
      page.on('websocket', () => opens++);
      await theme.press('Enter');
      assert.equal(await theme.getAttribute('aria-pressed'), 'true');
      assert.equal(opens, 0);
      for (const path of ['/', '/ui/stream/list', '/ui/stream/add', '/ui/settings', '/ui/player/mse/live/0']) {
        await page.goto(base + path);
        assert.equal(await theme.getAttribute('aria-pressed'), 'true');
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
        assert.equal(await page.evaluate(() => getComputedStyle(document.body).color), 'rgb(241, 245, 249)');
      }
      await theme.click();
      await page.reload();
      assert.equal(await theme.getAttribute('aria-pressed'), 'false');
      await page.close();
    }
  } finally {
    await browser.close();
  }
})();
