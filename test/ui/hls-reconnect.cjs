// Run after make build with ffmpeg and Playwright installed. Both players
// start on the old playlist while the loopback camera is reconnecting.
const { chromium } = require('playwright');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { mkdtempSync, writeFileSync, rmSync } = require('node:fs');
const { createServer } = require('node:net');
const { tmpdir } = require('node:os');
const { join } = require('node:path');

async function address() {
  const socket = createServer().listen(0, '127.0.0.1');
  await once(socket, 'listening');
  const port = socket.address().port;
  await new Promise(resolve => socket.close(resolve));
  return '127.0.0.1:' + port;
}

async function stop(child) {
  if (!child || child.exitCode !== null || child.signalCode) return;
  const exited = once(child, 'exit');
  child.kill('SIGKILL');
  await exited;
}

(async () => {
  const dir = mkdtempSync(join(tmpdir(), 'hls-reconnect-'));
  const config = join(dir, 'config.json');
  const http = await address();
  const url = 'rtmp://' + await address() + '/live/test';
  writeFileSync(config, JSON.stringify({
    server: { http_demo: true, http_port: http },
    streams: { test: { name: 'Test', channels: { 0: { url, on_demand: false } } } },
  }));
  const camera = width => spawn('ffmpeg', [
    '-nostdin', '-loglevel', 'error', '-re', '-f', 'lavfi', '-i', 'testsrc2=size=' + width + 'x240:rate=25',
    '-c:v', 'libx264', '-preset', 'ultrafast', '-tune', 'zerolatency', '-profile:v', 'baseline',
    '-pix_fmt', 'yuv420p', '-g', '25', '-sc_threshold', '0', '-bf', '0', '-an', '-f', 'flv', '-listen', '1', url,
  ], { stdio: 'inherit' });
  let browser, app, source;
  try {
    browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL, args: ['--autoplay-policy=no-user-gesture-required'] });
    source = camera(320);
    app = spawn(process.env.BIN || 'bin/rtsptoweb', ['--config', config], { stdio: 'inherit' });
    const deadline = AbortSignal.timeout(10000);
    while (!await fetch('http://' + http + '/', { method: 'HEAD', signal: deadline }).catch(() => null)) {
      deadline.throwIfAborted();
      await new Promise(resolve => setImmediate(resolve));
    }
    const pages = await Promise.all(['hls', 'hlsll'].map(async kind => {
      const page = await browser.newPage({ baseURL: 'http://' + http });
      await page.goto('/ui/player/' + kind + '/test/0');
      return page;
    }));
    const playing = width => Promise.all(pages.map(async page => {
      await page.waitForFunction(w => [...document.querySelectorAll('video')].some(v =>
        v.videoWidth === w && v.currentTime > 1 && !v.paused && !v.error), width, { timeout: 45000 });
      console.log(page.url(), 'playing', width);
    }));
    await playing(320);
    await stop(source);
    // Keep the browser cache enabled. Restart on the actual init responses,
    // before either player can receive the replacement stream's segments.
    await Promise.all(pages.map(async page => {
      const init = page.waitForResponse(r => r.url().endsWith('/init.mp4') && r.ok());
      await page.reload();
      await init;
    }));
    source = camera(352);
    await playing(352);
  } finally {
    await browser?.close();
    await stop(source);
    await stop(app);
    rmSync(dir, { recursive: true, force: true });
  }
})();
