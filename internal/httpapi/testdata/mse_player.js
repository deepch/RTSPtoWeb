// Exercises startMse. Run with: node mse_player.js <path-to-app.js>
const fs = require('fs');
const vm = require('vm');

const appPath = process.argv[2];
if (!appPath) {
  console.error('usage: node mse_player.js web/static/js/app.js');
  process.exit(2);
}

const fail = (msg) => {
  console.error(msg);
  process.exit(1);
};

global.window = global;
global.document = {
  body: { dataset: {} },
  documentElement: { dataset: {} },
  addEventListener() {},
  removeEventListener() {},
  getElementById() { return null; },
  querySelector() { return null; },
  querySelectorAll() { return []; },
  hidden: false,
};
global.location = { search: '', protocol: 'http:', host: 'localhost' };
global.localStorage = { getItem() { return null; }, setItem() {} };
global.URL.createObjectURL = () => 'blob:mse';
global.URL.revokeObjectURL = () => {};

global.__RTSPTOWEB_TEST__ = {};
vm.runInThisContext(fs.readFileSync(appPath, 'utf8'), { filename: appPath });
const startMse = global.__RTSPTOWEB_TEST__.startMse;
if (typeof startMse !== 'function') fail('startMse was not exported');

function stage() {
  return { dataset: {}, querySelector() { return null; }, parentElement: null };
}

function video() {
  const order = [];
  const el = {
    order,
    buffered: { length: 0, start() { return 0; }, end() { return 0; } },
    currentTime: 0,
    onerror: null,
    removeAttribute() {},
    load() {},
    play() { order.push('play'); return Promise.resolve(); },
    addEventListener() {},
  };
  let src = '';
  let remote = false;
  Object.defineProperty(el, 'disableRemotePlayback', {
    configurable: true,
    get() { return remote; },
    set(v) { remote = v; order.push('disable'); },
  });
  Object.defineProperty(el, 'src', {
    configurable: true,
    get() { return src; },
    set(v) { src = v; order.push('src'); },
  });
  return el;
}

function sourceBuffer() {
  const sb = {
    mode: '',
    updating: false,
    buffered: {
      length: 0,
      start() { return 0; },
      end() { return 0; },
    },
    appends: [],
    removes: [],
    listeners: {},
    appendBuffer(data) { this.appends.push(data); this.updating = true; },
    remove(from, to) { this.removes.push([from, to]); this.updating = true; },
    addEventListener(type, fn) { this.listeners[type] = fn; },
  };
  return sb;
}

function eventSource(Ctor) {
  const es = new Ctor();
  es.listeners = {};
  es.addEventListener = (type, fn) => {
    (es.listeners[type] = es.listeners[type] || []).push(fn);
  };
  es.dispatch = (type) => {
    for (const fn of es.listeners[type] || []) fn();
  };
  es.endOfStream = () => { es.ended = true; };
  es.buffers = [];
  es.addSourceBuffer = (mime) => {
    const sb = sourceBuffer();
    es.buffers.push({ mime, sb });
    return sb;
  };
  return es;
}

function websocket() {
  function WS(url) {
    this.url = url;
    this.binaryType = '';
    this.closed = false;
    WS.latest = this;
  }
  WS.prototype.close = function () { this.closed = true; };
  return WS;
}

function before(order, a, b) {
  const ia = order.indexOf(a);
  const ib = order.indexOf(b);
  if (ia < 0 || ib < 0 || ia > ib) fail('order ' + order.join(',') + ' wanted ' + a + ' before ' + b);
}

