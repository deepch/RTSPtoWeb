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
  const urls = document.body.dataset.stun.trim().split(/\s+/).filter(Boolean);
  const ICE = urls.length ? [{ urls }] : [];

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
  const theme = document.getElementById('theme');
  const applyTheme = (dark) => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light';
    theme.setAttribute('aria-pressed', String(dark));
  };
  if (theme) {
    applyTheme(document.documentElement.dataset.theme === 'dark');
    theme.onclick = () => {
      applyTheme(theme.getAttribute('aria-pressed') !== 'true');
      try { localStorage.setItem('cameraTheme', document.documentElement.dataset.theme); } catch {}
    };
    window.addEventListener('storage', (event) => {
      if (event.key === 'cameraTheme') applyTheme(event.newValue === 'dark');
    });
  }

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
    if (stage.matches('.tile')) {
      if (state === 'connecting' || state === 'reconnecting') stage.setAttribute('aria-busy','true');
      else stage.removeAttribute('aria-busy');
    }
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
    if (stage.matches('.tile')) field(stage, 'badge-text').textContent = message;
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
      if (['error', 'paused'].includes(stage.dataset.state)) return;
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
    // Attribute-only autoplay can pause a sibling when a tile expands.
    const playTile = () => video.play().catch(() => {});
    if (stage.matches('.tile')) video.addEventListener('loadedmetadata', playTile);
    video.addEventListener('playing', firstFrame);
    video.addEventListener('loadeddata', firstFrame);
    video.addEventListener('resize', onResize);
    video.addEventListener('pause', onPause);
    return () => {
      if (frame) video.cancelVideoFrameCallback(frame);
      video.removeEventListener('loadedmetadata', playTile);
      video.removeEventListener('playing', firstFrame);
      video.removeEventListener('loadeddata', firstFrame);
      video.removeEventListener('resize', onResize);
      video.removeEventListener('pause', onPause);
    };
  };

  const startHls = (video, url, lowLatency, stage, schedule) => {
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
    const stop = () => {
      dead = true;
      video.removeEventListener('waiting', waiting);
      video.removeEventListener('pause', clear);
      video.removeEventListener('ended', clear);
      clear();
      if (hls) hls.destroy();
      hls = null;
      video.onerror = null;
      video.removeAttribute('src');
      video.load();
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
        const current = hls;
        hls.loadSource(url);
        hls.attachMedia(video);
        hls.on(Hls.Events.ERROR, (_event, data) => {
          if (hls === current && data && (data.fatal || [401,403].includes(data.response?.code))) schedule('HLS error', data.response?.code);
        });
        return;
      }
      if (video.canPlayType('application/vnd.apple.mpegurl')) {
        video.src = url;
        return;
      }
      queueMicrotask(() => schedule('This browser cannot play HLS', 415));
    };
    open();
    return stop;
  };

  const startMse = (video, url, stage, schedule) => {
    let dead = false;
    let ws = null;
    let mse = null;
    let sourceBuffer = null;
    let queue = [];
    let started = false;
    let blob, events;
    const disconnect = () => {
      events?.abort();
      if (ws) {
        ws.onopen = ws.onmessage = ws.onerror = ws.onclose = null;
        ws.close();
      }
      ws = null;
      if (blob) URL.revokeObjectURL(blob);
      blob = null;
      queue = [];
      sourceBuffer = null;
      mse = null;
    };
    const stop = () => {
      dead = true;
      disconnect();
      video.onerror = null;
      video.removeAttribute('src');
      video.load();
    };
    const push = () => {
      if (dead || !sourceBuffer || sourceBuffer.updating) return;
      if (queue.length) {
        const packet = queue.shift();
        try { sourceBuffer.appendBuffer(packet); } catch (err) { schedule('Media buffer error'); return; }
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
      setState(stage, 'connecting');
      disconnect();
      started = false;
      mse = new MediaSource();
      events = new AbortController();
      const { signal } = events;
      blob = URL.createObjectURL(mse);
      video.src = blob;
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
              sourceBuffer.addEventListener('updateend', push, { signal });
            } catch (err) {
              schedule('Media buffer error');
            }
            return;
          }
          if (!sourceBuffer) return;
          if (!started) {
            try { sourceBuffer.appendBuffer(event.data); started = true; } catch (err) { schedule('Media buffer error'); }
            return;
          }
          if (queue.length >= 512) return schedule('Buffer full');
          queue.push(event.data);
          if (!sourceBuffer.updating) push();
        };
      }, { once: true, signal });
    };
    open();
    return stop;
  };

  // Signaling sends one offer without trickle ICE. Give STUN and TURN a
  // chance to supply candidates, but do not stall on an unreachable server.
  const gatherICE = (conn, signal) => new Promise(resolve => {
    if (signal.aborted || conn.iceGatheringState === 'complete') return resolve();
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      conn.removeEventListener('icegatheringstatechange', changed);
      resolve();
    };
    const changed = () => {
      if (conn.iceGatheringState === 'complete') done();
    };
    const timer = setTimeout(done, 2500);
    conn.addEventListener('icegatheringstatechange', changed);
    signal.addEventListener('abort', done);
  });

  const startWebrtc = (video, url, stage, schedule) => {
    let dead = false;
    let pc = null;
    let stats = null;
    let request;
    const disconnect = () => {
      request?.abort();
      if (pc) {
        pc.ontrack = pc.oniceconnectionstatechange = null;
        pc.close();
      }
      pc = null;
      video.srcObject?.getTracks().forEach(track => track.stop());
      video.srcObject = null;
    };
    const stop = () => {
      dead = true;
      clearInterval(stats);
      disconnect();
    };
    const watchStats = (conn) => {
      clearInterval(stats);
      let last = null;
      stats = setInterval(async () => {
        if (conn !== pc) return;
        let bytes = 0;
        const reports = await conn.getStats().catch(() => null);
        if (!reports || conn !== pc) return;
        reports.forEach((report) => {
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
      clearInterval(stats);
      disconnect();
      request = new AbortController();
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
        if (conn !== pc) return;
        await gatherICE(conn, request.signal);
        if (conn !== pc) return;
        const res = await fetch(url, {
          signal: request.signal,
          method: 'POST',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
          body: new URLSearchParams({ data: btoa(conn.localDescription.sdp) }),
        });
        const body = (await res.text()).trim();
        if (conn !== pc) return;
        if (!res.ok) return schedule('Signaling failed', res.status);
        await conn.setRemoteDescription({ type: 'answer', sdp: atob(body) });
        if (conn === pc) watchStats(conn);
      } catch (err) {
        if (conn === pc) schedule('Negotiation failed');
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
    if (stage.matches('.tile') || stage.dataset.chrome) return;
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

  const attachPlayback = (stage, uuid, channel, kind, alternate) => {
    const preferred = channel;
    const video = stage.querySelector('video');
    let dispose, timer, watchdog, probe;
    let attempts = 0;
    let generation = 0;
    const unwatch = watchLive(video, stage);
    const cancel = () => {
      generation++;
      clearTimeout(timer);
      clearInterval(watchdog);
      probe?.abort();
      dispose?.();
      dispose = null;
    };
    const run = () => {
      cancel();
      const id = generation;
      stage.dataset.channelPlaying = channel;
      const url = mediaURL(uuid, channel, kind);
      let last = performance.now(), progress = 0, stable = last;
      let position = 0;
      const fail = async (reason, status) => {
        if (generation !== id) return;
        cancel();
        const pending = generation;
        showError(stage, reason);
        if (!status) {
          probe = new AbortController();
          const access = new URL(url, location.href);
          access.protocol = location.protocol;
          access.pathname = access.pathname.replace(/(mse|webrtc|hls(ll)?\/live\/index.m3u8)$/, 'access/' + kind);
          try {
            status = (await fetch(access, { method: 'HEAD', cache: 'no-store',
              signal: AbortSignal.any([probe.signal, AbortSignal.timeout(5000)]) })).status;
          } catch {}
        }
        if (pending !== generation) return;
        if (status === 415) return showError(stage, reason);
        if (status === 401 || status === 403) return showError(stage, 'Access denied');
        if (alternate) channel = channel === preferred ? alternate : preferred;
        const seconds = Math.ceil((0.5 + Math.random() * 0.5) * Math.min(30, 2 ** Math.min(++attempts, 5)));
        showError(stage, reason + ' · Retry in ' + seconds + 's');
        timer = setTimeout(run, seconds * 1000);
      };
      watchdog = setInterval(() => {
        const now = performance.now();
        const frames = video.getVideoPlaybackQuality?.().totalVideoFrames || video.currentTime;
        if (frames !== progress && video.currentTime !== position) {
          position = video.currentTime;
          progress = frames;
          last = now;
          if (now - stable > 15000 && stage.dataset.state === 'live') attempts = 0;
        } else {
          stable = now;
          if (now - last > (stage.dataset.state === 'live' ? 12000 : 35000)) fail('Playback stalled');
        }
      }, 1000);
      try {
        if (kind === 'hls' || kind === 'hlsll') dispose = startHls(video, url, kind === 'hlsll', stage, fail);
        else if (kind === 'webrtc') dispose = startWebrtc(video, url, stage, fail);
        else dispose = startMse(video, url, stage, fail);
      } catch { fail('Playback unavailable'); }
    };
    const pause = field(stage, 'pause');
    const restart = () => {
      attempts = 0;
      channel = preferred;
      if (pause) pause.textContent = 'Pause';
      run();
    };
    if (pause) pause.onclick = () => {
      if (stage.dataset.state === 'paused') return restart();
      cancel();
      setState(stage, 'paused');
      pause.textContent = 'Resume';
    };
    bindChrome(stage, restart);
    if (stage.dataset.state === 'paused') pause.textContent = 'Resume';
    else restart();
    return () => {
      if (pause) pause.onclick = null;
      unwatch();
      cancel();
      stage.removeAttribute('aria-busy');
      const retry = field(stage, 'retry');
      if (retry) retry.onclick = null;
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
      const start = () => attachPlayback(stage, uuid, channel, stage.dataset.kind || kindForPage[page] || 'mse');
      let stop = start();
      window.addEventListener('pagehide', () => stop());
      window.addEventListener('pageshow', event => { if (event.persisted) stop = start(); });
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

  const cameraSort = document.getElementById('camera-sort');
  if (cameraSort) {
    const grid = document.getElementById('stream-grid');
    const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
    const sortCards = () => {
      const byName = cameraSort.value.startsWith('name');
      const sign = cameraSort.value.endsWith('-desc') ? -1 : 1;
      const cards = Array.from(grid.children, card => ({
        card, id: card.dataset.uuid, name: card.querySelector('.caption a').textContent,
      }));
      cards.sort((a, b) => {
        const name = byName ? collator.compare(a.name, b.name) : 0;
        return sign * (name || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
      });
      // Keep iframe sessions alive. Older browsers can reorder visually only.
      cards.forEach(({ card }, i) => {
        if (!grid.moveBefore) card.style.order = i;
        else if (grid.children[i] !== card) grid.moveBefore(card, grid.children[i]);
      });
    };
    try {
      const saved = localStorage.getItem('cameraSort');
      if ([...cameraSort.options].some(option => option.value === saved)) cameraSort.value = saved;
    } catch {}
    sortCards();
    cameraSort.onchange = () => {
      sortCards();
      try { localStorage.setItem('cameraSort', cameraSort.value); } catch {}
    };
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
      if (left < 2) cameraSort?.remove();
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

  function cameraControls(block, saved = {}, channel = {}) {
    const advanced = block.querySelector('[data-advanced]');
    const urlField = block.querySelector('[name=stream-url]');
    const refresh = () => {
      const url = urlField.value.trim();
      advanced.hidden = !!url && !/^rtsps?:/i.test(url);
      block.querySelector('[data-tls]').hidden = !/^rtsps:/i.test(url);
    };
    urlField.addEventListener('input', refresh);
    refresh();
    const populate = (values) => {
      advanced.querySelectorAll('input').forEach((field) => {
        if (field.type === 'checkbox') field.checked = field.disabled || !!values[field.name];
        else field.value = values[field.name] || '';
      });
    };
    populate(channel);
    const debug = block.querySelector('[name=debug]');
    debug.checked = debug.disabled || !!channel.debug;
    advanced.querySelector('button').onclick = () => {
      populate({});
      if (!debug.disabled) debug.checked = false;
    };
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
        input.dispatchEvent(new Event('input'));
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
          cameraControls(block, channel.onvif, channel);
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
      for (const field of form.querySelectorAll('[data-advanced]:not([hidden]) input')) {
        if (!field.checkValidity()) {
          field.closest('details').open = true;
          field.reportValidity();
          return;
        }
      }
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
        };
        const advanced = block.querySelector('[data-advanced]');
        if (!advanced.hidden) {
          const config = channels[block.dataset.channel];
          advanced.querySelectorAll('input:enabled').forEach((field) => {
            config[field.name] = field.type === 'checkbox' ? field.checked : Number(field.value);
          });
        }
        const debug = block.querySelector('[name=debug]');
        if (!debug.disabled) channels[block.dataset.channel].debug = debug.checked;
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

  if (document.getElementById('grid')) initWall(attachPlayback);
})();
