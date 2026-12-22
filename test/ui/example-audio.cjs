// Start a server on 127.0.0.1:8083 with gate/0 carrying H.264 and G.711 audio.
// Run with Playwright from the repository root.
const { chromium } = require('playwright');
const { pathToFileURL } = require('node:url');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
  try {
    const page = await browser.newPage();
    await page.addInitScript(() => {
      const Peer = window.RTCPeerConnection;
      window.RTCPeerConnection = class extends Peer {
        constructor(...args) {
          super(...args);
          window.peer = this;
        }
      };
    });
    await page.goto(pathToFileURL('docs/examples/webrtc/index.html').href);
    await page.waitForFunction(() => document.querySelector('video').currentTime > 1);
    const tracks = await page.evaluate(() =>
      document.querySelector('video').srcObject.getTracks().map(t => t.kind).sort()
    );
    assert.deepEqual(tracks, ['audio', 'video']);
    await page.waitForFunction(async () => {
      const stats = await window.peer.getStats();
      return [...stats.values()].some(s => s.type === 'inbound-rtp' && s.kind === 'audio' && s.totalAudioEnergy > 0);
    });
  } finally {
    await browser.close();
  }
})();
