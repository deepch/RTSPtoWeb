(() => {
  const form = document.getElementById('server-settings');
  const controls = form.querySelector('fieldset');
  const status = form.querySelector('[role=status]');
  const error = form.querySelector('[role=alert]');
  let saved;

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
      const { settings, writable, restart } = await response.json();
      for (const [name, value] of Object.entries(settings)) {
        const input = form.elements[name];
        input.value = name === 'log_level' ? value.trim().toLowerCase() : value || '';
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
