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

  const STATES = {
    connecting: { dot: 'bg-amber-400', text: 'CONNECTING', ice: 'bg-amber-50 text-amber-700', nav: 'bg-amber-400' },
    live: { dot: 'bg-red-500 animate-pulse', text: 'LIVE', ice: 'bg-green-50 text-green-700', nav: 'bg-green-500' },
    error: { dot: 'bg-slate-400', text: 'OFFLINE', ice: 'bg-red-50 text-red-700', nav: 'bg-red-500' },
  };

  const field = (stage, name) => stage.querySelector('[data-' + name + ']') || stage.parentElement?.querySelector('[data-' + name + ']');

  const setState = (stage, state) => {
    const s = STATES[state];
    if (!s) return;
    stage.dataset.state = state;
    const dot = stage.querySelector('[data-badge-dot]');
    if (dot) dot.className = 'size-1.5 rounded-full ' + s.dot;
    const text = stage.querySelector('[data-badge-text]');
    if (text) text.textContent = s.text;
    const ice = field(stage, 'ice');
    if (ice) {
      ice.className = 'rounded-md px-2 py-1 text-xs font-medium ' + s.ice;
      if (state === 'error') ice.textContent = 'offline';
      if (state === 'connecting') ice.textContent = 'connecting';
    }
    const nav = document.getElementById('nav-dot');
    if (nav && document.querySelectorAll('[data-stage]').length === 1) {
      nav.className = 'size-2 shrink-0 rounded-full ' + s.nav;
    }
  };

  const showError = (stage, message) => {
    const title = stage.querySelector('[data-error-title]');
    const text = field(stage, 'error-text');
    if (title) title.textContent = /maximum number of viewers/.test(message) ? 'Too many viewers' : "Can't reach the camera";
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
    const base = '/stream/' + encodeURIComponent(uuid) + '/channel/' + encodeURIComponent(channel);
    if (kind === 'hls') return base + '/hls/live/index.m3u8';
    if (kind === 'hlsll') return base + '/hlsll/live/index.m3u8';
    if (kind === 'webrtc') return base + '/webrtc?uuid=' + encodeURIComponent(uuid) + '&channel=' + encodeURIComponent(channel);
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    return proto + '//' + location.host + base + '/mse?uuid=' + encodeURIComponent(uuid) + '&channel=' + encodeURIComponent(channel);
  };

  const watchLive = (video, stage) => {
    const onLive = () => {
      if (stage.dataset.state === 'error') return;
      setState(stage, 'live');
      const ice = field(stage, 'ice');
      if (ice && ice.textContent === 'connecting') ice.textContent = 'live';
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
    video.addEventListener('playing', onLive);
    video.addEventListener('loadeddata', onLive);
    video.addEventListener('resize', onResize);
    video.addEventListener('pause', onPause);
    return () => {
      video.removeEventListener('playing', onLive);
      video.removeEventListener('loadeddata', onLive);
      video.removeEventListener('resize', onResize);
      video.removeEventListener('pause', onPause);
    };
  };

  const startHls = (video, url, lowLatency, stage) => {
    let dead = false;
    let hls = null;
    let retry = null;
    const stop = () => {
      dead = true;
      clearTimeout(retry);
      if (hls) hls.destroy();
      hls = null;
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
    const open = () => {
      if (dead) return;
      setState(stage, 'connecting');
      if (hls) hls.destroy();
      hls = null;
      video.onerror = () => schedule(video.error ? 'Video error ' + video.error.code : 'Video error');
      if (video.canPlayType('application/vnd.apple.mpegurl')) {
        // The native player needs the master playlist. A bare media
        // playlist has no CODECS, and Safari will not pick HEVC from it.
        video.src = url.replace(/\/hls\/live\/index\.m3u8(?=\?|$)/, '/hls/live/master.m3u8');
        return;
      }
      if (window.Hls && Hls.isSupported()) {
        hls = new Hls({ manifestLoadingTimeOut: 60000, lowLatencyMode: lowLatency });
        hls.loadSource(url);
        hls.attachMedia(video);
        hls.on(Hls.Events.ERROR, (_event, data) => {
          if (data && data.fatal) schedule(data.details || 'HLS error');
        });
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
    // Chrome has MediaSource and appends as soon as a fragment arrives.
    // ManagedMediaSource.streaming starts false, and startstreaming may
    // not fire until something has been appended. Append until a real
    // endstreaming event says to stop.
    let streaming = true;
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
      if (dead || !sourceBuffer || sourceBuffer.updating || !streaming) return;
      // Drop media the viewer has already played. Safari stops the
      // stream once the source buffer hits its quota.
      if (sourceBuffer.buffered.length && video.currentTime - sourceBuffer.buffered.start(0) > 30) {
        try { sourceBuffer.remove(0, Math.max(0, video.currentTime - 10)); } catch (err) { schedule(String(err.message || err)); }
        return;
      }
      if (queue.length) {
        const packet = queue.shift();
        try { sourceBuffer.appendBuffer(packet); started = true; } catch (err) {
          if (err && err.name === 'QuotaExceededError' && sourceBuffer.buffered.length) {
            try { sourceBuffer.remove(0, Math.max(0, video.currentTime - 2)); } catch (e2) { schedule(String(e2.message || e2)); }
            return;
          }
          schedule(String(err.message || err));
          return;
        }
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
      streaming = true;
      sourceBuffer = null;
      if (ws) {
        ws.onclose = null;
        ws.close();
      }
      // iOS 17.1 has ManagedMediaSource and no MediaSource. Remote
      // playback has to be off before the object URL is attached, or
      // Safari never opens the source.
      const MS = window.ManagedMediaSource || window.MediaSource;
      if (!MS) {
        schedule('This browser cannot play MSE');
        return;
      }
      if (window.ManagedMediaSource) video.disableRemotePlayback = true;
      mse = new MS();
      if ('onstartstreaming' in mse && 'onendstreaming' in mse) {
        mse.addEventListener('startstreaming', () => { streaming = true; push(); });
        mse.addEventListener('endstreaming', () => { streaming = false; });
      }
      video.src = URL.createObjectURL(mse);
      const played = video.play?.();
      if (played && typeof played.catch === 'function') played.catch(() => {});
      // Safari can refuse hvc1.1.6.L150 and still accept the same codec
      // as another video/mp4 type. A refusal of that exact string does
      // not drop the stream when one of those types is supported.
      const videoMP4 = (mime) => {
        const exact = 'video/mp4; codecs="' + mime + '"';
        const types = [exact];
        const hevc = 'hvc1.1.6.L150';
        if (mime.indexOf(hevc) !== -1) {
          ['hvc1.1.6.L150.B0', 'hvc1.1.6.L153.B0', 'hvc1', 'hev1.1.6.L150', 'hev1.1.6.L150.B0'].forEach((next) => {
            types.push('video/mp4; codecs="' + mime.replace(hevc, next) + '"');
          });
        }
        if (typeof MS.isTypeSupported !== 'function') return exact;
        for (let i = 0; i < types.length; i += 1) {
          if (MS.isTypeSupported(types[i])) return types[i];
        }
        return '';
      };
      const useCodec = (mime) => {
        log('codec ' + mime);
        const type = videoMP4(mime);
        if (!type) {
          schedule('video/mp4; codecs="' + mime + '"');
          return;
        }
        try {
          sourceBuffer = mse.addSourceBuffer(type);
          sourceBuffer.mode = 'segments';
          sourceBuffer.addEventListener('updateend', push);
        } catch (err) {
          schedule(String(err.message || err));
        }
      };
      mse.addEventListener('sourceopen', () => {
        if (dead) return;
        ws = new WebSocket(url);
        ws.binaryType = 'arraybuffer';
        ws.onopen = () => log('mse connected');
        ws.onerror = () => schedule('WebSocket error');
        ws.onclose = () => schedule('WebSocket closed');
        ws.onmessage = (event) => {
          if (dead) return;
          if (typeof event.data === 'string') {
            useCodec(event.data);
            return;
          }
          const data = new Uint8Array(event.data);
          if (data[0] === 9) {
            useCodec(new TextDecoder('utf-8').decode(data.slice(1)));
            return;
          }
          if (!sourceBuffer) return;
          if (!streaming) {
            queue.push(event.data);
            return;
          }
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
  if (globalThis.__RTSPTOWEB_TEST__) globalThis.__RTSPTOWEB_TEST__.startMse = startMse;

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
        const ice = field(stage, 'ice');
        if (ice && stage.dataset.state !== 'error') ice.textContent = st;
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
    if (stage.dataset.chrome) return;
    stage.dataset.chrome = '1';
    const video = stage.querySelector('video');
    stage.querySelector('[data-retry]')?.addEventListener('click', restart);
    stage.querySelector('[data-full]')?.addEventListener('click', () => {
      if (document.fullscreenElement) document.exitFullscreen();
      else stage.requestFullscreen?.();
    });
    stage.querySelector('[data-pip]')?.addEventListener('click', () => {
      if (document.pictureInPictureElement) document.exitPictureInPicture();
      else video.requestPictureInPicture?.().catch((err) => log('pip: ' + err.message));
    });
    stage.querySelector('[data-snap]')?.addEventListener('click', () => saveSnap(video));
    video.addEventListener('dblclick', () => stage.querySelector('[data-full]')?.click());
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
        if (stage.dataset.state === 'error') stage.querySelector('[data-retry]')?.click();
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
      showFlex(caption.querySelector('[data-actions]'), false);
      showFlex(caption.querySelector('[data-confirm]'), true);
    }
    if (cancel) {
      const caption = cancel.closest('figcaption');
      showFlex(caption.querySelector('[data-confirm]'), false);
      showFlex(caption.querySelector('[data-actions]'), true);
    }
    if (!confirm) return;
    const card = confirm.closest('[data-uuid]');
    confirm.disabled = true;
    try {
      const data = await api('GET', '/stream/' + encodeURIComponent(card.dataset.uuid) + '/delete');
      if (data.status !== 1) throw new Error(typeof data.payload === 'string' ? data.payload : 'Delete failed');
      card.remove();
      const left = document.querySelectorAll('#stream-grid [data-uuid]').length;
      const count = document.querySelector('[data-stream-count]');
      if (count) count.textContent = left + (left === 1 ? ' stream' : ' streams');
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

  const form = document.getElementById('stream-form');
  if (form) {
    document.getElementById('add-channel')?.addEventListener('click', () => {
      document.getElementById('channels').append(document.getElementById('channel-template').content.cloneNode(true));
    });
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
      const channels = {};
      let name = '';
      let missing = false;
      form.querySelectorAll('.channel-form').forEach((block, index) => {
        const url = block.querySelector('[name="stream-url"]').value.trim();
        if (!url) missing = true;
        const nameInput = block.querySelector('[name="stream-name"]');
        if (nameInput) name = nameInput.value.trim();
        channels[String(index)] = {
          url,
          on_demand: block.querySelector('[name="stream-ondemand"]').value !== '0',
          debug: block.querySelector('[name="debug"]').checked,
        };
      });
      if (missing) {
        show('Enter an RTSP URL for every channel.', false);
        return;
      }
      const edit = form.dataset.mode === 'edit';
      const id = edit ? document.body.dataset.uuid : uuid();
      try {
        const data = await api('POST', '/stream/' + encodeURIComponent(id) + (edit ? '/edit' : '/add'), { name, channels });
        if (data.status !== 1) throw new Error(typeof data.payload === 'string' ? data.payload : 'Save failed');
        location.assign('/pages/stream/list');
      } catch (err) {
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
      add.textContent = 'Add';
      const info = document.createElement('div');
      info.dataset.info = '';
      info.className = 'pointer-events-none absolute bottom-2 left-2 right-16 truncate rounded-md bg-white/90 px-2 py-1 text-xs font-medium text-slate-900 opacity-0 transition group-hover:opacity-100';
      const err = document.createElement('p');
      err.dataset.errorText = '';
      err.className = 'pointer-events-none absolute inset-x-2 top-2 hidden text-center font-mono text-[11px] text-red-400';
      const remove = document.createElement('button');
      remove.type = 'button';
      remove.dataset.remove = '';
      remove.className = 'absolute right-2 top-2 hidden rounded-md bg-white/90 px-2 py-1 text-xs font-medium text-slate-700 shadow-sm hover:bg-white';
      remove.textContent = 'Remove';
      cell.append(video, add, info, err, remove);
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
      const size = snapSize(count, gridSizes);
      [...stops.keys()].forEach((key) => stopCell(key, false));
      grid.replaceChildren();
      applyLayout(size);
      for (let index = 0; index < size; index += 1) grid.append(makeCell(index));
      localStorage.setItem(gridKey, String(size));
      if (sizeSelect) sizeSelect.value = String(size);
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
    sizeSelect?.addEventListener('change', () => build(sizeSelect.value));
    document.getElementById('grid-fullscreen')?.addEventListener('click', () => {
      if (document.fullscreenElement) document.exitFullscreen();
      else grid.requestFullscreen?.();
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
      const add = event.target.closest('[data-add]');
      const remove = event.target.closest('[data-remove]');
      if (add) {
        pickIndex = add.closest('[data-index]').dataset.index;
        picker.classList.remove('hidden');
      }
      if (remove) stopCell(remove.closest('[data-index]').dataset.index, true);
    });
    grid.addEventListener('dblclick', (event) => {
      const cell = event.target.closest('[data-index]');
      if (!cell || cell.dataset.player === 'none') return;
      if (document.fullscreenElement === cell) document.exitFullscreen();
      else cell.requestFullscreen?.();
    });

    build(localStorage.getItem(gridKey) || grid.dataset.defaultGrid || 4);
  }
})();
