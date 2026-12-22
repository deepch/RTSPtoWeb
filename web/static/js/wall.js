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
  const draft = demo ? 'cameraDemoLayout:' + demo : 'cameraWallLayout';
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
  const plain = (at) => ({ at, w: 1, h: 1, fit: '', camera: null });
  const rect = ({ at, w, h }) => ({ at, w, h });
  const nodes = new Map();
  let tiles = [],
    extra = [],
    cols,
    rows,
    kind;
  let selected, drag;

  const source = (item) => {
    if (!item || !catalog.get(item.uuid)?.channels.includes(String(item.channel))) return null;
    const playerType = [...mode.options].some((o) => o.value === item.playerType) ? item.playerType : 'mse';
    return { uuid: item.uuid, channel: String(item.channel), playerType };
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

  const snapshot = () => ({ kind, cols, rows, scale: scale.value, tiles, extra });
  function saveDraft() {
    if (override || seeded?.length) return;
    write(draft, snapshot());
    if (demo) return;
    if (kind !== 'custom' && kind !== 'focus') localStorage.setItem(key, kind);
    const legacy = {};
    for (const t of tiles) if (t.camera) legacy[t.at] = t.camera;
    write('multiviewPlayers', legacy);
  }
  function release(t) {
    const entry = nodes.get(t);
    if (!entry) return;
    entry.stop?.();
    entry.cell.remove();
    nodes.delete(t);
  }

  function render(persist = true) {
    for (const t of nodes.keys()) if (!tiles.includes(t)) release(t);
    grid.style.setProperty('--cols', cols);
    grid.style.setProperty('--rows', rows);
    grid.classList.toggle('stack', cols === 1 && rows > 1);
    size.value = kind;
    for (const button of byID('presets').children) {
      button.setAttribute('aria-pressed', String(button.dataset.layout === kind));
    }
    for (const t of tiles) {
      if (!nodes.has(t)) {
        const cell = byID('tile-template').content.firstElementChild.cloneNode(true);
        nodes.set(t, { cell, camera: null });
        grid.append(cell);
      }
      const entry = nodes.get(t);
      const { cell } = entry;
      cell.dataset.index = t.at;
      cell.style.gridColumn = (t.at % cols) + 1 + ' / span ' + t.w;
      cell.style.gridRow = Math.floor(t.at / cols) + 1 + ' / span ' + t.h;
      cell.querySelector('video').style.objectFit = t.fit || scale.value;
      cell.querySelector('[data-move]').setAttribute('aria-label', 'Edit tile. ' + position(t.at));
      cell.querySelector('[data-add]').hidden = !!t.camera;
      if (entry.camera === t.camera) continue;
      entry.stop?.();
      entry.stop = null;
      entry.camera = t.camera;
      cell.dataset.state = '';
      cell.dataset.player = t.camera?.playerType || 'none';
      if (t.camera) {
        const { uuid, channel, playerType } = t.camera;
        cell.querySelector('[data-info]').textContent =
          catalog.get(uuid).name + ' · ' + channel + ' · ' + playerType.toUpperCase();
        entry.stop = attachPlayback(cell, uuid, channel, playerType);
      }
    }
    note.textContent = extra.length
      ? extra.length + ' more cameras retained. Choose a larger grid to show them.'
      : '';
    if (persist) saveDraft();
  }

  function reshape(next, dimensions = sizes[next], persist = true) {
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
    const clean = (t) => ({ ...rect(t), fit: validScale(t.fit) ? t.fit : '', camera: source(t.camera) });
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
    extra = Array.isArray(data.extra) ? data.extra.filter((t) => source(t?.camera)).map(clean) : [];
    kind = Object.hasOwn(sizes, data.kind) ? data.kind : 'custom';
    scale.value = validScale(data.scale) ? data.scale : 'contain';
    return true;
  }

  function start() {
    const player = localStorage.getItem('defaultPlayer');
    if ([...mode.options].some((o) => o.value === player)) mode.value = player;
    if (!override && !seeded?.length && load(read(draft, null))) return render(false);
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
    for (const name of saved.keys()) layouts.add(new Option(name, name));
  }
  updateNames();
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
    nodes.get(selected).cell.querySelector('[data-replace]').click();
  };
  dialog.querySelector('[data-clear-action]').onclick = () => {
    dialog.close();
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
  grid.onclick = (event) => {
    const t = target(event);
    if (!t) return;
    if (event.target.closest('[data-move],[data-resize]')) {
      if (!event.detail || !dragged) edit(t);
    } else if (event.target.closest('[data-add],[data-replace]')) {
      selected = t;
      picker.classList.remove('hidden');
      picker.querySelector('button').focus();
    } else if (event.target.closest('[data-remove]')) {
      t.camera = null;
      render();
    }
  };
  picker.onclick = (event) => {
    const choice = event.target.closest('[data-pick]');
    if (choice) {
      selected.camera = source({ ...choice.dataset, playerType: mode.value });
      render();
    }
    if (choice || event.target === picker || event.target.closest('[data-picker-close]')) {
      picker.classList.add('hidden');
      nodes.get(selected)?.cell.querySelector('[data-move]').focus();
    }
  };

  let dragged = false;
  const marker = document.createElement('span');
  marker.className = 'drop-marker';
  grid.onpointerdown = (event) => {
    const handle = event.target.closest('[data-move],[data-resize]');
    if (!handle || !event.isPrimary || event.button !== 0) return;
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
    if (!t?.camera || event.target.closest('button')) return;
    const cell = nodes.get(t).cell;
    if (document.fullscreenElement === cell) document.exitFullscreen();
    else cell.requestFullscreen?.();
  };
  start();
}
