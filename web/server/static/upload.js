// Subir desde la ficha de un archivo o desde un proyecto, en cualquier navegador
// y sin carpeta conectada. Si el servidor ya tiene ese contenido, no se vuelve a subir.
//
// En un proyecto se pueden subir archivos sueltos o carpetas enteras, eligiéndolas
// o arrastrándolas: se conservan las subcarpetas, para que las rutas relativas de
// un .blend (texturas, archivos enlazados) sigan funcionando en otras PCs. Lo que
// ya existe recibe una versión nueva, si está libre o bloqueado por ti.
import { Api, ignored, keyOf, pushFile } from './files.js';
import { fmtBytes, count, el } from './lib.js';
import { ask, toastAfterReload } from './ui.js';

const form = document.getElementById('web-upload');

// La web sube como la web: el bloqueo de la app de escritorio es de otra PC.
const api = new Api();

// busy deja el botón ocupado (spinner) mientras se trabaja.
function busy(button, on) {
  button.disabled = on;
  button.classList.toggle('busy', on);
  button.toggleAttribute('aria-busy', on);
}

// showProgress pone el texto y una barra en la línea de estado.
function showProgress(status, text, pct) {
  status.replaceChildren(text, el('progress', { max: 100, value: Math.min(100, Math.max(0, Math.round(pct))) }));
}

// ---------- ficha de un archivo: una versión nueva ----------

function assetUpload(ds) {
  const status = form.querySelector('[data-status]');
  const button = form.querySelector('button[type=submit]');

  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    const [file] = form.elements.file.files;
    const comment = form.elements.comment.value.trim();
    busy(button, true);
    status.classList.remove('sync-error');
    try {
      const { result } = await pushFile(api, file, {
        assetId: Number(ds.asset),
        baseVersion: Number(ds.base),
        comment,
        progress: (action, done, total) => showProgress(status, `${action} ${fmtBytes(done)} de ${fmtBytes(total)}`, total ? (100 * done) / total : 100),
      });
      toastAfterReload(result.no_changes ? 'No había cambios: el servidor ya tenía este archivo igual.' : 'Versión nueva subida.');
      location.reload();
    } catch (err) {
      status.textContent = err.message;
      status.classList.add('sync-error');
      busy(button, false);
    }
  });
}

// ---------- proyecto: archivos y carpetas ----------

// readDropped recorre lo arrastrado, carpetas incluidas, como {file, rel}.
async function readDropped(items) {
  const out = [];
  const readAll = (reader) => new Promise((resolve, reject) => {
    const all = [];
    const next = () => reader.readEntries((batch) => {
      if (!batch.length) return resolve(all);
      all.push(...batch);
      next();
    }, reject);
    next();
  });
  const visit = async (entry, prefix) => {
    if (entry.isFile) {
      const file = await new Promise((resolve, reject) => entry.file(resolve, reject));
      out.push({ file, rel: prefix + entry.name });
    } else if (entry.isDirectory) {
      for (const child of await readAll(entry.createReader())) await visit(child, `${prefix}${entry.name}/`);
    }
  };
  const entries = [...items].map((i) => i.webkitGetAsEntry?.()).filter(Boolean);
  for (const entry of entries) await visit(entry, '');
  return out;
}

