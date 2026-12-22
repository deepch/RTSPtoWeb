// Run with Playwright and Chromium against a loopback server whose "live"
// camera allows six concurrent MSE viewers: node test/ui/wall.cjs [port].
// Set CHROME_CHANNEL=chrome to run with an installed Chrome browser.
const { chromium } = require('playwright'),
  assert = require('node:assert');
(async () => {
  const b = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  try {
    for (const width of [1440, 390]) {
      const p = await b.newPage({
        viewport: { width, height: width === 390 ? 844 : 900 },
        isMobile: width === 390,
        hasTouch: true,
      });
      p.setDefaultTimeout(7500);
      p.on('pageerror', console.error);
      const host = 'http://127.0.0.1:' + (process.argv[2] || 18083);
      let opens = 0;
      p.on('websocket', () => opens++);
      await p.goto(host + '/ui/multiview?demo=live');

      await p.waitForFunction(() => document.querySelectorAll('.tile[data-state=live]').length === 6);
      await p.click('#edit-toggle');
      await p.click('#layout-toggle');
      assert.equal(await p.evaluate(() => document.documentElement.scrollWidth), width);
      const tile = (i) => p.locator('.tile[data-index="' + i + '"]');
      const drag = async (a, b) => {
        const center = async (l) => {
          const r = await l.boundingBox();
          return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
        };
        const src = await center(a),
          dst = await center(b);
        if (width === 390) {
          const c = await p.context().newCDPSession(p);
          for (const [type, touchPoints] of [
            ['touchStart', [src]],
            ['touchMove', [dst]],
            ['touchEnd', []],
          ])
            await c.send('Input.dispatchTouchEvent', { type, touchPoints });
        } else {
          await p.mouse.move(src.x, src.y);
          await p.mouse.down();
          await p.mouse.move(dst.x, dst.y, { steps: 10 });
          await p.mouse.up();
        }
      };
      await tile(0).evaluate((e) => (e.id = 'original'));
      await drag(tile(0).locator('[data-move]'), tile(2));
      assert.equal(await tile(2).getAttribute('id'), 'original');
      assert.equal(opens, 6);
      await p.click('[data-layout="9"]');
      await drag(tile(0).locator('[data-move]'), tile(6));
      assert.equal(await tile(6).getAttribute('data-player'), 'mse');
      await drag(tile(6).locator('[data-resize]'), tile(7));
      assert.equal(opens, 6);
      assert.equal(await tile(6).evaluate((n) => n.style.gridColumn), '1 / span 2');
      await tile(1).locator('[data-move]').press('Enter');
      await p.fill('#tile-dialog input[name=width]', '2');
      await p.click('#tile-dialog [value=apply]');
      await p.waitForSelector('#tile-dialog [role=alert]:not(:empty)');
      await p.click('#tile-dialog [value=cancel]');
      await p.selectOption('#scale', 'cover');
      await tile(6).locator('[data-move]').click();
      await p.selectOption('#tile-dialog select[name=scale]', 'fill');
      await p.click('#tile-dialog [value=apply]');
      const fit = (i) =>
        tile(i)
          .locator('video')
          .evaluate((n) => getComputedStyle(n).objectFit);
      assert.equal(await fit(6), 'fill');
      assert.equal(await fit(1), 'cover');
      await p.click('#save-layout');
      await p.fill('#layout-dialog input', 'Lobby');
      await p.click('#layout-dialog [value=save]');
      const raw = await p.evaluate(() => localStorage.getItem('cameraLayouts'));
      assert(!/rtsp:|password|token|credential/i.test(raw));
      await p.reload();
      await p.click('#layout-toggle');
      assert.equal(await fit(6), 'fill');
      await p.click('[data-layout="4"]');
      await p.click('[data-layout="16"]');
      assert.equal(await p.locator('.tile[data-player=mse]').count(), 6);
      await p.selectOption('#layouts', 'Lobby');
      assert.equal(await fit(6), 'fill');
      await p.click('#edit-grid');
      await p.fill('[name=rows]', '2');
      await p.fill('[name=cols]', '3');
      await p.click('#grid-dialog [value=apply]');
      assert.equal(await p.locator('.tile').count(), 6);
      await p.goto(host + '/ui/multiview/full?grid=6');
      await p.click('#grid-fullscreen');
      await p.waitForFunction(() => !!document.fullscreenElement);
      await p.evaluate(() => document.exitFullscreen());
      console.log(width, 'passed');
      await p.close();
    }
  } finally {
    await b.close();
  }
})();
