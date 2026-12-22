// Layouts store only geometry, display options and references to catalog entries.
function initWall(attachPlayback) {
  const byID = (id) => document.getElementById(id);
  const grid = byID('grid');
  const picker = byID('picker');
  const mode = byID('player-type');
  const size = byID('grid-size');
  const scale = byID('scale');
  const layouts = byID('layouts');
  const note = byID('wall-message');
  const catalog = new Map();
  document.querySelectorAll('#stream-catalog [data-uuid]').forEach((node) => {
    catalog.set(node.dataset.uuid, {
      name: node.dataset.name,
      channels: [...node.children].map((c) => c.dataset.channel),
    });
  });
  const read = (key, fallback) => {
    try {
      return JSON.parse(localStorage.getItem(key)) ?? fallback;
    } catch {
      return fallback;
    }
  };
  const write = (key, value) => {
    try {
      localStorage.setItem(key, JSON.stringify(value));
    } catch {
      note.textContent = 'Could not save this layout in this browser.';
    }
  };
  const saved = new Map(Object.entries(read('cameraLayouts', {})));
  const params = new URLSearchParams(location.search);
  const demo = params.get('demo');
  const preset = byID('preset');
  const seeded = preset?.querySelectorAll('[data-index]');
  const override = preset?.dataset.queryGrid || Number(preset?.dataset.grid);
  const key = preset ? 'multiviewGrid' : 'multiviewPageGrid';
  const home = document.body.dataset.page === 'index';
  const draft = demo ? 'cameraDemoLayout:' + demo : home ? 'homeLayout' : 'cameraWallLayout';
  const sizes = {
    stack: [1, 4],
    1: [1, 1],
    4: [2, 2],
    6: [3, 2],
    9: [3, 3],
    focus: [3, 3],
    12: [4, 3],
    16: [4, 4],
    25: [5, 5],
    36: [6, 6],
    49: [7, 7],
  };
  const validSize = (n) => Number.isInteger(n) && n > 0 && n <= 7;
  const validScale = (value) => ['contain', 'cover', 'fill'].includes(value);
  let sequence = 0;
  const newID = () => Date.now().toString(36) + '-' + ++sequence;
  const same = (a, b) => !!a?.manual === !!b?.manual && a?.uuid === b?.uuid && a?.channel === b?.channel && a?.playerType === b?.playerType;
  const plain = (at) => ({ tileId: newID(), at, w: 1, h: 1, fit: '', camera: null });
  const rect = ({ at, w, h }) => ({ at, w, h });
  const nodes = new Map();
  let tiles = [],
    extra = [],
    cols,
    rows,
    kind;
  let selected, drag, active;
  const panel = byID('active-tools');
  const channels = panel.querySelector('[data-channel-select]');
  const expandButton = panel.querySelector('[data-expand-tile]');
  const railSearch = byID('library-search');
  const library = byID('library-items');
  const railToggle = byID('library-toggle');
  const page = grid.closest('.wall-page');
  const compact = matchMedia('(max-width: 979px), (max-height: 480px)');
  function showLibrary(show) {
    page.classList.toggle('collapsed', !show);
    railToggle.setAttribute('aria-expanded', String(show));
  }
  function adapt() {
    showLibrary(!compact.matches && !preset && !read('libraryCollapsed', false));
  }
  compact.addEventListener('change', adapt);
  adapt();
  railToggle.onclick = () => {
    const show = page.classList.contains('collapsed');
    showLibrary(show);
    if (!compact.matches) write('libraryCollapsed', !show);
    if (show) railSearch.focus({ preventScroll: true });
  };
  function button(label, action) {
    const btn = document.createElement('button');
    btn.textContent = label;
    btn.onclick = action;
    return btn;
  }
  function query(input) {
    // Match an explicit channel number independently of digits in camera IDs.
    const value = input.value.toLowerCase().trim();
    const channel = value.match(/(?:^|\s)ch(?:annel)?\s+(\d+)(?=\s|$)/);
    const words = (channel ? value.replace(channel[0], '') : value).split(/\s+/);
    return { words, channel: channel?.[1] };
  }
  function matches(name, uuid, ch, terms) {
    if (terms.channel && terms.channel !== ch) return false;
    const text = [name, uuid, 'ch ' + ch, 'channel ' + ch].join(' ').toLowerCase();
    return terms.words.every((word) => text.includes(word));
  }
  function listCameras() {
    const terms = query(railSearch);
    library.replaceChildren();
    for (const [uuid, info] of catalog) {
      const ids = info.channels.filter((ch) => matches(info.name, uuid, ch, terms));
      if (!ids.length) continue;
      const item = button(info.name, () => {
        const channel =
          active.camera?.uuid === uuid && ids.includes(active.camera.channel)
            ? active.camera.channel
            : ids[0];
        change(active, { uuid, channel, playerType: active.camera?.playerType || mode.value });
        if (compact.matches) {
          showLibrary(false);
          nodes.get(active).cell.focus();
        }
      });
      item.title = info.name + ' · ' + uuid;
      item.dataset.sourceId = uuid;
      item.setAttribute('aria-pressed', String(uuid === active?.camera?.uuid));
      library.append(item);
    }
    if (!library.childElementCount) library.textContent = 'No matching cameras';
  }
  railSearch.oninput = listCameras;
  railSearch.onkeydown = (e) => {
    if (e.key === 'Enter' && !e.isComposing) library.querySelector('button')?.click();
  };
  listCameras();
  for (const option of mode.options) {
    const btn = button(option.textContent, () => {
      if (active.camera) change(active, { ...active.camera, playerType: option.value });
    });
    btn.dataset.protocol = option.value;
    byID('protocols').append(btn);
  }
  channels.onchange = () => change(active, { ...active.camera, channel: channels.value || active.camera.channel, manual: !!channels.value });
  byID('switch-camera').onclick = () => choose(active);
  expandButton.onclick = () => expand(active);
  const pairs = new Map(Object.entries(read('cameraQuality', {})));
  const main = byID('main-channel'), sub = byID('sub-channel');
  const pairFor = (camera) => {
    const pair = pairs.get(camera?.uuid);
    const ids = catalog.get(camera?.uuid)?.channels;
    return pair && ids?.includes(pair.main) && ids.includes(pair.sub) && pair.main !== pair.sub ? pair : null;
  };
  function configure(pair) {
    if (!active.camera) return;
    if (pair && pair.main === pair.sub) {
      note.textContent = 'Select two different channels.';
      return;
    }
    byID('quality').open = false;
    if (pair) pairs.set(active.camera.uuid, pair);
    else pairs.delete(active.camera.uuid);
    write('cameraQuality', Object.fromEntries(pairs));
    change(active, {...active.camera, manual:false});
    render(false);
  }
  byID('pair').onclick = () => configure({main:main.value, sub:sub.value});
  byID('unpair').onclick = () => configure(null);
  document.addEventListener('fullscreenchange', () => render(false));

  function activate(t) {
    active = t;
    const camera = t.camera;
    const info = catalog.get(camera?.uuid);
    const number = String(t.at + 1).padStart(2, '0');
    byID('tile-number').textContent = number;
    byID('active-name').textContent = info?.name || 'Add camera';
    byID('destination').textContent = 'Assign to tile ' + number;
    for (const [other, { cell }] of nodes) cell.classList.toggle('active', other === t);
    for (const item of library.children)
      item.setAttribute('aria-pressed', String(item.dataset.sourceId === camera?.uuid));
    channels.hidden = !info || info.channels.length < 2;
    channels.replaceChildren(...(info?.channels || []).map((ch) => new Option('Ch ' + ch, ch)));
    byID('quality').hidden = channels.hidden;
    const pair = pairFor(camera);
    for (const select of [main, sub]) {
      select.replaceChildren(...(info?.channels || []).map(ch => new Option(ch,ch)));
    }
    main.value = pair?.main || info?.channels[0] || '';
    sub.value = pair?.sub || info?.channels[1] || '';
    if (pair) channels.prepend(new Option('Auto',''));
    if (camera) channels.value = pair && !camera.manual ? '' : camera.channel;
    for (const btn of byID('protocols').children) {
      btn.disabled = !camera;
      btn.setAttribute('aria-pressed', String(btn.dataset.protocol === camera?.playerType));
    }
    expandButton.disabled = !camera;
    panel.querySelector('[data-actions]').disabled = !camera;
    const large = nodes.get(t).cell.classList.contains('large');
    expandButton.textContent = large ? '← Back' : '⤢';
    expandButton.setAttribute('aria-label', large ? 'Back to grid' : 'Expand');
  }

  const source = (item) => {
    if (!item || !catalog.get(item.uuid)?.channels.includes(String(item.channel))) return null;
    const type = item.playerType || item.type;
    const playerType = [...mode.options].some((o) => o.value === type) ? type : 'mse';
    return { uuid: item.uuid, channel: String(item.channel), playerType, ...(item.manual ? {manual:true} : {}) };
  };
  const position = (at) => 'Row ' + (Math.floor(at / cols) + 1) + ', column ' + ((at % cols) + 1);
  function indices({ at, w, h }) {
    if (
      !Number.isInteger(at) ||
      at < 0 ||
      !validSize(w) ||
      !validSize(h) ||
      (at % cols) + w > cols ||
      Math.floor(at / cols) + h > rows
    )
      return null;
    const out = [];
    for (let y = 0; y < h; y++) {
      for (let x = 0; x < w; x++) out.push(at + y * cols + x);
    }
    return out;
  }

  // Check the whole proposal before changing the playing tiles. An expanded
  // rectangle can consume vacant unit cells, never another camera.
  function propose(tile, destination, w, h) {
    const target = tiles.find((t) => t.at === destination);
    const swap = target && target !== tile && (target.camera || target.w > 1 || target.h > 1);
    const changes = new Map([[tile, { at: destination, w, h }]]);
    if (swap) {
      changes.set(target, rect(tile));
      changes.set(tile, rect(target));
    }
    const used = new Set();
    for (const t of tiles) {
      if (!changes.has(t) && !t.camera && t.w === 1 && t.h === 1) continue;
      const cells = indices(changes.get(t) || t);
      if (!cells || cells.some((i) => used.has(i))) return null;
      cells.forEach((i) => used.add(i));
    }
    return changes;
  }

  function commit(changes) {
    for (const [t, geometry] of changes) Object.assign(t, geometry);
    const used = new Set();
    tiles = tiles.filter((t) => {
      if (!changes.has(t) && !t.camera && t.w === 1 && t.h === 1) return false;
      indices(t).forEach((i) => used.add(i));
      return true;
    });
    for (let i = 0; i < cols * rows; i++) if (!used.has(i)) tiles.push(plain(i));
    tiles.sort((a, b) => a.at - b.at);
    kind = 'custom';
    render();
  }

  const snapshot = () => ({ kind, cols, rows, scale: scale.value, tiles, extra, activeId: active?.tileId });
  function saveDraft() {
    if (override || seeded?.length) return;
    write(draft, snapshot());
    if (demo || home) return;
    if (kind !== 'custom' && kind !== 'focus') localStorage.setItem(key, kind);
    const legacy = {};
    for (const t of tiles) if (t.camera) legacy[t.at] = t.camera;
    write('multiviewPlayers', legacy);
  }
  function release(t) {
    const entry = nodes.get(t);
    if (!entry) return;
    clearTimeout(entry.switchTimer);
    entry.stop?.();
    entry.cell.remove();
    nodes.delete(t);
  }

  function render(persist = true) {
    byID('layout-toggle').querySelector('span').textContent = cols + ' × ' + rows;
    grid.classList.toggle('single', cols === 1 && rows === 1);
    for (const t of nodes.keys()) if (!tiles.includes(t)) release(t);
    grid.style.setProperty('--cols', cols);
    grid.style.setProperty('--rows', rows);

    size.value = kind;
    for (const button of byID('presets').children) {
      button.setAttribute('aria-pressed', String(button.dataset.layout === kind));
    }
    for (const t of tiles) {
      if (!nodes.has(t)) {
        const cell = byID('tile-template').content.firstElementChild.cloneNode(true);
        nodes.set(t, { cell, camera: null, key:'' });

        grid.append(cell);
      }
      const entry = nodes.get(t);
      const { cell } = entry;
      cell.dataset.index = t.at;
      cell.querySelector('[data-number]').textContent = String(t.at + 1).padStart(2, '0');
      cell.dataset.tileId = t.tileId;
      cell.style.order = t.at;
      cell.tabIndex = t.camera ? 0 : -1;
      cell.setAttribute(
        'aria-label',
        'Tile ' +
          (t.at + 1) +
          (t.camera ? ' · ' + catalog.get(t.camera.uuid).name + '. Space to select, Enter to expand.' : ''),
      );
      cell.style.gridColumn = (t.at % cols) + 1 + ' / span ' + t.w;
      cell.style.gridRow = Math.floor(t.at / cols) + 1 + ' / span ' + t.h;
      cell.querySelector('video').style.objectFit = t.fit || scale.value;
      cell.querySelector('[data-move]').setAttribute('aria-label', 'Edit tile. ' + position(t.at));
      cell.querySelector('[data-add]').hidden = !!t.camera;
      // Geometry and history changes keep the media session when the source key matches.
      const pair = !t.camera?.manual && pairFor(t.camera);
      const large = cell.classList.contains('large') || document.fullscreenElement === cell || (cols === 1 && rows === 1);
      const desired = pair ? (large ? pair.main : pair.sub) : t.camera?.channel;
      const key = pair ? JSON.stringify([pair, desired]) : '';
      clearTimeout(entry.switchTimer);
      if (same(entry.camera, t.camera) && entry.key === key) continue;
      if (same(entry.camera, t.camera) && entry.camera && entry.key && key && !entry.ready) {
        entry.switchTimer = setTimeout(() => {
          entry.ready = true;
          render(false);
          entry.ready = false;
        }, 600);
        continue;
      }
      entry.key = key;
      if (entry.camera && t.camera && cell.dataset.state === 'live') entry.previous = entry.camera;
      if (!t.camera) entry.previous = null;
      if (entry.stop) {
        entry.stop();
        // Keep queued media events from reaching the next source.
        const video = cell.querySelector('video');
        const next = video.cloneNode(false);
        next.muted = true;
        video.replaceWith(next);
      }
      entry.stop = null;
      const paused = cell.dataset.state === 'paused' && entry.camera?.uuid === t.camera?.uuid;
      entry.camera = t.camera;
      cell.dataset.state = paused ? 'paused' : '';
      cell.dataset.player = t.camera?.playerType || 'none';
      if (t.camera) {
        const { uuid, channel, playerType } = t.camera;
        const info = catalog.get(uuid);
        const camera = cell.querySelector('[data-replace]');
        camera.textContent = info.name;
        camera.title = 'Replace ' + info.name + ' · ' + uuid;
        const alternate = pair && (desired === pair.main ? pair.sub : pair.main);
        entry.stop = attachPlayback(cell, uuid, desired, playerType, alternate);
      }
    }
    activate(tiles.includes(active) ? active : tiles.find((t) => t.camera) || tiles[0]);
    note.textContent = extra.length
      ? extra.length + ' more cameras retained. Choose a larger grid to show them.'
      : '';
    if (persist) {
      saveDraft();
      history.pushState({ wall: snapshot() }, '');
    }
  }

  function reshape(next, dimensions = sizes[next], persist = true) {
    if (grid.querySelector('.large')) expand(null);
    const assigned = [...tiles, ...extra].filter((t) => t.camera);
    [cols, rows] = dimensions;
    kind = next;
    tiles = [];
    const used = new Set();
    for (let i = 0; i < cols * rows; i++) {
      if (used.has(i)) continue;
      const t = assigned.shift() || plain(i);
      Object.assign(t, { at: i, w: 1, h: 1 });
      if (next === 'focus' && !i) t.w = t.h = 2;
      indices(t).forEach((index) => used.add(index));
      tiles.push(t);
    }
    extra = assigned;
    render(persist);
  }

  function load(data) {
    if (!validSize(data?.cols) || !validSize(data?.rows) || !Array.isArray(data.tiles)) return false;
    const before = [cols, rows];
    cols = data.cols;
    rows = data.rows;
    const used = new Set();
    const existing = new Map([...tiles, ...extra].map((t) => [t.tileId, t]));
    const seen = new Set();
    function clean(t) {
      const id = typeof t.tileId === 'string' && !seen.has(t.tileId) ? t.tileId : newID();
      seen.add(id);
      return Object.assign(existing.get(id) || {}, {
        tileId: id,
        ...rect(t),
        fit: validScale(t.fit) ? t.fit : '',
        camera: source(t.camera),
      });
    }
    for (const t of data.tiles) {
      const covered = t && indices(t);
      if (!covered || covered.some((i) => used.has(i))) {
        [cols, rows] = before;
        return false;
      }
      covered.forEach((i) => used.add(i));
    }
    if (used.size !== cols * rows) {
      [cols, rows] = before;
      return false;
    }
    tiles = data.tiles.map(clean);
    active = tiles.find((t) => t.tileId === data.activeId);
    extra = Array.isArray(data.extra) ? data.extra.filter((t) => source(t?.camera)).map(clean) : [];
    kind = Object.hasOwn(sizes, data.kind) ? data.kind : 'custom';
    scale.value = validScale(data.scale) ? data.scale : 'contain';
    return true;
  }

  function start() {
    const player = localStorage.getItem('defaultPlayer');
    if ([...mode.options].some((o) => o.value === player)) mode.value = player;
    if (load(history.state?.wall)) return render(false);
    if (!override && !seeded?.length && load(read(draft, null))) return render(false);
    if (home && !demo) {
      for (const [uuid, c] of catalog) {
        if (!c.channels.length) continue;
        tiles.push({
          ...plain(tiles.length),
          camera: { uuid, channel: c.channels[0], playerType: mode.value },
        });
        if (tiles.length === 6) break;
      }
      const initial = tiles.length <= 1 ? '1' : tiles.length <= 4 ? '4' : '6';
      return reshape(initial, sizes[initial], false);
    }
    const portrait = matchMedia('(orientation: portrait)').matches;
    const legacy = localStorage.getItem(key);
    const fallback = portrait ? 'stack' : preset ? '25' : '4';
    const chosen = String(override || legacy || fallback);
    const initial = Object.hasOwn(sizes, chosen)
      ? chosen
      : String([1, 4, 6, 9, 12, 16, 25, 36, 49].find((n) => n >= Number(chosen)) || fallback);
    const players = read('multiviewPlayers', null);
    if (demo && catalog.has(demo) && catalog.get(demo).channels.length) {
      tiles = Array.from({ length: 6 }, (_, at) => ({
        ...plain(at),
        camera: source({
          uuid: demo,
          channel: catalog.get(demo).channels[0],
          playerType: 'mse',
        }),
      }));
      return reshape('focus');
    }
    if (seeded?.length || players) {
      const entries = seeded?.length
        ? [...seeded].map((n) => [n.dataset.index, n.dataset])
        : Object.entries(players);
      [cols, rows] = sizes[initial];
      kind = initial;
      tiles = Array.from({ length: cols * rows }, (_, i) => plain(i));
      for (const [i, item] of entries) {
        const camera = source(item);
        if (!camera || !Number.isInteger(+i) || +i < 0) continue;
        if (tiles[+i]) tiles[+i].camera = camera;
        else extra.push({ ...plain(+i), camera });
      }
      render(false);
    } else {
      if (preset) {
        for (const [uuid, c] of catalog) {
          const channel = c.channels.includes('1') ? '1' : c.channels[0];
          if (channel != null) tiles.push({ ...plain(0), camera: { uuid, channel, playerType: 'mse' } });
        }
      }
      reshape(initial, sizes[initial], false);
    }
  }

  for (const button of byID('presets').children) {
    const name = button.dataset.layout;
    const [columns, lines] = sizes[name];
    const icon = document.createElement('span');
    icon.style.gridTemplateColumns = 'repeat(' + columns + ',1fr)';
    const focus = name === 'focus';
    for (let i = 0; i < columns * lines - (focus ? 3 : 0); i++) icon.append(document.createElement('i'));
    button.append(icon);
    button.onclick = () => reshape(name);
  }
  const custom = byID('grid-dialog');
  function editGrid() {
    custom.querySelector('[name=cols]').value = cols;
    custom.querySelector('[name=rows]').value = rows;
    custom.showModal();
  }
  byID('edit-grid').onclick = editGrid;
  custom.onsubmit = (event) => {
    if (event.submitter?.value === 'cancel') return;
    const values = new FormData(custom.querySelector('form'));
    reshape('custom', [Number(values.get('cols')), Number(values.get('rows'))]);
  };
  size.onchange = () => {
    if (size.value === 'custom') {
      size.value = kind;
      editGrid();
    } else reshape(size.value);
  };
  mode.onchange = () => localStorage.setItem('defaultPlayer', mode.value);
  scale.onchange = () => {
    [...tiles, ...extra].forEach((t) => {
      t.fit = '';
    });
    render();
  };
  const save = byID('layout-dialog');
  function updateNames() {
    layouts.length = 1;
    const views = byID('saved-views');
    views.replaceChildren();
    for (const name of saved.keys()) {
      layouts.add(new Option(name, name));
      views.append(
        button(name, () => {
          collapse();
          layouts.value = name;
          layouts.onchange();
          if (compact.matches) showLibrary(false);
        }),
      );
    }
  }
  updateNames();
  byID('save-view').onclick = () => byID('save-layout').click();
  byID('save-layout').onclick = () => {
    save.querySelector('input').value = layouts.value;
    save.showModal();
  };
  save.onsubmit = (event) => {
    const name = save.querySelector('input').value.trim();
    if (event.submitter?.value === 'cancel' || !name) return;
    if (saved.has(name) && !confirm('Replace layout “' + name + '”?')) return;
    saved.set(name, structuredClone(snapshot()));
    write('cameraLayouts', Object.fromEntries(saved));
    updateNames();
    layouts.value = name;
  };
  layouts.onchange = () => {
    collapse();
    if (load(saved.get(layouts.value))) render();
  };

  const dialog = byID('tile-dialog');
  const controls = dialog.querySelector('form').elements;
  function edit(t) {
    selected = t;
    controls.place.replaceChildren();
    for (const other of tiles) {
      const suffix = other !== t && other.camera ? ' · swap' : '';
      controls.place.add(new Option(position(other.at) + suffix, String(other.at)));
    }
    controls.place.value = t.at;
    controls.width.max = cols;
    controls.height.max = rows;
    controls.width.value = t.w;
    controls.height.value = t.h;
    controls.scale.value = t.fit;
    dialog.querySelector('p').textContent = '';
    dialog.querySelector('[data-picker-action]').textContent = t.camera ? 'Replace camera' : 'Add camera';
    dialog.querySelector('[data-clear-action]').hidden = !t.camera;
    dialog.showModal();
  }
  dialog.querySelector('[data-picker-action]').onclick = () => {
    dialog.close();
    choose(selected);
  };
  dialog.querySelector('[data-clear-action]').onclick = () => {
    dialog.close();
    collapse();
    selected.camera = null;
    render();
  };
  dialog.onsubmit = (event) => {
    if (event.submitter?.value === 'cancel') return;
    const changes = propose(selected, +controls.place.value, +controls.width.value, +controls.height.value);
    if (!changes) {
      event.preventDefault();
      dialog.querySelector('p').textContent = 'Choose a smaller size or free the adjacent cells first.';
      return;
    }
    selected.fit = controls.scale.value;
    commit(changes);
  };

  function target(event) {
    const cell = event.target.closest('.tile');
    return cell && tiles.find((t) => t.at === Number(cell.dataset.index));
  }
  const actions = byID('actions');
  const search = byID('camera-search');
  const choices = [...picker.querySelectorAll('[data-pick]')];
  let trigger;
  function change(t, next) {
    if (same(t.camera, next)) return;
    t.camera = next;
    render();
  }
  function filter() {
    const terms = query(search);
    let count = 0;
    for (const choice of choices) {
      const { name, uuid, channel } = choice.dataset;
      choice.hidden = !matches(name, uuid, channel, terms);
      if (!choice.hidden) count++;
    }
    byID('matches').textContent = count ? count + ' available' : 'No matching cameras';
  }
  search.oninput = filter;
  search.onkeydown = (e) => {
    if (e.key === 'Enter' && !e.isComposing) {
      e.preventDefault();
      choices.find((c) => !c.hidden)?.click();
    }
  };
  picker.onkeydown = (e) => {
    if (e.key !== 'Tab') return;
    const items = [...picker.querySelectorAll('button:not([hidden]),input,a')];
    if (e.shiftKey && document.activeElement === items[0]) {
      e.preventDefault();
      items.at(-1).focus();
    } else if (!e.shiftKey && document.activeElement === items.at(-1)) {
      e.preventDefault();
      items[0].focus();
    }
  };
  function choose(t) {
    selected = t;
    activate(t);
    trigger = nodes.get(t).cell.querySelector(t.camera ? '[data-replace]' : '[data-add]');
    byID('picker-title').textContent = 'Camera for tile ' + (t.at + 1);
    byID('current-camera').textContent = t.camera
      ? 'Current · ' + catalog.get(t.camera.uuid).name + ' · ' + t.camera.uuid + ' · Ch ' + t.camera.channel
      : 'Empty tile';
    for (const choice of choices)
      choice.setAttribute(
        'aria-pressed',
        String(choice.dataset.uuid === t.camera?.uuid && choice.dataset.channel === t.camera?.channel),
      );
    search.value = '';
    filter();
    picker.showModal();
    search.focus();
    picker.querySelector('.results').scrollTop = 0;
  }
  picker.onclose = () => trigger?.focus();
  picker.onclick = (e) => {
    const choice = e.target.closest('[data-pick]');
    if (choice) {
      change(selected, source({ ...choice.dataset, manual:true, playerType: selected.camera?.playerType || mode.value }));
      trigger = nodes.get(selected).cell.querySelector('[data-replace]');
    }
    if (choice || e.target === picker || e.target.closest('[data-picker-close]')) picker.close();
  };
  function expand(t) {
    const cell = nodes.get(t)?.cell;
    const on = cell && !cell.classList.contains('large');
    if (on && grid.classList.contains('editing')) byID('edit-toggle').click();
    for (const { cell: item } of nodes.values()) {
      const large = on && item === cell;
      item.classList.toggle('large', !!large);
    }
    if (pairs.size) render(false);
    if (t) activate(t);
    else if (nodes.has(active)) activate(active);
    cell?.focus();
  }
  const collapse = () => {
    if (grid.querySelector('.large')) expand(null);
  };
  document.addEventListener('keydown', (e) => {
    if (document.querySelector('dialog[open]')) return;
    if (e.key === 'Escape') {
      if (compact.matches && !page.classList.contains('collapsed')) {
        showLibrary(false);
        railToggle.focus();
        return;
      }
      const large = grid.querySelector('.large');
      collapse();
      large?.focus();
      byID('more-panel').hidden = true;
      byID('more-grid').setAttribute('aria-expanded', 'false');
    }
    if (e.target.matches('.tile') && e.key === ' ') {
      e.preventDefault();
      activate(target(e));
      if (grid.classList.contains('single')) e.target.querySelector('[data-replace]').focus();
      else byID('switch-camera').focus();
    }
    if (e.key === 'Enter' && e.target.matches('.tile')) expand(target(e));
  });
  document.addEventListener('click', (e) => {
    if (compact.matches && !e.target.closest('#library,#library-toggle')) showLibrary(false);
  });
  grid.onclick = (e) => {
    const t = target(e);
    if (!t) return;
    if (e.target.closest('[data-move],[data-resize]')) {
      if (!e.detail || !dragged) edit(t);
      return;
    }
    if (grid.classList.contains('editing') && !e.target.closest('[data-add]')) return;
    if (active !== t) activate(t);
    if (e.target.closest('[data-add],[data-replace]')) choose(t);
  };
  panel.querySelector('[data-actions]').onclick = () => {
    const t = active;
    const { cell, previous } = nodes.get(t);
    selected = t;
    const { uuid, channel, playerType } = t.camera;
    actions.querySelector('[data-edit-link]').href = '/ui/stream/edit/' + encodeURIComponent(uuid);
    actions.querySelector('[data-player-link]').href =
      '/ui/player/' + playerType + '/' + encodeURIComponent(uuid) + '/' + encodeURIComponent(channel);
    actions.querySelector('[data-undo]').hidden = !previous;
    actions.querySelector('[data-enlarge]').textContent = cell.classList.contains('large')
      ? 'Back to grid'
      : 'Expand';
    actions.showModal();
  };
  actions.onclick = (e) => {
    if (!e.target.matches('button')) return;
    const { cell, previous } = nodes.get(selected);
    actions.close();
    if (e.target.matches('[data-enlarge]')) expand(selected);
    if (e.target.matches('[data-screen]')) cell.requestFullscreen?.();
    if (e.target.matches('[data-undo]')) change(selected, previous);
    if (e.target.matches('[data-settings]')) edit(selected);
    if (e.target.matches('[data-remove]')) {
      collapse();
      change(selected, null);
      cell.querySelector('[data-add]').focus();
    }
  };
  function toggle(button, panel) {
    byID(button).onclick = () => {
      byID(panel).hidden = !byID(panel).hidden;
      byID(button).setAttribute('aria-expanded', String(!byID(panel).hidden));
    };
  }
  toggle('layout-toggle', 'layout-panel');
  toggle('more-grid', 'more-panel');
  document.addEventListener('click', (e) => {
    if (!byID('more-panel').hidden && !e.target.closest('#more-panel,#more-grid')) byID('more-grid').click();
  });
  byID('edit-toggle').onclick = (e) => {
    collapse();
    const editing = grid.classList.toggle('editing');
    e.currentTarget.setAttribute('aria-pressed', String(editing));
    e.currentTarget.textContent = editing ? 'Done' : 'Edit';
  };
  window.addEventListener('popstate', (e) => {
    if (!load(e.state?.wall)) return;
    collapse();
    render(false);
    saveDraft();
  });
  window.addEventListener('pagehide', () => {
    for (const t of nodes.keys()) release(t);
  });
  window.addEventListener('pageshow', (e) => {
    if (e.persisted) render(false);
  });
  let dragged = false;
  const marker = document.createElement('span');
  marker.className = 'drop-marker';
  grid.onpointerdown = (event) => {
    const handle = event.target.closest('[data-move],[data-resize]');
    if (!grid.classList.contains('editing') || !handle || !event.isPrimary || event.button !== 0) return;
    dragged = false;
    drag = {
      t: target(event),
      resize: handle.hasAttribute('data-resize'),
      x: event.clientX,
      y: event.clientY,
      id: event.pointerId,
    };
    handle.setPointerCapture(event.pointerId);
  };
  grid.onpointermove = (event) => {
    if (!drag || drag.id !== event.pointerId) return;
    const { t, resize, x, y } = drag;
    if (!dragged && Math.hypot(event.clientX - x, event.clientY - y) < 6) return;
    dragged = true;
    const bounds = grid.getBoundingClientRect();
    const col = Math.floor(((event.clientX - bounds.left) / bounds.width) * cols);
    const row = Math.floor(((event.clientY - bounds.top) / bounds.height) * rows);
    if (col < 0 || row < 0 || col >= cols || row >= rows) {
      marker.remove();
      drag.changes = null;
      return;
    }
    const at = row * cols + col;
    const dest = tiles.find((tile) => indices(tile).includes(at));
    const geometry = resize
      ? {
          at: t.at,
          w: Math.max(1, col - (t.at % cols) + 1),
          h: Math.max(1, row - Math.floor(t.at / cols) + 1),
        }
      : rect(dest);
    drag.changes = propose(t, geometry.at, resize ? geometry.w : t.w, resize ? geometry.h : t.h);
    const preview = drag.changes?.get(t) || geometry;
    marker.classList.toggle('blocked', !drag.changes);
    marker.style.gridColumn = (preview.at % cols) + 1 + ' / span ' + preview.w;
    marker.style.gridRow = Math.floor(preview.at / cols) + 1 + ' / span ' + preview.h;
    if (!marker.isConnected) grid.append(marker);
  };
  grid.onpointerup = grid.onpointercancel = (event) => {
    if (!drag || event.pointerId !== drag.id) return;
    marker.remove();
    if (event.type === 'pointerup' && drag.changes) commit(drag.changes);
    drag = null;
  };
  byID('grid-fullscreen').onclick = () => {
    if (document.fullscreenElement) document.exitFullscreen();
    else grid.parentElement.requestFullscreen?.();
  };
  grid.ondblclick = (event) => {
    const t = target(event);
    if (!t?.camera || !event.target.closest('video')) return;
    const cell = nodes.get(t).cell;
    if (document.fullscreenElement === cell) document.exitFullscreen();
    else cell.requestFullscreen?.();
  };
  start();
  history.replaceState({ wall: snapshot() }, '');
}
