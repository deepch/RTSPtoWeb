// The default mode intercepts all ONVIF and save requests. Use the in-memory
// discovery transport and loopback SOAP fixture for integration runs.
const {chromium, devices} = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({channel: process.env.CHROME_CHANNEL});
  try {
    for (const mobile of [false, true]) {
      const page = await browser.newPage({
        ...(mobile ? devices['iPhone 13'] : {viewport: {width: 1440, height: 900}}),
        baseURL: process.env.BASE_URL || 'http://127.0.0.1:8083',
        httpCredentials: {username: process.env.HTTP_LOGIN || '', password: process.env.HTTP_PASSWORD || ''},
      });
      page.setDefaultTimeout(8000);
      const errors = [];
      page.on('pageerror', e => errors.push(e.message));
      let calls = 0, save;
      const camera = {name: 'Test patterns', model: 'Loopback PTZ', address: '127.0.0.1', added: true};
      await page.route('**/onvif/discover', async route => {
        calls++;
        if (calls === 2) return route.fulfill({json: {status: 1, payload: []}});
        if (process.env.MOCK_TRANSPORT === 'loopback') return route.continue();
        if (calls === 1) await new Promise(resolve => setTimeout(resolve, 500));
        await route.fulfill({json: {status: 1, payload: [camera, camera]}});
      });
      await page.route('**/onvif/profiles', route => {
        if (process.env.MOCK_TRANSPORT === 'loopback') return route.continue();
        return route.fulfill({json: {status: 1, payload: ['main','sub'].map(name =>
          ({name, uri: 'rtsp://127.0.0.1/' + name}))}});
      });
      await page.route('**/stream/*/add', route => {
        save = route.request().postDataJSON();
        return route.fulfill({json: {status: 1}});
      });
      await page.goto('/ui/stream/list');
      await page.click('.discover-link');
      await page.waitForSelector('[data-discover]');
      assert.equal(calls, 0);
      await page.click('[data-discover]');
      await page.waitForSelector('progress');
      await page.click('[data-cancel]');
      await page.getByText('Search cancelled.').waitFor();
      await page.click('[data-discover]');
      await page.getByText(/No cameras found/).waitFor();
      await page.click('[data-manual]');
      assert.equal(await page.locator('[data-host]').evaluate(e => e === document.activeElement), true);
      await page.click('[data-discover]');
      const result = page.locator('[data-cameras] button');
      await result.waitFor();
      assert.equal(await result.count(), 1);
      assert.match(await result.innerText(), /Loopback PTZ[\s\S]*Already added/);
      await result.click();
      await page.fill('[data-user]', 'operator');
      await page.fill('[data-password]', 'fixture-secret');
      await page.click('[data-profiles]');
      await page.selectOption('[data-sub-profile]', {index: 2});
      await page.click('[data-apply]');
      assert.equal(await page.locator('.channel-form').count(), 2);
      assert.equal(save, undefined);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
      assert.doesNotMatch(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage, location.href, document.body.innerText])), /fixture-secret/);
      await page.click('button[type=submit]');
      await page.waitForURL('**/ui/stream/list');
      assert.deepEqual(Object.keys(save.channels), ['0', '1']);
      for (const [id, channel] of Object.entries(save.channels)) {
        const uri = new URL(channel.url);
        assert.equal(uri.pathname, id === '0' ? '/main' : '/sub');
        assert.equal(uri.password, 'fixture-secret');
        assert.equal(channel.onvif.user, 'operator');
      }
      assert.deepEqual(errors, []);
      await page.close();
    }
  } finally {
    await browser.close();
  }
})();
