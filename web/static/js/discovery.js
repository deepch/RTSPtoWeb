// The server performs WS-Discovery. Opening the form never contacts a camera.
function bindDiscovery(block, request, credentials, savedHost, pair) {
  const box = block.querySelector('[data-camera]');
  const get = name => box.querySelector('[data-' + name + ']');
  const start = get('discover'), cancel = get('cancel'), results = get('cameras');
  const host = get('host'), user = get('user'), password = get('password');
  const profiles = get('profile'), sub = get('sub-profile'), picker = get('profile-picker');
  const note = box.querySelector(':scope > [role=status]');
  const status = get('search-status');
  const input = block.querySelector('[name=stream-url]');
  const name = block.querySelector('[name=stream-name]');
  let pending;
  function stop() {
    pending?.abort();
    pending = null;
    start.disabled = !enabled;
    cancel.hidden = true;
    get('profiles').disabled = false;
    box.querySelector('progress').hidden = true;
  }
  const enabled = !start.disabled;
  function reset() {
    stop();
    status.textContent = '';
    picker.hidden = true;
    profiles.replaceChildren();
    sub?.replaceChildren();
    note.textContent = '';
  }
  function changeDevice() {
    reset();
    user.value = password.value = '';
    if (pair && block.dataset.profileURL) pair(null, '');
    if (block.dataset.profileURL || savedHost) {
      input.value = '';
      input.dispatchEvent(new Event('input'));
    }
    delete block.dataset.profileURL;
  }
  box.addEventListener('keydown', event => {
    if (event.key === 'Enter' && event.target.matches('input')) {
      event.preventDefault();
      get('profiles').click();
    }
  });
  host.oninput = changeDevice;
  user.oninput = password.oninput = reset;
  block.querySelector('[data-source]').addEventListener('change', reset);
  cancel.onclick = () => {
    stop();
    status.textContent = 'Search cancelled.';
  };
  get('manual').onclick = () => {
    reset();
    status.textContent = '';
    results.replaceChildren();
    host.focus();
  };
  function show(items) {
    const seen = new Set();
    for (const camera of items) {
      const address = camera.xaddr || camera.address;
      if (!address || seen.has(address)) continue;
      seen.add(address);
      const button = document.createElement('button');
      button.type = 'button';
      const title = document.createElement('strong');
      title.textContent = [camera.name || camera.address, camera.model].filter(Boolean).join(' · ');
      const detail = document.createElement('span');
      detail.textContent = address + (camera.added ? ' · Already added' : '');
      button.append(title, detail);
      button.onclick = () => {
        changeDevice();
        host.value = address;
        if (name && !name.value) name.value = camera.name || camera.address;
        for (const other of results.children) other.setAttribute('aria-pressed', String(other === button));
        user.focus();
      };
      results.append(button);
    }
    status.textContent = seen.size ? seen.size + ' found. Choose a device.' :
      'No cameras found. Check the server network or enter an address manually.';
  }
  start.onclick = async () => {
    reset();
    results.replaceChildren();
    start.disabled = true;
    start.textContent = 'Search again';
    cancel.hidden = false;
    box.querySelector('progress').hidden = false;
    status.textContent = 'Searching the server’s local networks…';
    const current = pending = new AbortController();
    try {
      const items = await request('POST', '/onvif/discover', {}, current.signal);
      if (current === pending) {
        show(items);
        status.scrollIntoView({block: 'center'});
      }
    } catch (error) {
      if (current === pending) status.textContent = /already running/.test(error.message) ?
        'Another search is running. Try again shortly.' : 'Search failed. Check administrator access and try again.';
    } finally {
      if (current === pending) stop();
    }
  };
  get('profiles').onclick = async () => {
    reset();
    const params = credentials(box);
    get('address-error').textContent = params.host ? '' : 'Enter the device address.';
    host.setAttribute('aria-invalid', String(!params.host));
    if (!params.host) return host.focus();
    if (!window.isSecureContext && (params.user || params.password)) {
      note.textContent = 'Use HTTPS to send camera credentials.';
      return;
    }
    if (savedHost && document.body.dataset.uuid) {
      params.stream = document.body.dataset.uuid;
      params.channel = block.dataset.channel;
    }
    const current = pending = new AbortController();
    get('profiles').disabled = true;
    note.textContent = 'Loading profiles…';
    try {
      const items = await request('POST', '/onvif/profiles', params, current.signal);
      if (current !== pending) return;
      const playable = new Map();
      for (const item of items) {
        if (!/^rtsps?:\/\//i.test(item.uri) || playable.has(item.uri)) continue;
        playable.set(item.uri, item.name || item.token);
      }
      if (!playable.size) {
        note.textContent = 'No playable profiles found.';
        return;
      }
      for (const [uri, label] of playable) profiles.add(new Option(label, uri));
      if (sub && name) {
        sub.parentElement.hidden = playable.size < 2;
        sub.add(new Option('Main only', ''));
        for (const [uri, label] of playable) sub.add(new Option(label, uri));
      }
      note.textContent = 'Choose profiles and review the channels before saving.';
      picker.hidden = false;
      profiles.focus();
    } catch (error) {
      if (current === pending) note.textContent = /credentials|unauthorized|sign in/i.test(error.message) ?
        'Sign-in failed. Check your credentials.' : 'Could not load profiles. Check the device address.';
    } finally {
      if (current === pending) stop();
    }
  };
  get('apply').onclick = () => {
    if (!profiles.value) return;
    if (sub?.value === profiles.value) {
      note.textContent = 'Choose two different profiles.';
      return;
    }
    input.value = profiles.value;
    input.type = 'text';
    input.dispatchEvent(new Event('input'));
    block.dataset.profileURL = input.value;
    if (pair) pair(credentials(box), sub.value);
    note.textContent = 'Channels filled. Review them and click Save camera to finish.';
  };
}
