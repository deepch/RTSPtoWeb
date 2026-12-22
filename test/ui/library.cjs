// Run with the six-camera fixture used by live.cjs.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
(async () => {
  const b = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  try {
    for (const [width, height] of [
      [1440, 900],
      [390, 844],
      [320, 720],
      [844, 390],
    ]) {
      const mobile = width !== 1440;
      const p = await b.newPage({ viewport: { width, height }, isMobile: mobile, hasTouch: true });
      p.setDefaultTimeout(9000);
      let opens = 0;
      p.on('websocket', () => opens++);
      await p.goto('http://127.0.0.1:' + Number(process.argv[2] || 18087) + '/');
      const all = () =>
        p.waitForFunction(() => document.querySelectorAll('.tile[data-state=live]').length === 6);
      await all();
      const tile = p.locator('.tile').nth(1);
      const first = p.locator('.tile').first();
      const name = await first.locator('[data-replace]').textContent();
      const next = await tile.locator('[data-replace]').textContent();
      if (mobile) await tile.locator('video').tap();
      else await tile.press('Space');
      assert.equal(await p.textContent('#tile-number'), '02');
      assert.equal(await p.textContent('#active-name'), next);
      assert.equal(await p.locator('#protocols button:visible').count(), 4);
      assert((await p.locator('[data-protocol=hlsll]').boundingBox()).height >= 44);
      assert(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (mobile) await p.tap('#library-toggle');
      assert.equal(await p.textContent('#destination'), 'Assign to tile 02');
      await p.fill('#library-search', name + ' channel 1');
      await p.keyboard.press('Enter');
      await all();
      assert.equal(await tile.locator('[data-replace]').textContent(), name);
      assert.equal(await p.inputValue('[data-channel-select]'), '1');
      assert.equal(opens, 7);
      await p.click('[data-protocol=mse]');
      await p.click('[data-expand-tile]');
      await p.keyboard.press('Escape');
      assert.equal(opens, 7);
      if (mobile) await p.tap('#library-toggle');
      await p.click('#save-view');
      await p.fill('#layout-dialog input', 'Night');
      await p.click('#layout-dialog [value=save]');
      await p.reload();
      await all();
      assert.equal(await p.textContent('#tile-number'), '02');
      if (mobile) await p.tap('#library-toggle');
      await p.click('#saved-views button');
      await all();
      assert.equal(opens, 13);
      console.log(width, 'passed');
      await p.close();
    }
  } finally {
    await b.close();
  }
})();
