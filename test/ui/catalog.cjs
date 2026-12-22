// Use three cameras with IDs a, b and c named Camera 2, Camera 10 and Camera 1.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  try {
    for (const width of [1440, 390, 320]) {
      const p = await browser.newPage({ viewport: { width, height: 900 }, hasTouch: width < 400 });
      const order = () => p.locator('.camera-card').evaluateAll(cards => cards
        .sort((a, b) => a.offsetTop - b.offsetTop || a.offsetLeft - b.offsetLeft)
        .map(card => card.dataset.uuid).join(''));
      let sockets = 0;
      p.on('websocket', () => sockets++);
      await p.goto('http://127.0.0.1:' + process.argv[2] + '/ui/stream/list');
      await p.waitForFunction(() => document.querySelectorAll('[data-preview-state="live"]').length === 3);
      assert.equal(await order(), 'abc');
      const heading = await p.locator('main h1').boundingBox();
      const first = await p.locator('.camera-card').first().boundingBox();
      assert.equal(first.x, heading.x);
      assert(first.y - heading.y - heading.height <= 20);
      const initial = sockets;
      for (const [mode, expected] of [['id-desc', 'cba'], ['name-desc', 'bac'], ['name', 'cab']]) {
        await p.selectOption('#camera-sort', mode);
        assert.equal(await order(), expected);
      }
      assert.equal(await p.evaluate(() => document.documentElement.scrollWidth), width);
      assert.equal(sockets, initial);
      await p.reload();
      assert.equal(await order(), 'cab');
      assert.equal(await p.inputValue('#camera-sort'), 'name');
      await p.close();
    }
  } finally {
    await browser.close();
  }
})();
