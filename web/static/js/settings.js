(() => {
  const form = document.getElementById('server-settings');
  const controls = form.querySelector('fieldset');
  const status = form.querySelector('[role=status]');
  const error = form.querySelector('[role=alert]');
  let saved;
  const password = form.elements.ice_credential;
  const clear = form.elements.clear_ice_credential;
  const lines = (name) => form.elements[name].value.split(/\r?\n/).map(line => line.trim()).filter(Boolean);
  clear.onchange = () => {
    password.value = '';
    password.disabled = clear.checked;
  };

  async function request(patch) {
    controls.disabled = true;
    error.textContent = '';
    try {
      const response = await fetch('/server/settings', patch ? {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-RTSPtoWeb-Settings': '1' },
        body: JSON.stringify(patch),
      } : {});
      if (!response.ok) throw new Error(response.status === 401 ? 'Sign in to manage settings.' : await response.text());
      const { settings, writable, restart, credential_set } = await response.json();
      for (const [name, value] of Object.entries(settings)) {
        const input = form.elements[name];
        if (input.tagName === 'TEXTAREA') input.value = (value || []).join('\n');
        else input.value = name === 'log_level' ? value.trim().toLowerCase() : value || '';
      }
      clear.checked = false;
      clear.disabled = !credential_set;
      clear.onchange();
      password.placeholder = credential_set ? 'Saved · leave blank to keep' : 'No password saved';
      document.getElementById('ice-mode').textContent = !writable ? 'ICE details require administrator access.'
        : settings.ice_servers === undefined ? 'Invalid legacy URLs hidden. Enter valid URLs to replace them.'
        : settings.ice_servers === null ? 'Browser default: stun:stun.l.google.com:19302. Enter a list to override.'
        : 'An empty list disables external STUN and TURN.';
      if (settings.ice_servers === null) {
        form.elements.ice_servers.value = document.body.dataset.stun.trim();
      }
      saved = writable ? settings : null;
      status.textContent = !writable ? 'Read only. Configure HTTP login and password and a writable configuration file to enable changes.'
        : restart ? 'Saved. Restart the server to apply changes.' : 'Showing active settings.';
      if (patch) status.scrollIntoView({ block: 'nearest' });
    } catch (reason) {
      if (!saved) status.textContent = 'Settings unavailable.';
      error.textContent = reason.message;
    } finally {
      controls.disabled = !saved;
    }
  }

  form.onsubmit = (event) => {
    event.preventDefault();
    if (controls.disabled || !saved) return;
    const patch = {};
    for (const [name, value] of new FormData(form)) {
      if (name === 'ice_credential') {
        if (value) patch.ice_credential = value;
        continue;
      }
      if (name === 'clear_ice_credential') {
        patch.clear_ice_credential = true;
        continue;
      }
      if (form.elements[name].tagName === 'TEXTAREA') {
        const entries = lines(name);
        const initial = name === 'ice_servers' && saved[name] === null ? [document.body.dataset.stun.trim()] : saved[name] || [];
        if (JSON.stringify(entries) !== JSON.stringify(initial)) patch[name] = entries;
        continue;
      }
      const next = form.elements[name].type === 'number' ? Number(value) : value.trim();
      if (next !== saved[name]) patch[name] = next;
    }
    const { webrtc_port: port, webrtc_port_min: min, webrtc_port_max: max } = { ...saved, ...patch };
    if ((port && (min || max)) || (!!min !== !!max) || (min && min >= max)) {
      error.textContent = 'Enter a single port or a range with a minimum below the maximum.';
      return;
    }
    if (Object.keys(patch).length) request(patch);
    else error.textContent = 'No changes to save.';
  };
  request();
})();
