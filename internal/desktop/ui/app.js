// Ventana de 3D-Vault en esta PC. Lee el estado de la app cada segundo y medio y
// llama a la API local; todo el trabajo lo hace el motor en Go.
import { toast, ask, icon } from '/static/ui.js';
import { folderTree, keyOf, underAny } from '/static/files.js';

const $ = (id) => document.getElementById(id);
const POLL_MS = 1500;

function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === undefined || v === false) continue;
    if (k === 'class') node.className = v;
    else if (k.includes('-')) node.setAttribute(k, v);
    else node[k] = v;
  }
  node.append(...children.flat().filter((c) => c !== null && c !== undefined && c !== false));
  return node;
}

function formatBytes(n) {
  if (n < 1024) return `${n} B`;
  let exp = -1;
  do { n /= 1024; exp++; } while (n >= 1024 && exp < 3);
  return `${n.toFixed(1).replace('.', ',')} ${'KMGT'[exp]}B`;
}

const timeOf = (iso) => new Date(iso).toLocaleTimeString('es', { hour: '2-digit', minute: '2-digit' });
const dateOf = (iso) => new Date(iso).toLocaleString('es', { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' });
const known = (iso) => iso && !iso.startsWith('0001');
const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

async function post(name, body = {}) {
  const res = await fetch(`/api/${name}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || 'No se pudo hacer.');
  return data;
}

// api pide algo a la API del servidor a través de la app, con la sesión de esta PC.
const api = (method, path, body) => post('server', { Method: method, Path: path, Body: body });

// run deja el botón ocupado mientras dura la acción y avisa del resultado.
async function run(button, fn, okText) {
  if (button?.classList.contains('busy')) return;
  button?.classList.add('busy');
  button?.setAttribute('aria-busy', 'true');
  if (button) button.disabled = true;
  try {
    await fn();
    if (okText) toast(okText);
    await refresh();
    return true;
  } catch (err) {
    toast(err.message, 'error');
    return false;
  } finally {
    button?.classList.remove('busy');
    button?.removeAttribute('aria-busy');
    if (button) button.disabled = false;
  }
}

// ---------- pestañas ----------

const currentTab = () => location.hash.slice(1) || 'inicio';

function showTab() {
  const tab = currentTab();
  document.querySelectorAll('[data-view]').forEach((s) => { s.hidden = s.dataset.view !== tab; });
  document.querySelectorAll('[data-tab]').forEach((a) => {
    if (a.dataset.tab === tab) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  });
  if (!state?.Connected) return;
  if (tab === 'solicitudes') loadRequests();
  if (tab === 'avisos') markSeen();
  renderStrip(state);
}
addEventListener('hashchange', showTab);

// ---------- estado ----------

let state = null;
// Cada lista se vuelve a dibujar solo si cambió: así no se pierde la casilla
// marcada ni el foco mientras alguien usa la ventana.
const drawn = {};
function changed(key, value) {
  const sig = JSON.stringify(value);
  if (drawn[key] === sig) return false;
  drawn[key] = sig;
  return true;
}

async function refresh() {
  try {
    const res = await fetch('/api/state');
    if (res.status === 403) {
      document.body.textContent = 'Esta ventana ya no es válida. Abre 3D-Vault desde su acceso directo.';
      return;
    }
    state = await res.json();
  } catch {
    return; // la app se está cerrando
  }
  render();
}

function render() {
  const s = state;
  const login = !s.Connected;
  $('login').hidden = !login;
  $('app').hidden = login;
  if (login) {
    if (!$('server').value) $('server').value = s.Server || s.DefaultServer || '';
    const why = s.Status.Errors?.[0] || '';
    $('login-why').hidden = !why;
    $('login-why').textContent = why;
    return;
  }
  $('who').textContent = s.DisplayName;
  measureRate(s.Status);
  renderStrip(s);
  renderHero(s);
  renderChanges(s);
  renderUpload(s);
  renderFiles(s);
  renderProjects(s);
  renderNotices(s);
  renderSettings(s);
}

// ---------- avance de lo que se sube o se baja ----------

// La velocidad se calcula aquí, entre una lectura del estado y la siguiente, y se
// suaviza para que el tiempo restante no salte a cada momento.
const speed = { at: 0, done: 0, rate: 0 };
function measureRate(st) {
  const now = performance.now();
  if (st.TotalBytes <= 0 || st.DoneBytes < speed.done) Object.assign(speed, { at: 0, done: 0, rate: 0 });
  if (st.TotalBytes <= 0) return;
  if (speed.at && now > speed.at) {
    const rate = (st.DoneBytes - speed.done) / ((now - speed.at) / 1000);
    speed.rate = speed.rate ? speed.rate * 0.7 + rate * 0.3 : rate;
  }
  Object.assign(speed, { at: now, done: st.DoneBytes });
}

function timeLeft(seconds) {
  if (seconds < 60) return `quedan ${Math.max(1, Math.round(seconds))} s`;
  const min = Math.round(seconds / 60);
  return min < 60 ? `quedan ${min} min` : `quedan ${Math.floor(min / 60)} h ${min % 60} min`;
}

// progressText: «42 % · 1,2 GB de 3,0 GB · 8,5 MB/s · quedan 4 min».
function progressText(st) {
  const done = Math.min(st.DoneBytes, st.TotalBytes);
  const parts = [`${Math.floor(100 * done / st.TotalBytes)} %`, `${formatBytes(done)} de ${formatBytes(st.TotalBytes)}`];
  if (speed.rate > 0) parts.push(`${formatBytes(speed.rate)}/s`, timeLeft((st.TotalBytes - done) / speed.rate));
  return parts.join(' · ');
}

// renderStrip muestra el avance arriba en todas las pestañas menos Inicio, que
// ya lo tiene grande.
function renderStrip(s) {
  const st = s.Status;
  const on = st.TotalBytes > 0 && st.State !== 'paused' && currentTab() !== 'inicio';
  $('strip').hidden = !on;
  if (!on) return;
  const file = st.UploadFile || st.CurrentFile;
  const label = file ? `${st.UploadFile ? 'Subiendo' : 'Bajando'} ${file}` : 'Preparando…';
  if ($('strip-file').textContent !== label) $('strip-file').textContent = label;
  $('strip-text').textContent = ` · ${progressText(st)}`;
  $('strip-bar').max = st.TotalBytes;
  $('strip-bar').value = Math.min(st.DoneBytes, st.TotalBytes);
}

const HERO = {
  ok: ['circle-check', 'pos'],
  transfer: ['refresh-cw', 'busy-state'],
  pending: ['upload', 'warn'],
  paused: ['pause', 'warn'],
  error: ['circle-alert', 'neg'],
  setup: ['settings', 'warn'],
};

function renderHero(s) {
  const st = s.Status;
  const [mark, tone] = st.Online === false && st.State !== 'paused' ? ['cloud-off', 'neg'] : HERO[st.State] || HERO.ok;
  const progress = st.TotalBytes > 0 && st.State !== 'paused';
  // «Sincronizar» no sube lo que cambiaste: eso se elige en Cambios. Se dice claro.
  const toUpload = changeRows(s).filter(uploadKind).length;
  const waiting = toUpload > 0 && (st.State === 'ok' || st.State === 'pending');
  if (changed('hero', [st.State, st.Message, st.Online, st.CurrentFile, progress, st.LastSync, s.Paused, waiting && toUpload])) {
    $('hero').replaceChildren(
      el('div', { class: `hero-state state ${tone}` }, icon(mark), el('div', {},
        el('p', { class: 'hero-title' }, waiting ? `Tienes ${plural(toUpload, 'archivo', 'archivos')} sin subir` : st.Message || 'Listo'),
        waiting && el('p', { class: 'sub' }, 'Ve a Cambios, revisa y pulsa Subir.'),
        st.CurrentFile && el('p', { class: 'sub' }, st.CurrentFile),
        st.LastSync && !st.LastSync.startsWith('0001') && el('p', { class: 'sub' }, `Última revisión: ${timeOf(st.LastSync)}`))),
      progress ? el('div', { class: 'hero-progress' },
        el('p', {}, el('b', { id: 'hero-percent' }), el('span', { id: 'hero-bytes' })),
        el('progress', { id: 'hero-bar', 'aria-label': 'Progreso' })) : '',
      el('div', { class: 'hero-actions' },
        waiting && el('a', { class: 'btn primary big', href: '#cambios' }, icon('upload'), 'Subir mis cambios'),
        el('button', { class: `btn ${waiting ? '' : 'primary '}big`, type: 'button', 'data-act': 'sync', disabled: s.Paused }, icon('refresh-cw'), 'Sincronizar ahora'),
        el('button', { class: 'btn big', type: 'button', 'data-act': 'pause' }, icon(s.Paused ? 'refresh-cw' : 'pause'), s.Paused ? 'Reanudar' : 'Pausar'),
        el('button', { class: 'btn big', type: 'button', 'data-act': 'open-root' }, icon('folder'), 'Abrir carpeta')),
    );
  }
  // El avance cambia a cada momento: se actualiza en su sitio, sin rehacer los botones.
  if (progress) {
    const done = Math.min(st.DoneBytes, st.TotalBytes);
    const [percent, ...rest] = progressText(st).split(' · ');
    $('hero-percent').textContent = percent;
    $('hero-bytes').textContent = ` · ${rest.join(' · ')}`;
    $('hero-bar').max = st.TotalBytes;
    $('hero-bar').value = done;
  }
  const pending = changeRows(s).filter((r) => !r.ro).length;
  $('count-cambios').hidden = !pending;
  $('count-cambios').textContent = pending;

  if (changed('errors', [st.Errors, s.Conflicts])) {
    $('errors').replaceChildren(
      ...(st.Errors || []).map((e) => el('p', { class: 'notice' }, icon('circle-alert'), e)),
      ...(s.Conflicts || []).map((c) => el('div', { class: 'notice warn-notice' }, icon('triangle-alert'),
        el('span', {}, `${c.Path}: ${c.Reason} Tu versión quedó guardada como `, el('b', {}, c.CopyPath.split(/[\\/]/).pop()), '.'),
        el('button', { class: 'btn', type: 'button', 'data-act': 'open', 'data-path': `${projectName(s, c.ProjectID)}/${c.Path}` }, icon('folder'), 'Ver'),
        el('button', { class: 'btn ghost', type: 'button', 'data-act': 'dismiss', 'data-id': c.ID }, icon('check'), 'Entendido'))),
    );
  }
  if (changed('activity', st.Activity)) {
    const items = (st.Activity || []).slice(0, 30);
    $('activity').replaceChildren(...(items.length
      ? items.map((a) => el('li', {}, el('span', { class: 'meta' }, timeOf(a.At)), a.Message))
      : [el('li', { class: 'meta' }, 'Todavía nada.')]));
  }
}

const projectName = (s, id) => (s.Projects || []).find((p) => p.ID === id)?.Name || '';

// ---------- cambios: lo que hay en esta PC y no en el servidor ----------

const selected = new Set();
const autoPicked = new Set(); // lo que ya se marcó solo una vez

function changeRows(s) {
  const rows = [];
  for (const f of s.Files || []) {
    if (f.Status === 'changed') {
      const other = f.Lock && !f.LockedHere && !f.LockedElsewhere;
      rows.push({ key: `a${f.AssetID}`, kind: 'changed', f, path: f.Path, project: f.ProjectName, ro: f.ReadOnly,
        blocked: f.ReadOnly ? 'Solo lectura: te compartieron este proyecto como visor' : other ? `Bloqueado por ${f.Lock.display_name}` : f.HeadVersion > f.LocalVersion ? 'Hay una versión más nueva en el servidor' : '' });
    } else if (f.Status === 'missing') {
      rows.push({ key: `m${f.AssetID}`, kind: 'missing', f, path: f.Path, project: f.ProjectName });
    }
  }
  for (const n of s.NewFiles || []) {
    rows.push({ key: `n${n.ProjectID}:${n.Path}`, kind: n.RenamedFrom ? 'moved' : 'new', n, path: n.Path, project: n.ProjectName, blocked: n.Problem,
      ro: (s.Projects || []).some((p) => p.ID === n.ProjectID && p.ReadOnly) });
  }
  return rows;
}

const KIND = {
  changed: ['Cambiado', 'pencil', 'warn'],
  new: ['Nuevo', 'plus', 'warn'],
  moved: ['Renombrado o movido', 'folder', 'warn'],
  missing: ['Borrado en esta PC', 'trash-2', 'neg'],
};

// Se marcan para subir (nuevo o cambiado) o para borrar en 3D-Vault (borrado en la PC).
const uploadKind = (r) => (r.kind === 'changed' || r.kind === 'new') && !r.blocked;
const pickable = (r) => uploadKind(r) || r.kind === 'missing';

function renderChanges(s) {
  const rows = changeRows(s);
  if (!changed('changes', rows)) return;
  const keys = new Set(rows.map((r) => r.key));
  for (const k of selected) if (!keys.has(k)) selected.delete(k);
  for (const r of rows) {
    // Lo que bloqueaste y cambiaste, o lo nuevo que pusiste, casi siempre es para subir.
    if (((r.kind === 'changed' && r.f.LockedHere) || r.kind === 'new') && uploadKind(r) && !autoPicked.has(r.key)) {
      selected.add(r.key);
      autoPicked.add(r.key);
    }
  }

  if (!rows.length) {
    $('changes').replaceChildren(el('div', { class: 'empty big-empty' }, icon('circle-check'), 'Todo lo de esta PC ya está en 3D-Vault.'));
    updateCommit(rows);
    return;
  }
  const markable = rows.filter(pickable);
  const all = el('input', { type: 'checkbox', id: 'pick-all', 'aria-label': 'Marcar todo',
    checked: markable.length > 0 && markable.every((r) => selected.has(r.key)), disabled: !markable.length });
  $('changes').replaceChildren(el('ul', { class: 'panel change-list' },
    el('li', { class: 'change-head' }, el('label', { class: 'check' }, all, 'Marcar todo')),
    rows.map((r) => {
      const [label, mark, tone] = KIND[r.kind];
      const box = pickable(r)
        ? el('input', { type: 'checkbox', 'data-key': r.key, checked: selected.has(r.key), 'aria-label': `${r.kind === 'missing' ? 'Borrar' : 'Subir'} ${r.path}` })
        : el('span', { class: 'box-gap' });
      return el('li', { class: 'change-row' }, box,
        el('div', { class: 'change-main' },
          el('p', { class: 'change-path' }, r.path),
          el('p', { class: 'meta' }, el('span', { class: `state ${tone}` }, icon(mark), label), ` · ${r.project}`,
            r.n?.RenamedFrom && ` · antes: ${r.n.RenamedFrom.Path}`, r.blocked && el('span', { class: 'blocked' }, ` · ${r.blocked}`))),
        el('div', { class: 'row-actions' },
          r.kind === 'new' && r.ro && relocateControl(r),
          r.kind === 'moved' && el('button', { class: 'btn primary', type: 'button', 'data-act': 'move', 'data-id': r.n.RenamedFrom.AssetID, 'data-path': r.path }, icon('folder'), 'Mover también en 3D-Vault'),
          r.kind === 'missing' && el('button', { class: 'btn', type: 'button', 'data-act': 'recover', 'data-id': r.f.AssetID }, icon('download'), 'Recuperar'),
          r.kind === 'missing' && el('button', { class: 'btn danger', type: 'button', 'data-act': 'delete', 'data-id': r.f.AssetID, 'data-path': r.path }, icon('trash-2'), 'Borrar en 3D-Vault')));
    })));
  updateCommit(rows);
}

// relocateControl: un archivo nuevo en una carpeta de solo lectura se puede llevar,
// tal cual, a otro proyecto de esta PC donde sí se sube.
function relocateControl(r) {
  const targets = (state.Projects || []).filter((p) => p.Selected && !p.ReadOnly && p.ID !== r.n.ProjectID);
  if (!targets.length) return null;
  return el('span', { class: 'req-set' },
    el('select', { class: 'input compact', 'aria-label': `Proyecto al que mover ${r.path}` }, targets.map((p) => el('option', { value: p.ID }, p.Name))),
    el('button', { class: 'btn primary', type: 'button', 'data-act': 'relocate', 'data-id': r.n.ProjectID, 'data-path': r.path }, icon('folder'), 'Mover allí'));
}

// renderUpload muestra en Cambios el avance de la subida: qué archivo de la tanda,
// cuál y cuánto lleva. Antes de subir, la app calcula la huella del archivo: ahí
// la barra no tiene porcentaje.
function renderUpload(s) {
  const st = s.Status;
  const box = $('upload-progress');
  const on = Boolean(st.UploadFile || st.UploadCount);
  box.hidden = !on;
  if (!on) return;
  const step = st.UploadCount > 1 ? `Subiendo ${st.UploadIndex} de ${st.UploadCount}` : 'Subiendo';
  const bar = $('up-bar');
  $('up-file').textContent = st.UploadFile || '';
  if (st.UploadFile && st.TotalBytes > 0) {
    const done = Math.min(st.DoneBytes, st.TotalBytes);
    $('up-title').textContent = `${step} · ${Math.floor(100 * done / st.TotalBytes)} %`;
    $('up-bytes').textContent = ` · ${formatBytes(done)} de ${formatBytes(st.TotalBytes)}`;
    bar.max = st.TotalBytes;
    bar.value = done;
  } else {
    $('up-title').textContent = st.UploadFile ? `${step} · preparando el archivo…` : `${step}…`;
    $('up-bytes').textContent = '';
    bar.removeAttribute('value'); // sin valor: barra en movimiento
  }
}

function updateCommit(rows = changeRows(state)) {
  const n = rows.filter((r) => uploadKind(r) && selected.has(r.key)).length;
  $('commit').hidden = !rows.some(uploadKind);
  const btn = $('commit-btn');
  btn.replaceChildren(icon('upload'), n ? `Subir ${plural(n, 'archivo', 'archivos')}` : 'Marca qué subir');
  btn.disabled = n === 0;

  const gone = rows.filter((r) => r.kind === 'missing' && selected.has(r.key)).length;
  $('bulk-delete').hidden = !rows.some((r) => r.kind === 'missing');
  const del = $('delete-btn');
  if (!del.classList.contains('busy')) {
    del.replaceChildren(icon('trash-2'), gone ? `Borrar ${plural(gone, 'archivo', 'archivos')} en 3D-Vault` : 'Marca qué borrar en 3D-Vault');
    del.disabled = gone === 0;
  }
}

$('changes').addEventListener('change', (e) => {
  const t = e.target;
  if (t.id === 'pick-all') {
    for (const r of changeRows(state)) if (pickable(r)) t.checked ? selected.add(r.key) : selected.delete(r.key);
    $('changes').querySelectorAll('input[data-key]').forEach((b) => { b.checked = t.checked; });
  } else if (t.dataset.key) {
    t.checked ? selected.add(t.dataset.key) : selected.delete(t.dataset.key);
  }
  updateCommit();
});

$('commit').addEventListener('submit', async (e) => {
  e.preventDefault();
  const rows = changeRows(state).filter((r) => uploadKind(r) && selected.has(r.key));
  const items = rows.map((r) => r.kind === 'new' ? { ProjectID: r.n.ProjectID, Path: r.n.Path } : { AssetID: r.f.AssetID });
  let results = [];
  const ok = await run($('commit-btn'), async () => {
    results = await post('upload', { Comment: $('comment').value, Release: $('release').checked, Items: items });
  });
  if (!ok) return;
  const failed = results.filter((r) => r.Error);
  const done = results.length - failed.length;
  if (done) toast(`${plural(done, 'archivo subido', 'archivos subidos')}.`);
  for (const f of failed) toast(`${f.Path}: ${f.Error}`, 'error');
  if (!failed.length) {
    $('comment').value = '';
    selected.clear();
    drawn.changes = null;
    render();
  }
});

// deleteMany borra en 3D-Vault, con una sola pregunta, los archivos marcados
// ({id, path}). Van a la Papelera del proyecto: se recuperan desde la web. line
// muestra por cuál va. Devuelve los ids que se borraron.
async function deleteMany(button, rows, line, question) {
  if (!rows.length || !await ask(question, { ok: 'Borrar', danger: true, list: rows.slice(0, 8).map((r) => r.path).concat(rows.length > 8 ? [`y ${rows.length - 8} más`] : []) })) return [];
  const done = [];
  const failed = [];
  await run(button, async () => {
    for (const [i, r] of rows.entries()) {
      line.textContent = `Borrando ${i + 1} de ${rows.length}: ${r.path}`;
      try {
        await post('delete', { AssetID: r.id });
        done.push(r.id);
      } catch (err) {
        failed.push(`${r.path}: ${err.message}`);
      }
    }
  });
  // El resumen queda a la vista: los avisos se van solos.
  line.textContent = failed.length ? `${plural(done.length, 'borrado', 'borrados')}. No se pudo: ${failed.join('; ')}` : '';
  if (done.length) toast(`${plural(done.length, 'archivo borrado', 'archivos borrados')} en 3D-Vault.`);
  for (const f of failed) toast(f, 'error');
  return done;
}

// Borrar en 3D-Vault, de una vez, lo marcado que se borró en esta PC.
$('delete-btn').addEventListener('click', async () => {
  const rows = changeRows(state).filter((r) => r.kind === 'missing' && selected.has(r.key));
  const n = plural(rows.length, 'archivo', 'archivos');
  const done = await deleteMany($('delete-btn'), rows.map((r) => ({ id: r.f.AssetID, path: r.path })), $('delete-progress'),
    `¿Borrar ${n} en 3D-Vault para todos? Quedan en la Papelera del proyecto y se pueden recuperar desde la web.`);
  for (const r of rows) if (done.includes(r.f.AssetID)) selected.delete(r.key);
  drawn.changes = null;
  render();
});

// ---------- archivos ----------

function fileState(f) {
  if (f.Busy) return ['Trabajando…', 'loader-circle', 'busy-state'];
  if (f.Status === 'missing') return ['Borrado en esta PC', 'trash-2', 'neg'];
  if (f.Lock && !f.LockedHere && !f.LockedElsewhere) return [`Lo edita ${f.Lock.display_name}`, 'lock', 'other'];
  if (f.Status === 'changed') return ['Cambios sin subir', 'upload', 'warn'];
  if (f.LockedHere) return ['Lo editas tú', 'lock-open', 'pos'];
  if (f.LockedElsewhere) return ['Lo editas en otra PC', 'lock', 'other'];
  if (f.HeadVersion > f.LocalVersion) return ['Bajando…', 'download', 'busy-state'];
  return ['Al día', 'circle-check', 'pos'];
}

// Carpetas abiertas o cerradas a mano. Las demás siguen la regla de isOpen.
const openFolders = new Map();
const collator = new Intl.Collator('es', { sensitivity: 'base', numeric: true });

function buildTree(files) {
  const root = { key: '', name: '', folders: new Map(), files: [], count: 0 };
  for (const f of files) {
    const parts = f.Path.split('/');
    const node = [f.ProjectName, ...parts.slice(0, -1)].reduce((parent, name) => {
      parent.count++;
      const key = `${parent.key}/${name.toLowerCase()}`;
      if (!parent.folders.has(key)) parent.folders.set(key, { key, name, folders: new Map(), files: [], count: 0, updated: '', by: '', project: parent === root ? f.ProjectID : 0 });
      const child = parent.folders.get(key);
      // Lo último que se subió dentro: la «fecha de modificación» de la carpeta.
      if (known(f.UpdatedAt) && f.UpdatedAt > child.updated) [child.updated, child.by] = [f.UpdatedAt, f.UploadedBy || ''];
      return child;
    }, root);
    node.count++;
    node.files.push({ f, name: parts.at(-1) });
  }
  return root;
}

// Al empezar se ven abiertos los proyectos y las carpetas que son el único camino.
function isOpen(node, parent, depth, searching) {
  if (searching) return true;
  return openFolders.get(node.key) ?? (depth === 0 || (parent.folders.size === 1 && !parent.files.length));
}

function folderItems(node, depth, searching) {
  const folders = [...node.folders.values()].sort((a, b) => collator.compare(a.name, b.name));
  const files = node.files.sort((a, b) => collator.compare(a.name, b.name));
  return [...folders.map((c) => folderItem(c, node, depth, searching)), ...files.map((x) => fileItem(x.f, x.name))];
}

function folderItem(node, parent, depth, searching) {
  const list = el('ul', { class: 'file-tree' });
  // En la fila del proyecto: dónde está en esta PC y cuánto ocupa.
  const p = node.project ? state.Projects.find((x) => x.ID === node.project) : null;
  const box = el('details', { open: isOpen(node, parent, depth, searching) },
    el('summary', { 'data-focus': node.key }, icon('folder'), el('span', { class: 'file-name' }, node.name),
      p?.Badge && el('span', { class: `pill ${p.ReadOnly ? 'warn' : 'info'} tree-badge`, title: p.Badge }, p.ReadOnly ? p.Badge.replace(' · Visor', ' · solo lectura') : p.Badge),
      p && el('span', { class: 'meta project-where', title: p.Dir }, `${formatBytes(p.LocalBytes)} · ${p.Dir}`),
      node.updated && el('span', { class: 'meta folder-date', title: `Lo último que se subió aquí${node.by ? `, por ${node.by}` : ''}` }, `modificado ${dateOf(node.updated)}`),
      el('span', { class: 'meta' }, String(node.count)),
      p && el('button', { class: 'btn ghost', type: 'button', 'data-act': 'folders', 'data-id': p.ID, 'data-focus': `c${p.ID}` }, icon('folder'), 'Carpetas')), list);
  // Lo de una carpeta cerrada se dibuja al abrirla: puede haber miles de archivos.
  const fill = () => { if (box.open && !list.childElementCount) list.append(...folderItems(node, depth + 1, searching)); };
  fill();
  // No en 'toggle': llega tarde, y si la lista se redibuja antes, el clic se pierde.
  box.firstChild.addEventListener('click', (e) => {
    e.preventDefault();
    if (e.target.closest('button')) return; // el botón Carpetas no abre ni cierra
    box.open = !box.open;
    if (!searching) openFolders.set(node.key, box.open);
    fill();
  });
  return el('li', {}, box);
}

function fileItem(f, name) {
  const [label, mark, tone] = fileState(f);
  const other = f.Lock && !f.LockedHere && !f.LockedElsewhere;
  return el('li', { class: 'file-row' },
    el('input', { type: 'checkbox', 'data-file': f.AssetID, 'data-focus': `s${f.AssetID}`, checked: pickedFiles.has(f.AssetID), disabled: f.ReadOnly, title: f.ReadOnly ? 'Solo lectura: no puedes borrarlo' : undefined, 'aria-label': `Marcar ${f.Path}` }),
    el('div', { class: 'change-main' },
      el('p', { class: 'change-path' }, name),
      el('p', { class: 'meta' }, el('span', { class: `state ${tone}` }, icon(mark), label), ` · v${f.LocalVersion || f.HeadVersion} · ${formatBytes(f.SizeBytes)}`,
        known(f.UpdatedAt) && ` · modificado ${dateOf(f.UpdatedAt)}${f.UploadedBy ? ` por ${f.UploadedBy}` : ''}`,
        f.ReadOnly && ' · solo lectura')),
    el('div', { class: 'row-actions' },
      !f.Lock && !f.ReadOnly && f.Status !== 'missing' && el('button', { class: 'btn primary', type: 'button', 'data-act': 'lock', 'data-id': f.AssetID, 'data-focus': `l${f.AssetID}`, 'aria-label': `Bloquear ${f.Path}` }, icon('lock'), 'Bloquear'),
      f.LockedHere && el('button', { class: 'btn', type: 'button', 'data-act': 'unlock', 'data-id': f.AssetID, 'data-focus': `l${f.AssetID}`, 'data-changed': f.Status === 'changed' || undefined, 'aria-label': `Liberar ${f.Path}` }, icon('lock-open'), 'Liberar'),
      other && el('button', { class: 'btn', type: 'button', 'data-act': 'askunlock', 'data-id': f.AssetID, 'data-who': f.Lock.display_name, 'data-focus': `u${f.AssetID}`, 'aria-label': `Pedir a ${f.Lock.display_name} que libere ${f.Path}` }, icon('hand'), 'Pedir que lo libere'),
      f.LockedElsewhere && el('button', { class: 'btn', type: 'button', 'data-act': 'takeover', 'data-id': f.AssetID, 'data-focus': `l${f.AssetID}`, 'aria-label': `Traer a esta PC el bloqueo de ${f.Path}` }, icon('lock'), 'Traer el bloqueo a esta PC'),
      el('button', { class: 'btn ghost icon-only', type: 'button', 'data-act': 'history', 'data-id': f.AssetID, 'data-focus': `h${f.AssetID}`, title: 'Versiones anteriores', 'aria-label': `Versiones anteriores de ${f.Path}` }, icon('history')),
      el('button', { class: 'btn ghost icon-only', type: 'button', 'data-act': 'open', 'data-path': `${f.ProjectName}/${f.Path}`, 'data-focus': `o${f.AssetID}`, title: 'Abrir su carpeta', 'aria-label': `Abrir la carpeta de ${f.Path}` }, icon('folder'))));
}

// Archivos marcados para borrarlos de una vez, y los que se ven ahora con el filtro.
const pickedFiles = new Set();
let shownFiles = [];

function updateFilesBar() {
  const n = pickedFiles.size;
  $('files-bar').hidden = !shownFiles.length;
  $('files-all').checked = n > 0 && n === shownFiles.length;
  $('files-all').indeterminate = n > 0 && n < shownFiles.length;
  const del = $('files-delete');
  if (!del.classList.contains('busy')) {
    del.replaceChildren(icon('trash-2'), n ? `Borrar en 3D-Vault (${n})` : 'Marca qué borrar');
    del.disabled = n === 0;
  }
}

function renderFiles(s) {
  const q = $('filter').value.trim().toLowerCase();
  const everything = $('all-files').checked;
  // Lo que bloqueaste tú se ve siempre, para poder liberarlo.
  const listed = (s.Files || []).filter((f) => everything || /\.blend$/i.test(f.Path) || f.LockedHere || f.LockedElsewhere);
  const files = listed.filter((f) => !q || f.Path.toLowerCase().includes(q));
  if (!changed('files', [files, q, everything, s.Projects])) return;
  // Solo se borra lo que está a la vista (y no es de solo lectura): lo demás se desmarca.
  shownFiles = files.filter((f) => !f.ReadOnly);
  const ids = new Set(shownFiles.map((f) => f.AssetID));
  for (const id of pickedFiles) if (!ids.has(id)) pickedFiles.delete(id);
  updateFilesBar();
  $('files-sub').textContent = `${plural(listed.length, 'archivo', 'archivos')}${everything ? '' : ' .blend'} en esta PC. Bloquea un archivo antes de editarlo: así nadie más lo cambia a la vez.`;
  if (!files.length) {
    $('files').replaceChildren(el('div', { class: 'empty' }, (s.Files || []).length ? 'Ningún archivo coincide.' : 'Elige un proyecto en Proyectos para bajar sus archivos.'));
    return;
  }
  const focused = $('files').contains(document.activeElement) ? document.activeElement.dataset.focus : null;
  $('files').replaceChildren(el('ul', { class: 'panel file-tree' }, folderItems(buildTree(files), 0, Boolean(q))));
  if (focused) $('files').querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
}
$('filter').addEventListener('input', () => renderFiles(state));
$('files').addEventListener('change', (e) => {
  const id = Number(e.target.dataset.file);
  if (!id) return;
  e.target.checked ? pickedFiles.add(id) : pickedFiles.delete(id);
  updateFilesBar();
});
$('files-all').addEventListener('change', (e) => {
  for (const f of shownFiles) e.target.checked ? pickedFiles.add(f.AssetID) : pickedFiles.delete(f.AssetID);
  $('files').querySelectorAll('input[data-file]:not(:disabled)').forEach((b) => { b.checked = e.target.checked; });
  updateFilesBar();
});
$('files-delete').addEventListener('click', async () => {
  const rows = shownFiles.filter((f) => pickedFiles.has(f.AssetID)).map((f) => ({ id: f.AssetID, path: `${f.ProjectName}/${f.Path}` }));
  const done = await deleteMany($('files-delete'), rows, $('files-progress'),
    `¿Borrar ${plural(rows.length, 'archivo', 'archivos')} en 3D-Vault? Se borran para todos, también de esta PC. Quedan en la Papelera del proyecto y se pueden recuperar desde la web.`);
  for (const id of done) pickedFiles.delete(id);
  drawn.files = null;
  render();
});
$('all-files').addEventListener('change', () => renderFiles(state));

// ---------- proyectos ----------

let projectsDirty = false;
function renderProjects(s) {
  if (projectsDirty || !changed('projects', s.Projects)) return;
  const list = s.Projects || [];
  $('projects').replaceChildren(...(list.length
    ? list.map((p) => el('li', {}, el('label', { class: 'check project-pick' },
      el('input', { type: 'checkbox', value: p.ID, checked: p.Selected }), icon('folder'),
      el('span', {}, p.Name, p.Badge && el('span', { class: `pill ${p.ReadOnly ? 'warn' : 'info'} project-badge`, title: p.ReadOnly ? 'Puedes verla y bajarla, no cambiarla' : '' }, p.Badge), el('span', { class: 'meta' }, [
        p.Selected ? `${formatBytes(p.LocalBytes)} en ${p.Dir}` : 'No está en esta PC',
        p.Excluded?.length ? ` · ${plural(p.Excluded.length, 'carpeta', 'carpetas')} sin sincronizar` : '',
      ].join('')))),
      el('button', { class: 'btn', type: 'button', 'data-act': 'folders', 'data-id': p.ID }, icon('folder'), 'Carpetas')))
    : [el('li', { class: 'empty' }, 'No tienes proyectos. Pide que te den acceso a uno.')]));
}
$('projects').addEventListener('change', () => { projectsDirty = true; });
$('projects-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const ids = [...$('projects').querySelectorAll('input:checked')].map((b) => Number(b.value));
  if (await run(e.submitter, () => post('projects', { Selected: ids }), 'Listo. Los proyectos elegidos se bajan en segundo plano.')) {
    projectsDirty = false;
    drawn.projects = null;
    render();
  }
});

// ---------- carpetas que se sincronizan en esta PC ----------

// chooseFolders muestra el árbol de carpetas del proyecto en el servidor y guarda
// las que esta PC no sincroniza. Es el mismo árbol que en la web.
async function chooseFolders(button, projectId) {
  let data;
  if (!await run(button, async () => { data = await post('folders', { ProjectID: projectId }); })) return;
  const project = state.Projects.find((p) => p.ID === projectId);
  const tree = folderTree(data.snapshot);
  if (!tree.children.length) {
    toast('Este proyecto todavía no tiene carpetas: se baja entero.');
    return;
  }
  const excluded = (data.excluded || []).map(keyOf);
  const checked = new Map();
  const parent = new Map();
  const all = [];
  const visit = (n, up) => {
    for (const c of n.children) {
      checked.set(c.key, !underAny(c.path, excluded));
      parent.set(c.key, up);
      all.push(c);
      visit(c, c);
    }
  };
  visit(tree, null);
  const below = (n) => n.children.flatMap((c) => [c, ...below(c)]);

  const boxes = new Map();
  const draw = () => {
    for (const n of all) {
      const box = boxes.get(n.key);
      const mixed = checked.get(n.key) && below(n).some((c) => !checked.get(c.key));
      box.checked = checked.get(n.key) && !mixed;
      box.indeterminate = mixed;
    }
    // Se guardan solo las carpetas sin marcar cuya carpeta de arriba sí lo está.
    const out = all.filter((n) => !checked.get(n.key) && (!parent.get(n.key) || checked.get(parent.get(n.key).key)));
    const left = tree.bytes - out.reduce((sum, n) => sum + n.bytes, 0);
    $('folders-total').textContent = `En esta PC: ${formatBytes(left)} de ${formatBytes(tree.bytes)}.`;
    const every = all.every((n) => checked.get(n.key));
    $('folders-all').checked = every;
    $('folders-all').indeterminate = !every && all.some((n) => checked.get(n.key));
    return out;
  };
  const branch = (n) => {
    const box = el('input', { type: 'checkbox', 'aria-label': n.path });
    box.addEventListener('change', () => {
      for (const c of [n, ...below(n)]) checked.set(c.key, box.checked);
      // Marcar una subcarpeta marca también las que la contienen.
      if (box.checked) for (let up = parent.get(n.key); up; up = parent.get(up.key)) checked.set(up.key, true);
      draw();
    });
    boxes.set(n.key, box);
    const label = el('span', { class: 'folder-line' }, box, el('span', { class: 'folder-name' }, n.name),
      el('span', { class: 'sub' }, `${formatBytes(n.bytes)} · ${plural(n.files, 'archivo', 'archivos')}`));
    if (!n.children.length) return el('li', {}, label);
    return el('li', {}, el('details', { open: n.path.split('/').length < 2 }, el('summary', {}, label), el('ul', {}, ...n.children.map(branch))));
  };
  $('folders-tree').replaceChildren(el('ul', {}, ...tree.children.map(branch)));
  $('folders-all').onchange = () => {
    for (const n of all) checked.set(n.key, $('folders-all').checked);
    draw();
  };
  draw();

  $('folders-title').textContent = `${project?.Name || 'Proyecto'}: carpetas que se sincronizan`;
  const dialog = $('folders-dialog');
  dialog.returnValue = '';
  dialog.showModal();
  await new Promise((resolve) => dialog.addEventListener('close', resolve, { once: true }));
  if (dialog.returnValue !== 'ok') return;
  const out = draw();
  await run(button, () => post('exclude', { ProjectID: projectId, Folders: out.map((n) => n.path) }),
    out.length ? 'Guardado. Las carpetas sin marcar se quitan de esta PC en unos segundos.' : 'Guardado. Se sincronizan todas las carpetas.');
}

async function createProject() {
  const dialog = $('create-dialog');
  $('create-name').value = '';
  dialog.returnValue = '';
  dialog.showModal();
  await new Promise((resolve) => dialog.addEventListener('close', resolve, { once: true }));
  const name = $('create-name').value.trim();
  if (dialog.returnValue !== 'ok' || !name) return;
  let created;
  if (await run(null, async () => { created = await post('create', { Name: name }); })) {
    toast(`Proyecto ${created.Name} creado. Su carpeta ya está en esta PC.`);
    drawn.projects = null;
    projectsDirty = false;
    render();
  }
}

// ---------- versiones de un archivo ----------

async function showHistory(button, id) {
  let versions;
  if (!await run(button, async () => { versions = await post('versions', { AssetID: id }); })) return;
  const f = (state.Files || []).find((x) => x.AssetID === id);
  const head = Math.max(...versions.map((v) => v.number));
  $('history-title').textContent = `Versiones de ${f?.Path.split('/').pop() || 'este archivo'}`;
  $('history-list').replaceChildren(...versions.map((v) => el('li', { class: 'history-row' },
    el('div', { class: 'change-main' },
      el('p', { class: 'change-path' }, `v${v.number}`, v.number === head && el('span', { class: 'pill info' }, 'La última'),
        v.number === f?.LocalVersion && v.number !== head && el('span', { class: 'pill warn' }, 'La que tienes')),
      el('p', {}, v.comment || 'Sin comentario'),
      el('p', { class: 'meta' }, `${v.uploaded_by} · ${dateOf(v.created_at)} · ${formatBytes(v.size_bytes)}`)),
    el('div', { class: 'row-actions' },
      el('button', { class: 'btn', type: 'button', 'data-act': 'savecopy', 'data-id': id, 'data-n': v.number, 'aria-label': `Guardar una copia de la v${v.number}` }, icon('download'), 'Guardar una copia'),
      v.number !== head && el('button', { class: 'btn', type: 'button', 'data-act': 'restore', 'data-id': id, 'data-n': v.number, 'data-head': head, 'aria-label': `Volver a la v${v.number}` }, icon('rotate-ccw'), 'Volver a esta versión')))));
  $('history-dialog').showModal();
}

// ---------- avisos ----------

const KIND_LABEL = { liberar: ['Te piden un archivo', 'warn'], mencion: ['Mención', 'info'], mencion_solicitud: ['Mención', 'info'], solicitud_revisar: ['Por revisar', 'info'], subida: ['Subida', 'info'], compartida: ['Compartida contigo', 'info'] };

let seenBusy = false;
async function markSeen() {
  if (seenBusy || !(state.Notices || []).some((n) => !n.seen)) return;
  seenBusy = true;
  await post('seen').catch(() => {}); // si falla, se reintenta al volver a la pestaña
  seenBusy = false;
}

function renderNotices(s) {
  const list = s.Notices || [];
  const unread = list.filter((n) => !n.seen).length;
  $('count-avisos').hidden = !unread;
  $('count-avisos').textContent = unread;
  if (unread && currentTab() === 'avisos' && !document.hidden) markSeen();
  // Un archivo que alguien te pide se ve arriba mientras lo sigas teniendo bloqueado.
  const held = new Map((s.Files || []).filter((f) => f.LockedHere || f.LockedElsewhere).map((f) => [f.AssetID, f]));
  const asks = list.filter((n) => n.kind === 'liberar' && held.has(n.asset_id));
  if (!changed('notices', [list, asks.map((n) => n.id)])) return;
  if (currentTab() === 'solicitudes' && list.some((n) => n.request_id && !n.seen)) loadRequests();
  const urgent = [...new Map(asks.map((n) => [n.asset_id, n])).values()];
  $('notices').replaceChildren(
    ...urgent.map((n) => {
      const f = held.get(n.asset_id);
      return el('div', { class: 'notice warn-notice' }, icon('hand'), el('span', {}, n.message),
        el('button', { class: 'btn primary', type: 'button', 'data-act': 'unlock', 'data-id': f.AssetID, 'data-changed': f.Status === 'changed' || undefined }, icon('lock-open'), 'Liberar'));
    }),
    list.length
      ? el('ul', { class: 'panel notice-list' }, list.map((n) => {
        const [label, tone] = KIND_LABEL[n.kind] || (n.request_id ? ['Solicitud', 'wait'] : ['Aviso', '']);
        return el('li', { class: n.seen ? '' : 'unread' },
          el('span', { class: `pill ${tone}` }, label),
          el('div', { class: 'change-main' }, el('p', {}, n.message), el('p', { class: 'meta' }, dateOf(n.created_at))),
          n.request_id ? el('button', { class: 'btn ghost', type: 'button', 'data-act': 'req-open', 'data-id': n.request_id }, 'Ver solicitud') : '');
      }))
      : el('p', { class: 'empty' }, 'No tienes avisos.'));
}

// ---------- solicitudes ----------

let me = null; // la cuenta: id y rol, para saber qué puede hacer
const canAssign = () => me?.role === 'admin' || me?.role === 'desarrollador';
const STATUS = { abierta: ['Abierta', 'warn'], en_curso: ['En curso', 'info'], por_revisar: ['Por revisar', 'wait'], resuelta: ['Resuelta', 'pos'] };
const dayOf = (iso) => new Date(iso).toLocaleDateString('es', { day: 'numeric', month: 'short' });
const hoursOf = (min) => `${String(Math.round(min / 6) / 10).replace('.', ',')} h`;

let loadingRequests = null;
function loadRequests() {
  loadingRequests ??= (async () => {
    try {
      me ??= await api('GET', '/api/me');
      $('req-new').hidden = !canAssign();
      const [mine, free, asked] = await Promise.all([
        api('GET', '/api/requests?ver=mias'), api('GET', '/api/requests?ver=libres'),
        canAssign() ? api('GET', '/api/requests?ver=pedidas') : null]);
      $('requests').replaceChildren(
        requestGroup('Asignadas a mí', mine, 'No tienes solicitudes asignadas.'),
        requestGroup('Libres', free, 'No hay solicitudes libres. Cuando alguien pida algo sin asignarlo, aparece aquí.'),
        asked ? requestGroup('Las que pedí', asked, 'Todavía no pediste nada.') : '');
    } catch (err) {
      $('requests').replaceChildren(el('p', { class: 'notice' }, `No se pudieron cargar las solicitudes: ${err.message}`));
    } finally {
      $('requests').removeAttribute('aria-busy');
      loadingRequests = null;
    }
  })();
  return loadingRequests;
}

// Lo abierto primero, por fecha de entrega; lo resuelto, plegado al final.
function requestGroup(title, list, empty) {
  const due = (r) => known(r.DueAt) ? r.DueAt : '9'; // sin fecha, al final
  const open = list.filter((r) => r.Status !== 'resuelta').sort((a, b) => due(a).localeCompare(due(b)));
  const done = list.filter((r) => r.Status === 'resuelta');
  return el('section', { class: 'req-group' },
    el('div', { class: 'ledger-head' }, el('h2', {}, title, ' ', el('span', { class: 'count' }, String(open.length)))),
    open.length ? el('ul', { class: 'req-list' }, open.map(requestCard)) : el('p', { class: 'empty' }, empty),
    done.length ? el('details', { class: 'req-done' }, el('summary', {}, plural(done.length, 'resuelta', 'resueltas')), el('ul', { class: 'req-list' }, done.map(requestCard))) : '');
}

function requestCard(r) {
  const [label, tone] = r.Status === 'en_curso' && !r.Progress ? ['Asignada', 'info'] : STATUS[r.Status] || [r.Status, ''];
  const late = r.Status !== 'resuelta' && known(r.DueAt) && new Date(r.DueAt) < new Date();
  const mineToDo = r.AssigneeID === me.id && r.Status === 'en_curso';
  const owner = r.CreatedBy === me.id || me.is_admin;
  const where = [r.ProjectName, r.Folder].filter(Boolean).join(' / ');
  const act = (name, text, cls = 'btn') => el('button', { class: cls, type: 'button', 'data-act': 'req', 'data-do': name, 'data-id': r.ID }, text);
  return el('li', { class: 'panel req-card' },
    el('div', { class: 'req-head' }, el('h3', {}, r.Title), el('span', { class: `pill ${tone}` }, label), late && el('span', { class: 'pill neg' }, 'Atrasada')),
    el('p', { class: 'meta' }, [where, `pedida por ${r.Author}`, r.Assignee ? `la hace ${r.Assignee}` : 'libre'].filter(Boolean).join(' · ')),
    r.Body && el('p', { class: 'req-body' }, r.Body),
    el('div', { class: 'req-progress' },
      el('progress', { max: 100, value: r.Progress, 'aria-label': `Avance de ${r.Title}` }), el('b', {}, `${r.Progress} %`),
      el('span', { class: 'meta' }, r.EstimateMinutes ? `estimado ${hoursOf(r.EstimateMinutes)}` : 'sin estimación', ' · ',
        known(r.DueAt) ? el('span', { class: late ? 'late' : '' }, `para el ${dayOf(r.DueAt)}`) : 'sin fecha')),
    el('div', { class: 'row-actions' },
      r.Status === 'abierta' && !r.AssigneeID && act('tomar', 'Tomarla', 'btn primary'),
      mineToDo && el('span', { class: 'req-set' },
        el('input', { class: 'input compact', type: 'number', min: 0, max: 100, step: 5, value: r.Progress, 'aria-label': `Avance de ${r.Title}, en %` }),
        act('avance', 'Guardar avance')),
      mineToDo && act('terminar', 'Terminé: enviar a revisión', 'btn primary'),
      owner && r.Status === 'por_revisar' && act('resolver', 'Resolver', 'btn primary'),
      owner && r.Status === 'en_curso' && act('resolver', 'Resolver'),
      owner && r.Status === 'por_revisar' && act('reabrir', 'Devolver'),
      owner && r.Status === 'resuelta' && act('reabrir', 'Volver a abrir'),
      el('button', { class: 'btn ghost', type: 'button', 'data-act': 'req-open', 'data-id': r.ID }, 'Mensajes')));
}

const REQ_DONE = { tomar: 'Es tuya. Marca el avance a medida que trabajes.', avance: 'Avance guardado.', terminar: 'Lista para revisar: se le avisó a quien la pidió.', resolver: 'Solicitud resuelta.', reabrir: 'Solicitud devuelta: vuelve a estar en curso.' };

async function changeRequest(b) {
  const body = { action: b.dataset.do };
  if (body.action === 'avance') {
    body.progress = Number(b.previousElementSibling.value);
    if (!Number.isInteger(body.progress) || body.progress < 0 || body.progress > 100) {
      toast('El avance va de 0 a 100 %.', 'error');
      return;
    }
  }
  if (await run(b, () => api('POST', `/api/requests/${b.dataset.id}`, body), REQ_DONE[body.action])) await loadRequests();
}

// openRequest muestra los mensajes de una solicitud y deja escribir uno.
let openRequestId = 0;
async function openRequest(button, id) {
  let r;
  if (!await run(button, async () => { r = await api('GET', `/api/requests/${id}`); })) return;
  openRequestId = id;
  drawRequest(r);
  if (!$('req-dialog').open) $('req-dialog').showModal();
}

function drawRequest(r) {
  const [label] = STATUS[r.Status] || [r.Status];
  $('req-title').textContent = r.Title;
  $('req-meta').textContent = `${label} · ${r.Progress} % · pedida por ${r.Author}${r.Assignee ? ` · la hace ${r.Assignee}` : ''}`;
  const comments = r.Comments || [];
  $('req-thread').replaceChildren(
    el('li', {}, el('p', { class: 'meta' }, `${r.Author} · ${dateOf(r.CreatedAt)}`), el('p', {}, r.Body)),
    ...comments.map((c) => c.Body.startsWith('· ')
      ? el('li', { class: 'req-event meta' }, `${c.Body.slice(2)} · ${dateOf(c.CreatedAt)}`)
      : el('li', {}, el('p', { class: 'meta' }, `${c.Author} · ${dateOf(c.CreatedAt)}`), el('p', {}, c.Body))));
}

$('req-form').addEventListener('submit', async (e) => {
  if (e.submitter?.value !== 'send') return; // Cerrar
  e.preventDefault();
  const text = $('req-message').value.trim();
  if (!text) {
    $('req-message').focus();
    return;
  }
  let r;
  if (await run(e.submitter, async () => { r = await api('POST', `/api/requests/${openRequestId}`, { action: 'mensaje', body: text }); }, 'Mensaje enviado.')) {
    $('req-message').value = '';
    drawRequest(r);
  }
});

async function newRequest(button) {
  let people;
  if (!await run(button, async () => { people = await api('GET', '/api/people'); })) return;
  $('nr-project').replaceChildren(el('option', { value: 0 }, 'Sin proyecto'), ...(state.Projects || []).map((p) => el('option', { value: p.ID }, p.Name)));
  $('nr-assignee').replaceChildren(el('option', { value: 0 }, 'Libre: la toma quien pueda'),
    ...people.map((p) => el('option', { value: p.id }, `${p.display_name} (${p.role})`)));
  $('new-req-form').reset();
  $('new-req-dialog').showModal();
}

$('new-req-form').addEventListener('submit', async (e) => {
  if (e.submitter?.value !== 'ok') return; // Cancelar
  e.preventDefault(); // la ventana se cierra solo si el servidor la acepta
  const body = {
    title: $('nr-title').value.trim(), body: $('nr-body').value.trim(), folder: $('nr-folder').value.trim(),
    project_id: Number($('nr-project').value), assignee_id: Number($('nr-assignee').value),
    estimate: $('nr-estimate').value, due: $('nr-due').value,
  };
  if (await run(e.submitter, () => api('POST', '/api/requests', body), 'Solicitud creada. Quien la tenga asignada recibe un aviso.')) {
    $('new-req-dialog').close();
    await loadRequests();
  }
});

// ---------- ajustes ----------

function renderSettings(s) {
  if (document.activeElement !== $('root') && changed('root', s.Root)) $('root').value = s.Root || '';
  $('paused').checked = s.Paused;
  $('autostart-row').hidden = s.Autostart === null;
  if (s.Autostart !== null) $('autostart').checked = s.Autostart;
  $('server-line').textContent = `Conectado a ${s.Server} como ${s.DisplayName}. Versión ${s.Version}.`;
}

$('root-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const root = $('root').value.trim();
  if (root === state.Root) return;
  if (!await ask(`¿Mover la carpeta de 3D-Vault a ${root}? Lo que ya está se mueve allí.`, { ok: 'Mover' })) return;
  drawn.root = null;
  await run(e.submitter, () => post('root', { Root: root }), 'Carpeta cambiada.');
});
$('paused').addEventListener('change', (e) => run(null, () => post('pause', { Paused: e.target.checked }), e.target.checked ? 'Sincronización en pausa.' : 'Sincronización activada.'));
$('autostart').addEventListener('change', (e) => run(null, () => post('autostart', { Enabled: e.target.checked }), e.target.checked ? '3D-Vault se abrirá al encender la PC.' : 'Ya no se abrirá sola.'));

// ---------- entrar ----------

$('login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const ok = await run(e.submitter, () => post('connect', { Server: $('server').value.trim(), Username: $('username').value, Password: $('password').value }));
  $('password').value = '';
  if (ok) {
    document.querySelectorAll('.toast.error').forEach((t) => t.remove());
    toast(`Hola, ${state.DisplayName}.`);
    location.hash = (state.Projects || []).some((p) => p.Selected) ? '#inicio' : '#proyectos';
    render();
  }
});

// ---------- botones con data-act ----------

const ACTIONS = {
  sync: async (b) => {
    if (!await run(b, () => post('sync'))) return;
    const n = changeRows(state).filter(uploadKind).length;
    toast(n ? `Bajado lo nuevo. ${n === 1 ? 'Tu cambio aún no se sube' : `Tus ${n} cambios aún no se suben`}: ve a Cambios y pulsa Subir.` : 'Todo al día.', n ? 'warn' : 'ok');
  },
  pause: (b) => run(b, () => post('pause', { Paused: !state.Paused }), state.Paused ? 'Sincronización activada.' : 'Sincronización en pausa.'),
  refresh: (b) => { drawn.projects = null; projectsDirty = false; return run(b, () => post('refresh'), 'Lista actualizada.'); },
  'open-root': (b) => run(b, () => post('open', {})),
  open: (b) => run(b, () => post('open', { Path: b.dataset.path })),
  history: (b) => showHistory(b, Number(b.dataset.id)),
  savecopy: (b) => run(b, async () => {
    const { name } = await post('savecopy', { AssetID: Number(b.dataset.id), Number: Number(b.dataset.n) });
    toast(`Copia guardada junto al archivo como ${name}.`);
  }),
  restore: async (b) => {
    const n = Number(b.dataset.n);
    if (!await ask(`¿Volver a la v${n}? Se crea la v${Number(b.dataset.head) + 1} con el contenido de la v${n} y llega a todos. Ninguna versión se pierde.`, { ok: 'Volver a esta versión' })) return;
    if (await run(b, () => post('restore', { AssetID: Number(b.dataset.id), Number: n }), `Listo: el archivo volvió a la v${n}.`)) $('history-dialog').close();
  },
  askunlock: (b) => run(b, () => post('askunlock', { AssetID: Number(b.dataset.id) }), `Listo: ${b.dataset.who} recibirá un aviso de que necesitas este archivo.`),
  req: (b) => changeRequest(b),
  'req-open': (b) => openRequest(b, Number(b.dataset.id)),
  'req-new': (b) => newRequest(b),
  'req-reload': (b) => run(b, () => loadRequests()),
  dismiss: (b) => run(b, () => post('dismiss', { ConflictID: Number(b.dataset.id) })),
  lock: (b) => run(b, () => post('lock', { AssetID: Number(b.dataset.id) }), 'Bloqueado. Ya puedes editarlo.'),
  takeover: async (b) => {
    if (await ask('¿Traer el bloqueo a esta PC? En la otra PC el archivo queda solo de lectura.', { ok: 'Traer aquí' })) {
      await run(b, () => post('lock', { AssetID: Number(b.dataset.id), Takeover: true }), 'El bloqueo ahora está en esta PC.');
    }
  },
  unlock: async (b) => {
    if (b.dataset.changed && !await ask('Tienes cambios sin subir en este archivo. Si lo liberas, otro puede subir encima y tus cambios quedarán como copia aparte. ¿Liberar igual?', { ok: 'Liberar', danger: true })) return;
    await run(b, () => post('unlock', { AssetID: Number(b.dataset.id) }), 'Liberado.');
  },
  recover: (b) => run(b, () => post('recover', { AssetID: Number(b.dataset.id) }), 'Recuperado.'),
  delete: async (b) => {
    if (await ask(`¿Borrar ${b.dataset.path} en 3D-Vault para todos? Se puede recuperar desde la web.`, { ok: 'Borrar', danger: true })) {
      await run(b, () => post('delete', { AssetID: Number(b.dataset.id) }), 'Borrado en 3D-Vault.');
    }
  },
  move: (b) => run(b, () => post('move', { AssetID: Number(b.dataset.id), NewPath: b.dataset.path }), 'Movido también en 3D-Vault.'),
  relocate: (b) => {
    const to = Number(b.previousElementSibling.value);
    return run(b, async () => {
      const { name } = await post('relocate', { ProjectID: Number(b.dataset.id), Path: b.dataset.path, ToProjectID: to });
      toast(`Movido a ${name}: ahí ya lo puedes subir.`);
    });
  },
  folders: (b) => chooseFolders(b, Number(b.dataset.id)),
  create: () => createProject(),
  blender: (b) => run(b, async () => {
    const { code } = await post('blender');
    $('blender-code').value = code;
    $('blender-code').select();
    await navigator.clipboard?.writeText(code).catch(() => {});
  }, 'Código copiado. Pégalo en las preferencias del complemento de Blender.'),
  quit: async (b) => {
    if (await ask('¿Cerrar 3D-Vault? Dejará de recibir y subir cambios hasta que la vuelvas a abrir.', { ok: 'Cerrar', danger: true })) {
      await post('quit').catch(() => {});
      document.body.textContent = '3D-Vault está cerrado. Ábrelo desde su acceso directo.';
    }
  },
};

document.addEventListener('click', (e) => {
  const b = e.target.closest('[data-act]');
  if (b && ACTIONS[b.dataset.act]) ACTIONS[b.dataset.act](b);
});

await refresh();
showTab();
setInterval(() => { if (!document.hidden) refresh(); }, POLL_MS);