function projectUpload(ds) {
  const status = form.querySelector('[data-status]');
  const picked = form.querySelector('[data-picked]');
  const button = form.querySelector('button[type=submit]');
  let items = [];

  const describe = () => {
    if (!items.length) {
      picked.textContent = 'Nada elegido. También puedes arrastrar archivos o carpetas aquí.';
      return;
    }
    const folders = new Set(items.filter((i) => i.rel.includes('/')).map((i) => i.rel.split('/')[0]));
    const bytes = items.reduce((s, i) => s + i.file.size, 0);
    const what = folders.size ? `${count(folders.size, 'carpeta', 'carpetas')}: ${[...folders].join(', ')}` : count(items.length, 'archivo', 'archivos');
    picked.textContent = folders.size ? `${what} · ${count(items.length, 'archivo', 'archivos')}, ${fmtBytes(bytes)}` : `${what}, ${fmtBytes(bytes)}`;
  };

  const choose = (list) => {
    items = list;
    status.textContent = '';
    status.classList.remove('sync-error');
    describe();
  };

  form.elements.file.addEventListener('change', (e) => choose([...e.target.files].map((file) => ({ file, rel: file.name }))));
  form.elements.dir.addEventListener('change', (e) => choose([...e.target.files].map((file) => ({ file, rel: file.webkitRelativePath || file.name }))));

  // Arrastrar sobre toda la página, no solo sobre el formulario.
  let depth = 0;
  const hasFiles = (e) => [...(e.dataTransfer?.types || [])].includes('Files');
  document.addEventListener('dragenter', (e) => {
    if (!hasFiles(e)) return;
    depth++;
    form.classList.add('dragging');
  });
  document.addEventListener('dragleave', () => {
    depth = Math.max(0, depth - 1);
    if (!depth) form.classList.remove('dragging');
  });
  document.addEventListener('dragover', (e) => {
    if (hasFiles(e)) e.preventDefault();
  });
  document.addEventListener('drop', async (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    depth = 0;
    form.classList.remove('dragging');
    form.scrollIntoView({ behavior: 'smooth', block: 'center' });
    picked.textContent = 'Leyendo lo que arrastraste…';
    try {
      choose(await readDropped(e.dataTransfer.items));
    } catch (err) {
      picked.textContent = `No se pudo leer lo que arrastraste: ${err.message}`;
    }
  });

  // «Agregar aquí» en cada carpeta de la lista.
  document.addEventListener('click', (e) => {
    const here = e.target.closest('[data-upload-here]');
    if (!here) return;
    form.elements.folder.value = here.dataset.uploadHere.replace(/\/+$/, '');
    document.getElementById('agregar').scrollIntoView({ behavior: 'smooth' });
    form.elements.folder.focus({ preventScroll: true });
  });

  // plan clasifica lo elegido frente al proyecto, antes de subir nada.
  async function plan() {
    const folder = (form.elements.folder.value || '').trim().replace(/\\/g, '/').replace(/^\/+|\/+$/g, '');
    const [me, snap] = await Promise.all([api.json('GET', '/api/me'), api.json('GET', `/api/projects/${ds.project}/snapshot`)]);
    const byKey = new Map(snap.assets.map((a) => [keyOf(a.path), a]));
    const out = { add: [], update: [], locked: [], skipped: [] };
    const seen = new Set();
    for (const item of items) {
      const parts = item.rel.split('/');
      if (parts.some((p) => ignored(p))) {
        out.skipped.push(item);
        continue;
      }
      const path = folder ? `${folder}/${item.rel}` : item.rel;
      const key = keyOf(path);
      if (seen.has(key)) continue;
      seen.add(key);
      const asset = byKey.get(key);
      const job = { ...item, path, asset };
      if (!asset) out.add.push(job);
      else if (asset.lock && asset.lock.user_id !== me.id) out.locked.push(job);
      else out.update.push(job);
    }
    return out;
  }

  function confirmPlan(p) {
    const bytes = [...p.add, ...p.update].reduce((s, i) => s + i.file.size, 0);
    const lines = [];
    if (p.add.length) lines.push(count(p.add.length, 'archivo nuevo', 'archivos nuevos'));
    if (p.update.length) lines.push(`${count(p.update.length, 'archivo que ya existe', 'archivos que ya existen')}: se suben como versión nueva si cambiaron`);
    if (p.locked.length) lines.push(`${count(p.locked.length, 'archivo bloqueado', 'archivos bloqueados')} por otra persona: no se suben (${p.locked.slice(0, 3).map((j) => j.path).join(', ')}${p.locked.length > 3 ? '…' : ''})`);
    if (p.skipped.length) lines.push(`${count(p.skipped.length, 'archivo temporal', 'archivos temporales')} de Blender o del sistema: se omiten`);
    lines.push(`En total, ${fmtBytes(bytes)}. Lo que el servidor ya tiene igual no se vuelve a subir.`);
    return ask('¿Agregar al proyecto?', { ok: 'Subir', list: lines });
  }

  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    status.classList.remove('sync-error');
    if (!items.length) {
      status.textContent = 'Elige archivos o una carpeta, o arrástralos aquí.';
      status.classList.add('sync-error');
      return;
    }
    const comment = form.elements.comment.value.trim();
    busy(button, true);
    try {
      status.textContent = 'Comparando con el proyecto…';
      const p = await plan();
      const jobs = [...p.add, ...p.update];
      if (!jobs.length) {
        status.textContent = 'No hay nada que subir: lo elegido está bloqueado por otra persona o son temporales.';
        busy(button, false);
        return;
      }
      if (!(await confirmPlan(p))) {
        status.textContent = '';
        busy(button, false);
        return;
      }

      const done = { added: 0, updated: 0, same: 0 };
      const failed = [];
      for (const [i, job] of jobs.entries()) {
        const label = `${i + 1} de ${jobs.length} · ${job.path}`;
        const progress = (action, n, total) => showProgress(status, `${label}: ${action.toLowerCase()}`, (100 * (i + (total ? n / total : 1))) / jobs.length);
        try {
          const a = job.asset;
          const { result } = await pushFile(api, job.file, a
            ? { assetId: a.id, baseVersion: a.head_version, comment, progress }
            : { projectId: Number(ds.project), path: job.path, comment, progress });
          if (result.no_changes) done.same++;
          else if (a) done.updated++;
          else done.added++;
        } catch (err) {
          failed.push(`${job.path}: ${err.message}`);
        }
      }

      const parts = [];
      if (done.added) parts.push(count(done.added, 'nuevo', 'nuevos'));
      if (done.updated) parts.push(count(done.updated, 'con versión nueva', 'con versión nueva'));
      if (done.same) parts.push(count(done.same, 'sin cambios', 'sin cambios'));
      if (p.locked.length) parts.push(`${p.locked.length} bloqueados por otra persona`);
      if (!failed.length) {
        toastAfterReload(`Listo: ${parts.join(', ')}.`);
        location.reload();
        return;
      }
      const again = el('button', { class: 'btn', type: 'button' }, 'Ver el proyecto');
      again.addEventListener('click', () => location.reload());
      status.replaceChildren(
        `Terminado con errores${parts.length ? ` (${parts.join(', ')})` : ''}. No se subieron:`,
        el('ul', { class: 'upload-plan' }, failed.map((f) => el('li', {}, f))),
        again);
      status.classList.add('sync-error');
    } catch (err) {
      status.textContent = err.message;
      status.classList.add('sync-error');
    }
    busy(button, false);
  });
}

if (form) {
  if (form.dataset.asset) assetUpload(form.dataset);
  else projectUpload(form.dataset);
}
