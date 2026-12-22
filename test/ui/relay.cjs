// Start go run test/ui/turn.go. Bind the relay HTTP server to 127.0.0.1:18120
// with http_demo enabled, ice_servers ["turn:127.0.0.1:18347?transport=udp"],
// ice_username "demo" and ice_credential "example". Configure a local H.264
// source at gate/0 and run node test/ui/relay.cjs with Playwright and Chrome.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ channel: 'chrome' });
  try {
    const page = await browser.newPage();
    await page.addInitScript(() => {
      const Peer = window.RTCPeerConnection;
      window.RTCPeerConnection = class extends Peer {
        constructor() {
          super({
            iceServers: [{ urls: 'turn:127.0.0.1:18347', username: 'demo', credential: 'example' }],
            iceTransportPolicy: 'relay'
          });
          window.peer = this;
        }
        setRemoteDescription(answer) {
          const lines = answer.sdp.split('\r\n').filter(line =>
            !line.startsWith('a=candidate:') || line.includes(' typ relay '));
          return super.setRemoteDescription({ type: answer.type, sdp: lines.join('\r\n') });
        }
      };
    });
    const offer = page.waitForRequest(r => r.method() === 'POST' && r.url().endsWith('/webrtc'));
    await page.goto('http://127.0.0.1:18120/pages/player/webrtc/gate/0', { waitUntil: 'domcontentloaded' });
    const data = new URLSearchParams((await offer).postData()).get('data');
    assert.ok(Buffer.from(data, 'base64').toString().includes(' typ relay '), 'offer missing relay candidate');
    await page.waitForFunction(() => document.querySelector('video').currentTime > 2);
    const types = await page.evaluate(async () => {
      const stats = await window.peer.getStats();
      const transport = [...stats.values()].find(x => x.type === 'transport');
      const pair = stats.get(transport.selectedCandidatePairId);
      return [stats.get(pair.localCandidateId).candidateType, stats.get(pair.remoteCandidateId).candidateType];
    });
    assert.deepEqual(types, ['relay', 'relay']);
    console.log('Chrome decoded video over TURN', types);
  } finally {
    await browser.close();
  }
})();
