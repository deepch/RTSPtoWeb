// Run against gate/0 with H.264 and AAC enabled. Chrome needs AAC support.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ channel: 'chrome' });
  try {
    for (const mode of ['mse', 'hls', 'hlsll']) {
      const page = await browser.newPage();
      await page.goto(`${process.env.TEST_ORIGIN || 'http://127.0.0.1:8083'}/pages/player/${mode}/gate/0`);
      await page.waitForFunction(() => {
        const video = document.querySelector('video');
        return video.error || (video.currentTime > 1 && video.webkitAudioDecodedByteCount > 0);
      }, null, { timeout: 45000 });
      const result = await page.locator('video').evaluate(video => ({
        error: video.error?.message, video: video.webkitVideoDecodedByteCount,
        audio: video.webkitAudioDecodedByteCount
      }));
      assert.ok(!result.error && result.audio > 0 && result.video > 0, mode + JSON.stringify(result));
      console.log(mode, result);
      await page.close();
    }
  } finally {
    await browser.close();
  }
})();
