// Run against a disposable loopback instance with six cameras. The first two
// cameras need unique names, channels 0 and 1 and an unavailable channel 2.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
(async () => {
  const b = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  try {
    const p = await b.newPage({ viewport: { width: 1440, height: 900 } });
    const errors = [];
    p.on('pageerror', (err) => errors.push(err.message));
    p.setDefaultTimeout(16000);
    await p.addInitScript(() => {
      const sockets = new Set(),
        peers = new Set(),
        blobs = new Set();
      let opens = 0;
      window.counts = () => [opens, sockets.size, peers.size, blobs.size];
      window.WebSocket = class extends WebSocket {
        constructor(...args) {
          super(...args);
          opens++;
          sockets.add(this);
          this.addEventListener('close', () => sockets.delete(this));
        }
      };
      window.RTCPeerConnection = class extends RTCPeerConnection {
        constructor(...args) {
          super(...args);
          peers.add(this);
        }
        close() {
          peers.delete(this);
          super.close();
        }
      };
      const create = URL.createObjectURL.bind(URL),
        revoke = URL.revokeObjectURL.bind(URL);
      URL.createObjectURL = (o) => {
        const url = create(o);
        blobs.add(url);
        return url;
      };
      URL.revokeObjectURL = (url) => {
        blobs.delete(url);
        return revoke(url);
      };
    });
    await p.goto('http://127.0.0.1:' + Number(process.argv[2] || 18087) + '/');
    const tile = p.locator('.tile').first(),
      name = tile.locator('[data-replace]'),
      mode = tile.locator('[data-protocol]'),
      channel = tile.locator('[data-channel-select]');
    const all = () =>
      p.waitForFunction(() => document.querySelectorAll('.tile[data-state=live]').length === 6);
    const live = () => p.waitForFunction(() => document.querySelector('.tile').dataset.state === 'live');
    const counts = () => p.evaluate(() => window.counts());
    await all();
    await p.evaluate(() => {
      const sessions = new Set();
      window.hlsCount = () => sessions.size;
      window.Hls = class extends Hls {
        constructor(...args) {
          super(...args);
          sessions.add(this);
        }
        destroy() {
          sessions.delete(this);
          super.destroy();
        }
      };
    });
    const start = await counts();
    assert.deepEqual(start, [6, 6, 0, 6]);
    await name.click();
    await p.keyboard.press('Enter');
    await tile.press('Enter');
    assert(await tile.evaluate((n) => n.classList.contains('large')));
    const neighbor = p.locator('.tile video').nth(1);
    const before = await neighbor.evaluate((v) => v.currentTime);
    await p.waitForTimeout(1400);
    assert(await neighbor.evaluate((v, t) => !v.paused && v.currentTime > t, before));
    await p.keyboard.press('Escape');
    assert.deepEqual(await counts(), start);
    const other = p.locator('.tile').nth(1);
    const next = await other.locator('[data-replace]').textContent();
    await other.evaluate((n) => (window.neighbor = n.querySelector('video')));
    await name.click();
    await p.fill('#camera-search', next + ' channel 0');
    await p.keyboard.press('Enter');
    await live();
    assert.equal(await name.textContent(), next);
    assert.equal((await counts())[0], 7);
    await p.goBack();
    await live();
    await p.goForward();
    await live();
    assert.equal((await counts())[0], 9);
    await channel.selectOption('1');
    await live();
    await channel.selectOption('2');
    await tile.locator('[data-retry]').waitFor();
    await tile.locator('[data-actions]').click();
    await p.click('[data-undo]');
    await live();
    assert.equal(await channel.inputValue(), '1');
    for (const kind of ['hls', 'hlsll', 'webrtc', 'mse']) {
      await mode.selectOption(kind);
      await live();
      console.log(kind, 'live');
    }
    await tile.evaluate(async (n) => {
      const select = n.querySelector('[data-protocol]');
      for (let i = 0; i < 100; i++) {
        select.value = ['hls', 'webrtc', 'hlsll', 'mse'][i % 4];
        select.dispatchEvent(new Event('change', { bubbles: true }));
        await new Promise((resolve) => setTimeout(resolve, 20));
      }
    });
    await all();
    await p.waitForTimeout(1000);
    console.log('After 100 changes', await counts());
    assert.equal(await p.evaluate(() => window.hlsCount()), 0);
    assert.deepEqual((await counts()).slice(1), [6, 0, 6]);
    assert(
      await other.evaluate((n) => n.querySelector('video') === window.neighbor && !window.neighbor.paused),
    );
    await p.reload();
    await all();
    assert.equal(await channel.inputValue(), '1');
    await p.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })));
    await p.waitForFunction(() => window.counts().slice(1).every((n) => n === 0));
    await p.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })));
    await all();
    assert.deepEqual(errors, []);
  } finally {
    await b.close();
  }
})();
