// RTSPtoWeb pages. Talks to the existing HTTP API. No jQuery.
(() => {
  const page = document.body.dataset.page || '';
  const embed = new URLSearchParams(location.search).get('embed') === '1';
  if (embed) {
    document.documentElement.dataset.embed = '1';
    document.querySelectorAll('[data-embed-hide]').forEach((node) => {
      node.classList.remove('flex');
      node.classList.add('hidden');
    });
  }
  const ICE = [{ urls: ['stun:stun.l.google.com:19302'] }];

  const logBox = () => document.getElementById('log');
  const log = (msg) => {
    const box = logBox();
    if (!box) return;
    box.textContent += new Date().toLocaleTimeString() + '  ' + msg + '\n';
    box.scrollTop = box.scrollHeight;
  };

  const expand = document.querySelector('[data-expand]');
  expand?.addEventListener('click', () => {
    const wide = expand.closest('.watch').classList.toggle('expanded');
    expand.setAttribute('aria-pressed', String(wide));
    expand.textContent = wide ? 'Compact' : 'Expand';
  });
  const menu = document.getElementById('menu');
  const sidebar = document.querySelector('[data-sidebar]');
  for (const button of [menu, sidebar]) {
    button?.addEventListener('click', () => {
      button.setAttribute('aria-expanded', String(button.getAttribute('aria-expanded') !== 'true'));
    });
  }
  document.addEventListener('click', (event) => {
    document.querySelectorAll('[data-actions][open]').forEach((item) => {
      if (!item.contains(event.target)) item.open = false;
    });
  });
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape') return;
    menu?.setAttribute('aria-expanded', 'false');
    document.querySelectorAll('[data-actions]').forEach((item) => { item.open = false; });
    document.getElementById('picker')?.classList.add('hidden');
  });

  const field = (stage, name) => stage.closest('[data-player]')?.querySelector('[data-' + name + ']');

  const setState = (stage, state) => {
    if (state === 'connecting' && stage.dataset.state === 'error') state = 'reconnecting';
    stage.dataset.state = state;
    const text = field(stage, 'badge-text');
    const label = state[0].toUpperCase() + state.slice(1);
    if (text) text.textContent = label;
    const card = window.frameElement?.closest('.camera-card');
    const status = card?.querySelector('[data-preview-state]');
    if (status) {
      status.dataset.previewState = state;
      status.textContent = label;
    }
    if (state !== 'error') field(stage, 'error-text')?.classList.add('hidden');
  };

  const showError = (stage, message) => {
    const text = field(stage, 'error-text');
    if (text) {
      text.textContent = message;
      text.classList.remove('hidden');
    }
    const rate = field(stage, 'rate');
    if (rate) rate.classList.add('hidden');
    setState(stage, 'error');
    log(message);
  };

  const mediaURL = (uuid, channel, kind) => {
    const token = new URLSearchParams(location.search).get('token');
    const query = token ? '?token=' + encodeURIComponent(token) : '';
    const base = '/stream/' + encodeURIComponent(uuid) + '/channel/' + encodeURIComponent(channel);
    if (kind === 'hls') return base + '/hls/live/index.m3u8' + query;
    if (kind === 'hlsll') return base + '/hlsll/live/index.m3u8' + query;
    if (kind === 'webrtc') return base + '/webrtc' + query;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    return proto + '//' + location.host + base + '/mse' + query;
  };

  const watchLive = (video, stage) => {
    const onLive = () => {
      if (stage.dataset.state === 'error') return;
      setState(stage, 'live');
      stage.removeAttribute('aria-busy');
      const err = field(stage, 'error-text');
      if (err) err.classList.add('hidden');
    };
    const onResize = () => {
      const res = field(stage, 'res');
      if (!res || !video.videoWidth) return;
      res.textContent = video.videoWidth + '×' + video.videoHeight;
      res.classList.remove('hidden');
    };
    const onPause = () => {
      if (!video.buffered.length) return;
      const end = video.buffered.end(video.buffered.length - 1);
      if (video.currentTime > end) {
        video.currentTime = Math.max(0, end - 0.1);
        video.play().catch(() => {});
      }
    };
    let frame;
    const firstFrame = () => {
      if (!video.requestVideoFrameCallback) {
        if (video.readyState >= 2 && video.videoWidth) onLive();
        return;
      }
      if (frame) video.cancelVideoFrameCallback(frame);
      frame = video.requestVideoFrameCallback(onLive);
    };
    video.addEventListener('playing', firstFrame);
    video.addEventListener('loadeddata', firstFrame);
    video.addEventListener('resize', onResize);
    video.addEventListener('pause', onPause);
    return () => {
      if (frame) video.cancelVideoFrameCallback(frame);
      video.removeEventListener('playing', firstFrame);
      video.removeEventListener('loadeddata', firstFrame);
      video.removeEventListener('resize', onResize);
      video.removeEventListener('pause', onPause);
    };
  };

  const startHls = (video, url, lowLatency, stage) => {
    let dead = false;
    let hls = null;
    const waiting = () => {
      if (!dead && !video.paused && stage.dataset.state !== 'error') {
        stage.setAttribute('aria-busy', 'true');
      }
    };
    const clear = () => stage.removeAttribute('aria-busy');
    video.addEventListener('waiting', waiting);
    video.addEventListener('pause', clear);
    video.addEventListener('ended', clear);
    let retry = null;
    const stop = () => {
      dead = true;
      video.removeEventListener('waiting', waiting);
      video.removeEventListener('pause', clear);
      video.removeEventListener('ended', clear);
      clear();
      clearTimeout(retry);
      if (hls) hls.destroy();
      hls = null;
      video.onerror = null;
      video.removeAttribute('src');
      video.load();
    };
    const schedule = (why) => {
      if (dead) return;
      clear();
      showError(stage, why);
      clearTimeout(retry);
      retry = setTimeout(() => { if (!dead) open(); }, 3000);
    };
    const open = () => {
      if (dead) return;
      setState(stage, 'connecting');
      if (hls) hls.destroy();
      hls = null;
      stage.setAttribute('aria-busy', 'true');
      video.onerror = () => schedule(video.error ? 'Video error ' + video.error.code : 'Video error');
      if (window.Hls && Hls.isSupported()) {
        hls = new Hls({ manifestLoadingTimeOut: 60000, lowLatencyMode: lowLatency });
        hls.loadSource(url);
        hls.attachMedia(video);
        hls.on(Hls.Events.ERROR, (_event, data) => {
          if (data && data.fatal) schedule(data.details || 'HLS error');
        });
        return;
      }
      if (video.canPlayType('application/vnd.apple.mpegurl')) {
        video.src = url;
        return;
      }
      schedule('This browser cannot play HLS');
    };
    open();
    return stop;
  };

  const startMse = (video, url, stage) => {
    let dead = false;
    let ws = null;
    let mse = null;
    let sourceBuffer = null;
    let queue = [];
    let started = false;
    let retry = null;
    const stop = () => {
      dead = true;
      clearTimeout(retry);
      if (ws) {
        ws.onclose = null;
        ws.onerror = null;
        ws.close();
      }
      ws = null;
      try { if (mse && mse.readyState === 'open') mse.endOfStream(); } catch { /* already closed */ }
      video.onerror = null;
      video.removeAttribute('src');
      video.load();
    };
    const schedule = (why) => {
      if (dead) return;
      showError(stage, why);
      clearTimeout(retry);
      retry = setTimeout(() => { if (!dead) open(); }, 3000);
    };
    const push = () => {
      if (dead || !sourceBuffer || sourceBuffer.updating) return;
      if (queue.length) {
        const packet = queue.shift();
        try { sourceBuffer.appendBuffer(packet); } catch (err) { schedule(String(err.message || err)); return; }
      } else {
        started = false;
      }
      if (video.buffered.length) {
        const end = video.buffered.end(video.buffered.length - 1);
        if (document.hidden || end - video.currentTime > 60) video.currentTime = Math.max(0, end - 0.5);
      }
    };
    const open = () => {
      if (dead) return;
      clearTimeout(retry);
      setState(stage, 'connecting');
      queue = [];
      started = false;
      sourceBuffer = null;
      if (ws) {
        ws.onclose = null;
        ws.close();
      }
      mse = new MediaSource();
      video.src = URL.createObjectURL(mse);
      mse.addEventListener('sourceopen', () => {
        if (dead) return;
        ws = new WebSocket(url);
        ws.binaryType = 'arraybuffer';
        ws.onopen = () => log('mse connected');
        ws.onerror = () => schedule('WebSocket error');
        ws.onclose = () => schedule('WebSocket closed');
        ws.onmessage = (event) => {
          if (dead) return;
          const data = new Uint8Array(event.data);
          if (data[0] === 9) {
            const mime = new TextDecoder('utf-8').decode(data.slice(1));
            log('codec ' + mime);
            try {
              sourceBuffer = mse.addSourceBuffer('video/mp4; codecs="' + mime + '"');
              sourceBuffer.mode = 'segments';
              sourceBuffer.addEventListener('updateend', push);
            } catch (err) {
              schedule(String(err.message || err));
            }
            return;
          }
          if (!sourceBuffer) return;
          if (!started) {
            try { sourceBuffer.appendBuffer(event.data); started = true; } catch (err) { schedule(String(err.message || err)); }
            return;
          }
          queue.push(event.data);
          if (!sourceBuffer.updating) push();
        };
      }, { once: true });
    };
    open();
    return stop;
  };

  const startWebrtc = (video, url, stage) => {
    let dead = false;
    let pc = null;
    let retry = null;
    let stats = null;
    const stop = () => {
      dead = true;
      clearTimeout(retry);
      clearInterval(stats);
      if (pc) pc.close();
      pc = null;
      video.srcObject = null;
    };
    const schedule = (why) => {
      if (dead) return;
      showError(stage, why);
      clearTimeout(retry);
      retry = setTimeout(() => { if (!dead) open(); }, 3000);
    };
    const watchStats = (conn) => {
      clearInterval(stats);
      let last = null;
      stats = setInterval(async () => {
        if (conn !== pc) return;
        let bytes = 0;
        (await conn.getStats()).forEach((report) => {
          if (report.type === 'inbound-rtp') bytes += report.bytesReceived || 0;
        });
        const now = performance.now();
        const dt = now - (last ? last.t : now);
        if (last && dt > 0 && bytes >= last.bytes) {
          const mbps = ((bytes - last.bytes) * 8) / (dt * 1000);
          const rate = field(stage, 'rate');
          if (rate) {
            rate.textContent = mbps >= 1 ? mbps.toFixed(1) + ' Mb/s' : Math.round(mbps * 1000) + ' kb/s';
            rate.classList.remove('hidden');
          }
        }
        last = { bytes, t: now };
      }, 1000);
    };
    const open = async () => {
      if (dead) return;
      clearTimeout(retry);
      clearInterval(stats);
      if (pc) pc.close();
      setState(stage, 'connecting');
      const conn = new RTCPeerConnection({ iceServers: ICE });
      pc = conn;
      const media = new MediaStream();
      video.srcObject = media;
      conn.ontrack = (event) => {
        media.addTrack(event.track);
        log(event.track.kind + ' track');
      };
      conn.oniceconnectionstatechange = () => {
        if (conn !== pc || dead) return;
        const st = conn.iceConnectionState;
        log('ice ' + st);
        if (st === 'failed' || st === 'disconnected') schedule('Connection ' + st);
      };
      try {
        conn.addTransceiver('video', { direction: 'sendrecv' });
        conn.addTransceiver('audio', { direction: 'sendrecv' });
        await conn.setLocalDescription(await conn.createOffer());
        const res = await fetch(url, {
          method: 'POST',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
          body: new URLSearchParams({ data: btoa(conn.localDescription.sdp) }),
        });
        const body = (await res.text()).trim();
        if (!res.ok) throw new Error(body || res.statusText);
        await conn.setRemoteDescription({ type: 'answer', sdp: atob(body) });
        watchStats(conn);
      } catch (err) {
        schedule(String(err.message || err).trim());
      }
    };
    open();
    return stop;
  };

  const saveSnap = (video) => {
    if (!video.videoWidth) return;
    const canvas = document.createElement('canvas');
    canvas.width = video.videoWidth;
    canvas.height = video.videoHeight;
    canvas.getContext('2d').drawImage(video, 0, 0);
    const link = document.createElement('a');
    link.download = 'rtsptoweb-' + new Date().toISOString().replace(/[:.]/g, '-') + '.png';
    link.href = canvas.toDataURL('image/png');
    link.click();
  };

  const bindChrome = (stage, restart) => {
    const retry = field(stage, 'retry');
    if (retry) retry.onclick = restart;
    if (stage.dataset.chrome) return;
    stage.dataset.chrome = '1';
    const video = stage.querySelector('video');
    field(stage, 'full')?.addEventListener('click', () => {
      if (document.fullscreenElement) document.exitFullscreen();
      else stage.requestFullscreen?.();
    });
    field(stage, 'pip')?.addEventListener('click', () => {
      if (document.pictureInPictureElement) document.exitPictureInPicture();
      else video.requestPictureInPicture?.().catch((err) => log('pip: ' + err.message));
    });
    field(stage, 'snap')?.addEventListener('click', () => saveSnap(video));
    video.addEventListener('dblclick', () => field(stage, 'full')?.click());
  };

  const attachPlayback = (stage, uuid, channel, kind) => {
    const video = stage.querySelector('video');
    let stopPlayer = () => {};
    const unwatch = watchLive(video, stage);
    const run = () => {
      stopPlayer();
      if (kind === 'hls' || kind === 'hlsll') stopPlayer = startHls(video, mediaURL(uuid, channel, kind), kind === 'hlsll', stage);
      else if (kind === 'webrtc') stopPlayer = startWebrtc(video, mediaURL(uuid, channel, 'webrtc'), stage);
      else stopPlayer = startMse(video, mediaURL(uuid, channel, 'mse'), stage);
    };
    bindChrome(stage, run);
    run();
    return () => {
      stopPlayer();
      unwatch();
    };
  };

  const kindForPage = {
    play_hls: 'hls',
    play_hlsll: 'hlsll',
    play_mse: 'mse',
    play_webrtc: 'webrtc',
  };

  if (kindForPage[page] || page === 'play_all') {
    const uuid = document.body.dataset.uuid;
    const channel = document.body.dataset.channel;
    document.querySelectorAll('[data-stage]').forEach((stage) => {
      attachPlayback(stage, uuid, channel, stage.dataset.kind || kindForPage[page] || 'mse');
    });
    document.addEventListener('visibilitychange', () => {
      if (document.hidden) return;
      document.querySelectorAll('[data-stage]').forEach((stage) => {
        if (stage.dataset.state === 'error') field(stage, 'retry')?.click();
      });
    });
  }

  const showFlex = (el, on) => {
    if (!el) return;
    el.classList.toggle('hidden', !on);
    el.classList.toggle('flex', on);
  };

  async function api(method, path, payload) {
    const init = { method };
    if (payload != null) {
      init.headers = { 'Content-Type': 'application/json' };
      init.body = JSON.stringify(payload);
    }
    const res = await fetch(path, init);
    const text = await res.text();
    if (res.status === 401) throw new Error('Sign in is required.');
    try {
      const data = JSON.parse(text);
      if (!res.ok && data.status == null) return { status: 0, payload: text || res.statusText };
      return data;
    } catch {
      return { status: res.ok ? 1 : 0, payload: text || res.statusText };
    }
  }

  document.addEventListener('click', async (event) => {
    const ask = event.target.closest('[data-ask-delete]');
    const cancel = event.target.closest('[data-cancel-delete]');
    const confirm = event.target.closest('[data-confirm-delete]');
    if (ask) {
      const caption = ask.closest('figcaption');
      ask.closest('details').open = false;
      showFlex(caption.querySelector('[data-confirm]'), true);
    }
    if (cancel) {
      const caption = cancel.closest('figcaption');
      showFlex(caption.querySelector('[data-confirm]'), false);
      caption.querySelector('summary').focus();
    }
    if (!confirm) return;
    const card = confirm.closest('[data-uuid]');
    confirm.disabled = true;
    try {
      const data = await api('DELETE', '/stream/' + encodeURIComponent(card.dataset.uuid) + '/delete');
      if (data.status !== 1) throw new Error(typeof data.payload === 'string' ? data.payload : 'Delete failed');
      card.remove();
      const left = document.querySelectorAll('#stream-grid [data-uuid]').length;
      const count = document.querySelector('[data-stream-count]');
      if (count) count.textContent = String(left);
      if (!left) {
        document.getElementById('stream-grid')?.classList.add('hidden');
        const empty = document.getElementById('stream-empty');
        if (empty) empty.classList.remove('hidden');
      }
    } catch (err) {
      confirm.disabled = false;
      const box = confirm.closest('[data-confirm]');
      let note = box.querySelector('[data-delete-error]');
      if (!note) {
        note = document.createElement('span');
        note.dataset.deleteError = '';
        note.className = 'text-red-600';
        box.prepend(note);
      }
      note.textContent = err.message;
    }
  });

  const uuid = () => (crypto.randomUUID ? crypto.randomUUID() : 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (c) => {
    const n = crypto.getRandomValues(new Uint8Array(1))[0] & 15;
    return (c === 'x' ? n : (n & 3) | 8).toString(16);
  }));

  async function request(method, path, body) {
    const data = await api(method, path, body);
    if (data.status !== 1) throw new Error(data.payload || 'Request failed');
    return data.payload;
  }

  function credentials(box) {
    return {
      host: box.querySelector('[data-host]').value.trim(),
      user: box.querySelector('[data-user]').value,
      password: box.querySelector('[data-password]').value,
    };
  }

  function cameraControls(block, saved = {}) {
    const box = block.querySelector('[data-camera]');
    if (!box) return;
    const source = block.querySelector('[data-source]');
    const input = block.querySelector('[name=stream-url]');
    const hint = block.querySelector('.hint');
    source.add(new Option('ONVIF camera', 'onvif'));
    source.closest('label').after(box);
    const updateSource = () => {
      box.hidden = source.value !== 'onvif';
      box.querySelector('[data-host]').removeAttribute('aria-invalid');
      hint.hidden = !box.hidden;
      input.type = input.value.includes('@') ? 'password' : 'text';
    };
    source.onchange = updateSource;
    if (saved.host) source.value = 'onvif';
    updateSource();
    const note = box.querySelector('[role=status]');
    const host = box.querySelector('[data-host]');
    const cameras = box.querySelector('[data-cameras]');
    const profiles = box.querySelector('[data-profile]');
    host.value = saved.host || '';
    box.querySelector('[data-user]').value = saved.user || '';
    box.querySelector('[data-password]').value = saved.password || '';
    const reset = () => { profiles.hidden = true; profiles.replaceChildren(); };
    box.addEventListener('input', (event) => {
      if (event.target.matches('input')) reset();
    });
    cameras.onchange = () => {
      reset();
      host.value = cameras.value;
    };
    profiles.onchange = () => {
      if (!profiles.value) return;
      try {
        const url = new URL(profiles.value);
        if (!['rtsp:', 'rtsps:'].includes(url.protocol)) throw new Error();
        const { user, password } = credentials(box);
        url.username = user;
        url.password = password;
        input.type = password ? 'password' : 'text';
        input.value = url.href;
        input.setAttribute('aria-invalid', 'false');
        block.querySelector('[data-invalid]').textContent = '';
        note.textContent = 'Source URL updated. Save the stream to apply.';
      } catch {
        note.textContent = 'Invalid RTSP address.';
      }
    };
    box.onclick = async (event) => {
      const button = event.target.closest('button');
      if (!button) return;
      const discover = button.hasAttribute('data-discover');
      const select = discover ? cameras : profiles;
      select.hidden = true;
      select.replaceChildren(new Option(discover ? 'Choose a camera' : 'Choose a profile', ''));
      const addressError = box.querySelector('[data-address-error]');
      addressError.textContent = '';
      host.removeAttribute('aria-invalid');
      box.querySelectorAll('button').forEach((item) => { item.disabled = true; });
      note.textContent = discover ? 'Searching the local network…' : 'Loading profiles…';
      try {
        const params = credentials(box);
        if (!discover && !params.host) {
          host.setAttribute('aria-invalid', 'true');
          addressError.textContent = 'Enter the device address.';
          note.textContent = '';
          host.focus();
          return;
        }
        if (saved.host) {
          params.stream = document.body.dataset.uuid;
          params.channel = block.dataset.channel;
        }
        const items = discover ? await request('POST', '/onvif/discover', {}) :
          await request('POST', '/onvif/profiles', params);
        for (const item of items) {
          const value = discover ? item.xaddr || item.address : item.uri;
          if (value) select.add(new Option(item.name || item.token || value, value));
        }
        select.hidden = select.length === 1;
        note.textContent = select.hidden ?
          (discover ? 'No cameras found. Enter an address or search again.' : 'No playable profiles found.') : '';
        if (!select.hidden) select.focus();
      } catch (error) {
        note.textContent = /credentials|unauthorized|401/i.test(error.message) ?
          'Camera sign-in failed. Check the username and password and try again.' : error.message;
      } finally {
        box.querySelectorAll('button').forEach((item) => { item.disabled = false; });
      }
    };
  }

  function pushControls(block) {
    const box = block.querySelector('[data-push]');
    if (!box) return;
    box.hidden = false;
    const path = '/stream/' + encodeURIComponent(document.body.dataset.uuid) +
      '/channel/' + encodeURIComponent(block.dataset.channel) + '/push';
    const list = box.querySelector('[data-targets]');
    const note = box.querySelector('[role=status]');
    const refresh = async (action, body) => {
      box.inert = true;
      note.textContent = 'Loading…';
      try {
        if (action) await request(body ? 'POST' : 'DELETE', path + action, body);
        list.replaceChildren();
        const targets = await request('GET', path);
        for (const target of [...targets, null]) {
          const row = box.querySelector('template').content.firstElementChild.cloneNode(true);
          const input = row.querySelector('input');
          const audio = row.querySelector('select');
          const save = row.querySelector('[data-save]');
          if (target) {
            input.value = target.url;
            audio.value = target.audio;
            row.querySelector('p').textContent = [target.url, target.status.state, target.status.error].filter(Boolean).join(' · ');
            save.textContent = 'Update';
            const remove = row.querySelector('[data-delete]');
            remove.hidden = false;
            remove.onclick = () => {
              if (confirm('Delete this push target?')) refresh('/' + target.index + '/delete');
            };
          }
          save.onclick = () => refresh(target ? '/' + target.index + '/edit' : '/add',
            { url: input.value.trim(), audio: audio.value });
          list.append(row);
        }
        note.textContent = '';
      } catch (error) {
        note.textContent = error.message;
      } finally {
        box.inert = false;
      }
    };
    box.ontoggle = () => { if (box.open) refresh(); };
    box.querySelector('[data-refresh]').onclick = () => refresh();
  }

  document.querySelectorAll('img[data-poster]').forEach((image) => {
    image.addEventListener('error', () => image.remove());
    if (image.complete && !image.naturalWidth) image.remove();
  });

  const form = document.getElementById('stream-form');
  if (form) {
    const edit = page === 'edit_stream';
    const id = edit ? document.body.dataset.uuid : uuid();
    const settings = new WeakMap();
    const used = new Set();
    function addChannel() {
      const block = document.getElementById('channel-template').content.firstElementChild.cloneNode(true);
      document.getElementById('channels').append(block);
      return block;
    }
    if (edit) {
      api('GET', '/stream/' + encodeURIComponent(id) + '/info').then(({ status, payload }) => {
        if (status !== 1) throw new Error(payload);
        form.elements['stream-name'].value = payload.name || '';
        if (!Object.keys(payload.channels || {}).length) cameraControls(form.querySelector('.channel-form'));
        Object.entries(payload.channels || {}).forEach(([key, channel], i) => {
          const block = i ? addChannel() : form.querySelector('.channel-form');
          used.add(key);
          block.dataset.channel = key;
          block.querySelector('legend').textContent = 'Channel ' + key;
          block.querySelector('[name="stream-url"]').value = channel.url || '';
          block.querySelector('[name="stream-ondemand"]').value = channel.on_demand ? '1' : '0';
          block.querySelector('[name="debug"]').checked = !!channel.debug;
          cameraControls(block, channel.onvif);
          pushControls(block);
          const { status, viewers, bitrate, last_error, push, ...config } = channel;
          settings.set(block, config);
        });
        form.inert = false;
      }).catch((error) => {
        const note = document.getElementById('form-status');
        note.textContent = error.message;
        note.classList.remove('hidden');
      });
    }
    if (!edit) cameraControls(form.querySelector('.channel-form'));
    document.getElementById('add-channel').addEventListener('click', () => cameraControls(addChannel()));
    form.addEventListener('click', (event) => {
      const button = event.target.closest('[data-remove-channel]');
      if (button) button.closest('.channel-form').remove();
    });
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      const status = document.getElementById('form-status');
      const show = (message, ok) => {
        status.textContent = message;
        status.classList.remove('hidden', 'text-red-700', 'text-green-700');
        status.classList.add(ok ? 'text-green-700' : 'text-red-700');
      };
      const submit = form.querySelector('[type=submit]');
      if (submit.disabled) return;
      const channels = Object.create(null);
      let name = '';
      let missing = false;
      form.querySelectorAll('.channel-form').forEach((block, index) => {
        const url = block.querySelector('[name="stream-url"]').value.trim();
        const input = block.querySelector('[name="stream-url"]');
        const error = block.querySelector('[data-invalid]');
        let valid = false;
        try {
          const source = new URL(url);
          valid = !!source.hostname && ['rtsp:', 'rtsps:', 'rtmp:', 'rtmps:', 'srt:', 'dvrip:'].includes(source.protocol);
        } catch { /* Show the field error below. */ }
        input.setAttribute('aria-invalid', String(!valid));
        error.textContent = valid ? '' : 'Enter a valid source URL with a protocol and host.';
        if (!valid) missing = true;
        const nameInput = block.querySelector('[name="stream-name"]');
        if (nameInput) name = nameInput.value.trim();
        if (!block.hasAttribute('data-channel')) {
          while (used.has(String(index))) index++;
          block.dataset.channel = String(index);
          used.add(String(index));
        }
        channels[block.dataset.channel] = {
          ...settings.get(block),
          url,
          on_demand: block.querySelector('[name="stream-ondemand"]').value !== '0',
          debug: block.querySelector('[name="debug"]').checked,
        };
        const box = block.querySelector('[data-camera]');
        if (box && !box.hidden) {
          const camera = credentials(box);
          const host = box.querySelector('[data-host]');
          host.setAttribute('aria-invalid', String(!camera.host));
          box.querySelector('[data-address-error]').textContent = camera.host ? '' : 'Enter the device address.';
          if (!camera.host) missing = true;
          channels[block.dataset.channel].onvif = camera;
        } else if (box) {
          delete channels[block.dataset.channel].onvif;
        }
      });
      if (missing) {
        form.querySelector('[aria-invalid=true]').focus();
        return;
      }

      try {
        submit.disabled = true;
        show('Saving…', true);
        const path = edit ? '/stream/' + encodeURIComponent(id) + '/edit' : '/stream/' + encodeURIComponent(id) + '/add';
        const data = await api('POST', path, { name, channels });
        if (data.status !== 1) throw new Error(typeof data.payload === 'string' ? data.payload : 'Save failed');
        location.assign('/ui/stream/list');
      } catch (err) {
        submit.disabled = false;
        show(err.message, false);
      }
    });
  }

  const LAYOUT = {
    1: 'grid-cols-1 grid-rows-1',
    4: 'grid-cols-2 grid-rows-2',
    6: 'grid-cols-3 grid-rows-2',
    9: 'grid-cols-3 grid-rows-3',
    12: 'grid-cols-4 grid-rows-3',
    16: 'grid-cols-4 grid-rows-4',
    25: 'grid-cols-5 grid-rows-5',
    36: 'grid-cols-6 grid-rows-6',
    49: 'grid-cols-7 grid-rows-7',
  };
  const GRID_CLASSES = [
    'grid-cols-1', 'grid-cols-2', 'grid-cols-3', 'grid-cols-4', 'grid-cols-5', 'grid-cols-6', 'grid-cols-7',
    'grid-rows-1', 'grid-rows-2', 'grid-rows-3', 'grid-rows-4', 'grid-rows-5', 'grid-rows-6', 'grid-rows-7',
  ];
  const SIZES = [1, 4, 6, 9, 12, 16, 25, 36, 49];
  const MULTIVIEW_SIZES = [4, 6];
  const snapSize = (value, sizes = SIZES) => sizes.find((size) => size >= Number(value)) || 4;

  if (page === 'multiview' || page === 'fullscreenmulti') {
    const gridSizes = page === 'multiview' ? MULTIVIEW_SIZES : SIZES;
    const gridKey = page === 'multiview' ? 'multiviewPageGrid' : 'multiviewGrid';
    const grid = document.getElementById('grid');
    const picker = document.getElementById('picker');
    grid.parentElement.append(picker);
    const sizeSelect = document.getElementById('grid-size');
    const typeSelect = document.getElementById('player-type');
    const stops = new Map();
    let pickIndex = 0;

    const readPlayers = () => {
      try { return JSON.parse(localStorage.getItem('multiviewPlayers') || '{}') || {}; } catch { return {}; }
    };
    const writePlayers = (players) => localStorage.setItem('multiviewPlayers', JSON.stringify(players));
    const streamCatalog = () => {
      const out = {};
      document.querySelectorAll('#stream-catalog [data-uuid]').forEach((node) => {
        out[node.dataset.uuid] = {
          name: node.dataset.name || node.dataset.uuid,
          channels: [...node.querySelectorAll('[data-channel]')].map((item) => item.dataset.channel),
        };
      });
      return out;
    };

    const markCell = (cell, playing) => {
      const add = cell.querySelector('[data-add]');
      const remove = cell.querySelector('[data-remove]');
      add.classList.toggle('hidden', playing);
      add.classList.toggle('grid', !playing);
      remove.classList.toggle('hidden', !playing);
    };

    const makeCell = (index) => {
      const cell = document.createElement('div');
      cell.className = 'group relative min-h-0 min-w-0 overflow-hidden bg-slate-950';
      cell.dataset.index = String(index);
      cell.dataset.player = 'none';
      const video = document.createElement('video');
      video.className = 'absolute inset-0 size-full bg-slate-950 object-contain';
      video.autoplay = true;
      video.muted = true;
      video.playsInline = true;
      const add = document.createElement('button');
      add.type = 'button';
      add.dataset.add = '';
      add.className = 'absolute inset-0 grid place-items-center text-sm text-slate-400 hover:text-white';
      add.textContent = '+ Camera';
      const info = document.createElement('div');
      info.dataset.info = '';
      info.className = 'truncate';
      const tools = document.createElement('div');
      tools.className = 'cell-tools';
      tools.append(info);
      for (const [action, label] of [['retry', 'Retry'], ['replace', 'Replace'], ['remove', 'Clear']]) {
        const button = document.createElement('button');
        button.type = 'button';
        button.dataset[action] = '';
        button.textContent = label;
        tools.append(button);
      }
      cell.append(video, add, tools);
      return cell;
    };

    const stopCell = (index, forget) => {
      const key = String(index);
      const stop = stops.get(key);
      if (stop) stop();
      stops.delete(key);
      const cell = grid.querySelector('[data-index="' + key + '"]');
      if (cell) {
        cell.dataset.player = 'none';
        cell.dataset.uuid = '';
        cell.dataset.state = '';
        const info = cell.querySelector('[data-info]');
        if (info) info.textContent = '';
        const err = cell.querySelector('[data-error-text]');
        if (err) {
          err.textContent = '';
          err.classList.add('hidden');
        }
        const video = cell.querySelector('video');
        video.removeAttribute('src');
        video.srcObject = null;
        markCell(cell, false);
      }
      if (forget) {
        const players = readPlayers();
        delete players[key];
        writePlayers(players);
      }
    };

    const playCell = (index, id, channel, kind, remember) => {
      const key = String(index);
      const cell = grid.querySelector('[data-index="' + key + '"]');
      if (!cell) return;
      stopCell(key, false);
      const streams = streamCatalog();
      const name = streams[id] ? streams[id].name : id;
      cell.dataset.player = kind;
      cell.dataset.uuid = id;
      cell.querySelector('[data-info]').textContent = name + ' · ' + kind.toUpperCase() + ' · ch ' + channel;
      markCell(cell, true);
      stops.set(key, attachPlayback(cell, id, channel, kind));
      if (remember) {
        const players = readPlayers();
        players[key] = { uuid: id, channel: String(channel), playerType: kind };
        writePlayers(players);
      }
    };

    const restore = () => {
      const streams = streamCatalog();
      // An empty object still counts as "the user already chose a layout".
      if (localStorage.getItem('multiviewPlayers') != null) {
        const saved = readPlayers();
        Object.keys(saved).forEach((key) => {
          const item = saved[key];
          const stream = streams[item.uuid];
          const channel = String(item.channel);
          if (stream && stream.channels.includes(channel) && grid.querySelector('[data-index="' + key + '"]')) {
            playCell(key, item.uuid, channel, item.playerType || 'mse', false);
          } else {
            stopCell(key, true);
          }
        });
        return;
      }
      if (grid.dataset.fill !== '1') return;
      let index = 0;
      Object.keys(streams).forEach((id) => {
        if (!grid.querySelector('[data-index="' + index + '"]')) return;
        const channels = streams[id].channels;
        const channel = channels.includes('1') ? '1' : (channels[0] || '0');
        playCell(index, id, channel, 'mse', true);
        index += 1;
      });
    };

    const applyLayout = (count) => {
      GRID_CLASSES.forEach((name) => grid.classList.remove(name));
      LAYOUT[count].split(' ').forEach((name) => grid.classList.add(name));
    };

    const build = (count) => {
      const stack = count === 'stack';
      const size = stack ? 4 : snapSize(count, gridSizes);
      grid.classList.toggle('stack', stack);
      [...stops.keys()].forEach((key) => stopCell(key, false));
      grid.replaceChildren();
      applyLayout(size);
      for (let index = 0; index < size; index += 1) grid.append(makeCell(index));
      if (sizeSelect) sizeSelect.value = stack ? 'stack' : String(size);
      restore();
    };

    const preset = document.getElementById('preset');
    if (preset) {
      if (preset.dataset.queryGrid) localStorage.setItem(gridKey, String(snapSize(preset.dataset.queryGrid, gridSizes)));
      const presetGrid = Number(preset.dataset.grid || 0);
      if (presetGrid) localStorage.setItem(gridKey, String(snapSize(presetGrid, gridSizes)));
      const seeded = {};
      preset.querySelectorAll('[data-index]').forEach((node) => {
        seeded[node.dataset.index] = {
          uuid: node.dataset.uuid,
          channel: node.dataset.channel,
          playerType: node.dataset.type || 'mse',
        };
      });
      if (Object.keys(seeded).length) writePlayers(seeded);
    }

    const savedType = localStorage.getItem('defaultPlayer');
    if (typeSelect && savedType && [...typeSelect.options].some((option) => option.value === savedType)) typeSelect.value = savedType;
    typeSelect?.addEventListener('change', () => localStorage.setItem('defaultPlayer', typeSelect.value));
    sizeSelect?.addEventListener('change', () => {
      localStorage.setItem(gridKey, sizeSelect.value);
      build(sizeSelect.value);
    });
    document.getElementById('grid-fullscreen')?.addEventListener('click', () => {
      if (document.fullscreenElement) document.exitFullscreen();
      else grid.parentElement.requestFullscreen?.();
    });
    picker?.querySelector('[data-picker-close]')?.addEventListener('click', () => picker.classList.add('hidden'));
    picker?.addEventListener('click', (event) => {
      if (event.target === picker) picker.classList.add('hidden');
      const choice = event.target.closest('[data-pick]');
      if (!choice) return;
      playCell(pickIndex, choice.dataset.uuid, choice.dataset.channel, typeSelect.value || 'mse', true);
      picker.classList.add('hidden');
    });
    grid.addEventListener('click', (event) => {
      const add = event.target.closest('[data-add], [data-replace]');
      const remove = event.target.closest('[data-remove]');
      if (add) {
        pickIndex = add.closest('[data-index]').dataset.index;
        picker.classList.remove('hidden');
        picker.querySelector('button').focus();
      }
      if (remove) stopCell(remove.closest('[data-index]').dataset.index, true);
    });
    grid.addEventListener('dblclick', (event) => {
      const cell = event.target.closest('[data-index]');
      if (!cell || cell.dataset.player === 'none') return;
      if (document.fullscreenElement === cell) document.exitFullscreen();
      else cell.requestFullscreen?.();
    });

    build(localStorage.getItem(gridKey) || (matchMedia('(orientation: portrait)').matches ? 'stack' : grid.dataset.defaultGrid));
  }
})();
