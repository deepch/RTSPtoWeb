// Run against the UI with a configured camera. No physical source is needed.
const {chromium} = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({channel: process.env.CHROME_CHANNEL});
  try {
    const page = await browser.newPage({
      baseURL: process.env.BASE_URL || 'http://127.0.0.1:8083',
      httpCredentials: {username: process.env.HTTP_LOGIN || '', password: process.env.HTTP_PASSWORD || ''},
    });
    let requests = 0;
    await page.route('**/stream/**/webrtc*', route => {
      requests++;
      return route.fulfill({status:403, body:'sensitive error detail'});
    });
    await page.goto('/ui/player/webrtc/' + (process.env.CAMERA || 'test/0') + '?token=private');
    await page.getByText('Access denied', {exact:true}).first().waitFor();
    await page.waitForTimeout(3300);
    assert.equal(requests, 1);
    assert.doesNotMatch(await page.locator('body').innerText(), /private|sensitive error detail/);
    await page.click('[data-retry]');
    await page.waitForFunction(() => document.querySelector('[data-stage]').dataset.state === 'error');
    assert.equal(requests, 2);
    await page.click('[data-pause]');
    await page.waitForSelector('[data-state=paused]');
    assert.equal(requests, 2);
  } finally {
    await browser.close();
  }
})();
