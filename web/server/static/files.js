// Lo que comparten la subida desde la web y la app de escritorio: qué archivos
// se ignoran, la clave de una ruta, el árbol de carpetas de un proyecto y subir
// un archivo a Google Drive. La sincronización la hace solo la app.

import { scan, uploadToDrive } from './core.js';

const IGNORE = [/\.blend\d+$/i, /\.blend@$/i, /\.conflicto-/i, /\.tmp$/i, /\.crswap$/i, /^~/, /^\.ds_store$/i, /^thumbs\.db$/i, /^desktop\.ini$/i];

export const ignored = (name) => name.toLowerCase() === '.3dvault-tmp' || IGNORE.some((re) => re.test(name));

// keyOf aproxima path_key del servidor: sin mayúsculas y en NFC.
export const keyOf = (path) => path.normalize('NFC').toLowerCase();

export class ApiError extends Error {
  constructor(status, body) {
    super(body.message || `Error ${status} del servidor.`);
    this.status = status;
    this.body = body;
  }
}

export class Api {
  constructor() {
    this.headers = {};
  }

  async raw(method, url, body, extra) {
    const headers = { ...this.headers, ...extra };
    if (body !== undefined && !(body instanceof Uint8Array)) {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(body);
    }
    const res = await fetch(url, { method, headers, body });
    if (!res.ok) throw new ApiError(res.status, await res.json().catch(() => ({})));
    return res;
  }

  async json(method, url, body) {
    const res = await this.raw(method, url, body);
    return res.status === 204 ? null : res.json();
  }
}

// parentDirs devuelve las carpetas que contienen una ruta: "a/b/c.png" → a, a/b.
function parentDirs(path) {
  const parts = path.split('/').slice(0, -1);
  return parts.map((_, i) => parts.slice(0, i + 1).join('/'));
}

// underAny dice si una ruta es una de las carpetas, o está dentro de alguna.
export function underAny(path, folders) {
  const key = keyOf(path);
  for (const f of folders) if (key === f || key.startsWith(f + '/')) return true;
  return false;
}

// folderTree arma el árbol de carpetas del servidor con lo que ocupa cada una
// (la última versión de sus archivos), para elegir qué sincronizar.
export function folderTree(snap) {
  const nodes = new Map();
  const root = { path: '', key: '', children: [], bytes: 0, files: 0 };
  const node = (path) => {
    const key = keyOf(path);
    if (!nodes.has(key)) {
      const parts = path.split('/');
      const n = { path, key, name: parts[parts.length - 1], bytes: 0, files: 0, children: [] };
      nodes.set(key, n);
      (parts.length > 1 ? node(parts.slice(0, -1).join('/')) : root).children.push(n);
    }
    return nodes.get(key);
  };
  for (const f of snap.folders ?? []) node(f.path);
  for (const a of snap.assets) {
    root.bytes += a.size_bytes;
    root.files++;
    for (const d of parentDirs(a.path)) {
      const n = node(d);
      n.bytes += a.size_bytes;
      n.files++;
    }
  }
  const sort = (n) => {
    n.children.sort((x, y) => x.name.localeCompare(y.name));
    n.children.forEach(sort);
  };
  sort(root);
  return root;
}

// pushFile sube un archivo a Google Drive, salvo que el servidor ya tenga ese
// contenido, y confirma la versión (o crea el archivo si no hay assetId). La
// usa la subida desde la ficha o el proyecto.
export async function pushFile(api, file, { scan: doScan, assetId, baseVersion, projectId, path, comment, releaseLock, progress = () => {} }) {
  const { sha256, size } = doScan ? await doScan() : await scan(file, (n) => progress('Analizando', n, file.size));
  const content = { sha256, size_bytes: size };
  const up = await api.json('POST', '/api/uploads', { ...content, path });
  if (!up.exists) {
    try {
      const f = await uploadToDrive(up.session_url, file, (n) => progress('Subiendo', n, size));
      // Por ejemplo, si Blender guardó justo durante la subida.
      if (f.sha256Checksum && f.sha256Checksum !== sha256) {
        throw new Error('El archivo cambió mientras se subía. Vuelve a intentarlo cuando deje de cambiar.');
      }
      content.drive_file_id = f.id;
    } finally {
      progress('Subiendo', size, size);
    }
  }
  const result = assetId
    ? await api.json('POST', `/api/assets/${assetId}/versions`, {
        ...content, base_version: baseVersion, comment, release_lock: Boolean(releaseLock),
      })
    : await api.json('POST', '/api/assets', { ...content, project_id: projectId, path, comment });
  return { result, sha: sha256, uploaded: !up.exists };
}
