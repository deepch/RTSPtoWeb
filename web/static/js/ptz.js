(() => {
  const panel = document.getElementById('ptz');
  const profile = panel.querySelector('select');
  const status = panel.querySelector('[role=status]');
  const presets = panel.querySelector('[data-presets]');
  const {uuid, channel} = document.body.dataset;
  const url = '/stream/' + encodeURIComponent(uuid) + '/channel/' + encodeURIComponent(channel) + '/ptz';
  async function send(action, token = profile.value, preset) {
    try {
      const r = await fetch(url, {method:'POST', headers:{'Content-Type':'application/json','X-PTZ':'1'},
        body:JSON.stringify({action, profile:token, preset}), keepalive:action === 'stop'});
      if (!r.ok) throw new Error();
      status.textContent = '';
      return (await r.json()).payload;
    } catch {
      status.textContent = 'PTZ command unavailable';
      return null;
    }
  }
  let moving;
  function stop() {
    if (!moving) return;
    clearTimeout(moving.timer);
    send('stop', moving.token);
    moving = null;
  }
  for (const b of panel.querySelectorAll('[data-motion]')) {
    b.onpointerdown = async e => {
      if (!e.isPrimary || e.button !== 0 || moving) return;
      b.setPointerCapture(e.pointerId);
      const current = moving = {token:profile.value};
      async function move() {
        if (!await send(b.dataset.motion, current.token)) return stop();
        if (moving === current) current.timer = setTimeout(move, 500);
        else send('stop', current.token);
      }
      move();
    };
    b.onlostpointercapture = b.onpointercancel = b.onpointerup = stop;
  }
  panel.querySelector('[data-stop]').onclick = () => moving ? stop() : send('stop');
  for (const event of ['blur','pagehide']) window.addEventListener(event,stop);
  document.addEventListener('visibilitychange',stop);
  profile.onchange = async () => {
    stop();
    presets.replaceChildren();
    const token = profile.value;
    const items = await send('presets', token);
    if (profile.value !== token) return;
    for (const [id,name] of Object.entries(items || {})) {
      const button = document.createElement('button');
      button.textContent = name || id;
      button.onclick = () => send('goto',token,id);
      presets.append(button);
    }
  };
  panel.ontoggle = async () => {
    if (!panel.open) return stop();
    if (profile.length) return;
    const items = await send('profiles');
    for (const [id,name] of Object.entries(items || {})) profile.add(new Option(name || id,id));
    if (profile.length) {
      panel.querySelector('fieldset').disabled = false;
      profile.onchange();
    }
  };
})();