// ManagedMediaSource: remote playback off before src, type check before
// the buffer, both codec forms, trim, and the socket stays open.
{
  const supported = [];
  function ManagedMediaSource() {}
  ManagedMediaSource.isTypeSupported = (mime) => { supported.push(mime); return true; };
  ManagedMediaSource.prototype.onstartstreaming = null;
  ManagedMediaSource.prototype.onendstreaming = null;
  global.ManagedMediaSource = ManagedMediaSource;
  global.MediaSource = function MediaSource() { fail('Chrome MediaSource used while ManagedMediaSource exists'); };
  global.WebSocket = websocket();

  let made = null;
  const Orig = global.ManagedMediaSource;
  global.ManagedMediaSource = function Managed() {
    made = eventSource(Orig);
    return made;
  };
  global.ManagedMediaSource.isTypeSupported = Orig.isTypeSupported;
  global.ManagedMediaSource.prototype = Orig.prototype;

  const v = video();
  startMse(v, 'ws://localhost/mse', stage());
  before(v.order, 'disable', 'src');
  before(v.order, 'src', 'play');
  if (!v.disableRemotePlayback) fail('disableRemotePlayback was not set');
  if (!made) fail('ManagedMediaSource was not constructed');
  made.dispatch('sourceopen');
  const ws = global.WebSocket.latest;
  if (!ws) fail('websocket was not opened');
  ws.onmessage({ data: 'hvc1.1.6.L120.B0' });
  if (supported[0] !== 'video/mp4; codecs="hvc1.1.6.L120.B0"') fail('text codec check ' + supported[0]);
  if (made.buffers.length !== 1) fail('text codec did not add a buffer');

  const bytes = new Uint8Array([9, 97, 118, 99, 49, 46, 52, 50, 101, 48, 49, 102]); // 9 + avc1.42e01f
  ws.onmessage({ data: bytes.buffer });
  if (supported[1] !== 'video/mp4; codecs="avc1.42e01f"') fail('binary codec check ' + supported[1]);
  if (made.buffers.length !== 2) fail('data[0] === 9 did not add a buffer');
  if (supported.length !== 2 || made.buffers.length < supported.length) {
    fail('isTypeSupported did not run before addSourceBuffer');
  }

  const sb = made.buffers[1].sb;
  const media = new Uint8Array([0, 1, 2, 3]).buffer;
  ws.onmessage({ data: media });
  if (sb.appends.length !== 0) fail('appended before startstreaming');
  made.dispatch('startstreaming');
  if (sb.appends.length !== 1) fail('did not append on startstreaming');
  made.dispatch('endstreaming');
  const more = new Uint8Array([4, 5, 6, 7]).buffer;
  ws.onmessage({ data: more });
  if (sb.appends.length !== 1) fail('appended while streaming was stopped');
  // The first append has finished. A real source buffer clears updating
  // on updateend; resuming while it is still set must wait for that.
  sb.updating = false;
  made.dispatch('startstreaming');
  if (sb.appends.length !== 2) fail('did not append when streaming resumed');

  sb.updating = false;
  sb.buffered.length = 1;
  sb.buffered.start = () => 0;
  v.currentTime = 35;
  sb.listeners.updateend();
  if (sb.removes.length !== 1 || sb.removes[0][0] !== 0 || sb.removes[0][1] !== 25) {
    fail('played buffer was not trimmed ' + JSON.stringify(sb.removes));
  }
  if (ws.closed) fail('websocket was closed');
  if (made.ended) fail('media source was closed');
}

// Chrome has no ManagedMediaSource. The old MediaSource path stays.
{
  delete global.ManagedMediaSource;
  const supported = [];
  function MediaSource() {}
  MediaSource.isTypeSupported = (mime) => { supported.push(mime); return true; };
  global.MediaSource = function () {
    const es = eventSource(MediaSource);
    global.MediaSource.latest = es;
    return es;
  };
  global.MediaSource.isTypeSupported = MediaSource.isTypeSupported;
  global.WebSocket = websocket();

  const v = video();
  startMse(v, 'ws://localhost/mse', stage());
  if (v.order.includes('disable')) fail('Chrome set disableRemotePlayback');
  before(v.order, 'src', 'play');
  const mse = global.MediaSource.latest;
  mse.dispatch('sourceopen');
  const ws = global.WebSocket.latest;
  ws.onmessage({ data: 'hvc1.1.6.L120.B0' });
  const bytes = new Uint8Array([9, 97, 118, 99, 49]).buffer;
  ws.onmessage({ data: bytes });
  if (supported.length !== 2 || mse.buffers.length !== 2) fail('Chrome dropped a codec branch');
  const sb = mse.buffers[1].sb;
  ws.onmessage({ data: new Uint8Array([1, 2, 3, 4]).buffer });
  if (sb.appends.length !== 1) fail('Chrome did not append without streaming events');
  if (ws.closed || mse.ended) fail('Chrome closed the stream');
}

console.log('mse player ok');
