// Prueba de punta a punta de "Mi repositorio 3D": dos navegadores (dos PCs) contra un
// servidor real, cada uno con su carpeta (OPFS, la misma API que una carpeta local).
//
// Uso: make e2e. Requiere bin/3dvault-server y bin/drivefake (un Google Drive
// falso) compilados y un Chromium; por
// defecto el de Playwright (npx playwright install chromium), o CHROME=/ruta.
import { chromium } from 'playwright-core';
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { readdirSync } from 'node:fs';
import assert from 'node:assert/strict';

const REPO = resolve(import.meta.dirname, '../..');
const BIN = join(REPO, 'bin/3dvault-server');
const PW = `${process.env.HOME}/.cache/ms-playwright`;
const CHROME = process.env.CHROME || `${PW}/${readdirSync(PW).filter((d) => /^chromium-\d+$/.test(d)).sort().pop()}/chrome-linux64/chrome`;
const PORT = 18080;
const BASE = `http://127.0.0.1:${PORT}`;
const data = mkdtempSync(join(tmpdir(), '3dvault-e2e-'));
const drive = spawn(join(REPO, 'bin/drivefake'), [], { stdio: ['ignore', 'pipe', 'inherit'] });
const DRIVE = await new Promise((ok) => drive.stdout.once('data', (d) => ok(String(d).trim())));
const env = {
  ...process.env, SECRET_KEY: 'x'.repeat(48), DATA_DIR: data, LISTEN_ADDR: `127.0.0.1:${PORT}`, INSECURE_COOKIES: 'true',
  GOOGLE_DRIVE_OAUTH_CLIENT_ID: 'id', GOOGLE_DRIVE_OAUTH_CLIENT_SECRET: 'secreto', GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN: 'refresh',
  GOOGLE_DRIVE_FOLDER_ID: 'carpeta-3dvault', GOOGLE_DRIVE_API_BASE: DRIVE, GOOGLE_DRIVE_TOKEN_URL: `${DRIVE}/token`,
};

execFileSync(BIN, ['create-admin', '--username', 'guto', '--name', 'Guto'], { env, input: 'contraseña-larga-1\n' });
const server = spawn(BIN, ['serve'], { env, stdio: ['ignore', 'ignore', 'inherit'] });
for (let i = 0; i < 50; i++) {
  try { if ((await fetch(`${BASE}/healthz`)).ok) break; } catch {}
  await new Promise((r) => setTimeout(r, 100));
}

const browser = await chromium.launch({ executablePath: CHROME });
const errors = [];

async function pc(user, pass) {
  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  page.on('dialog', (d) => d.accept());
  // Las preguntas de ui.js (ask) son un <dialog>: se aceptan igual que un confirm().
  await page.addInitScript(() => new MutationObserver(() => document.querySelector('dialog.ask-dialog[open] button[value=ok]')?.click())
    .observe(document, { childList: true, subtree: true, attributes: true, attributeFilter: ['open'] }));
  page.on('pageerror', (e) => errors.push(`${user}: ${e.message}`));
  page.on('console', (m) => m.type() === 'error' && errors.push(`${user}: ${m.text()}`));
  await page.goto(`${BASE}/login`);
  await page.fill('input[name=username]', user);
  await page.fill('input[name=password]', pass);
  await page.click('button[type=submit]');
  await page.waitForURL(`${BASE}/`);
  return page;
}

// En la página: helpers sobre la carpeta OPFS del proyecto.
const helpers = `
  window.dir = async (path, create) => {
    let d = await (await navigator.storage.getDirectory()).getDirectoryHandle('Camiones', { create: true });
    const parts = path.split('/'); const name = parts.pop();
    for (const p of parts) d = await d.getDirectoryHandle(p, { create });
    return { d, name };
  };
  window.writeFile = async (path, bytes) => { const { d, name } = await dir(path, true); const w = await (await d.getFileHandle(name, { create: true })).createWritable(); await w.write(bytes); await w.close(); };
  window.readHash = async (path) => { const { d, name } = await dir(path); const b = await (await d.getFileHandle(name)).getFile(); return [...new Uint8Array(await crypto.subtle.digest('SHA-256', await b.arrayBuffer()))].map(x => x.toString(16).padStart(2,'0')).join(''); };
  window.list = async (base = 'Camiones') => { const out = []; const walk = async (d, p) => { for await (const [n, h] of d.entries()) h.kind === 'directory' ? await walk(h, p + n + '/') : out.push(p + n); }; let d = await navigator.storage.getDirectory(); for (const p of base.split('/')) d = await d.getDirectoryHandle(p, { create: true }); await walk(d, ''); return out.sort(); };
  window.dirs = async () => { const out = []; const walk = async (d, p) => { for await (const [n, h] of d.entries()) if (h.kind === 'directory') { out.push(p + n); await walk(h, p + n + '/'); } }; await walk(await (await navigator.storage.getDirectory()).getDirectoryHandle('Camiones', { create: true }), ''); return out.sort(); };
  window.row = (path) => window.__3dvault.ui.engines.get(1)?.rows.find(r => (r.asset?.path ?? r.local.path) === path);
`;

async function openSync(page) {
  await page.goto(`${BASE}/sync`);
  await page.evaluate(helpers);
  await page.evaluate(async () => window.__3dvault.useFolder(await navigator.storage.getDirectory()));
  await page.check('[data-pick="1"]');
  // La primera vez se eligen las carpetas; aquí, todas.
  await page.waitForFunction(() => document.getElementById('folders-dialog').open || localStorage.getItem('3dvault-excluidas-1') !== null);
  if (await page.evaluate(() => document.getElementById('folders-dialog').open)) await page.click('#folders-dialog button[value=ok]');
}

// chooseFolders abre "Carpetas…" y deja marcadas solo las que se indican como false.
async function chooseFolders(page, changes) {
  await page.click('button[data-action=folders][data-project="1"]');
  await page.waitForSelector('#folders-dialog[open]');
  for (const [path, on] of Object.entries(changes)) {
    const box = page.locator(`#folders-tree input[aria-label="${path}"]`);
    if (on) await box.check();
    else await box.uncheck();
  }
  await page.click('#folders-dialog button[value=ok]');
}

const waitRow = (page, path, status, timeout = 20000) =>
  page.waitForFunction(([p, s]) => window.row(p)?.status === s && !window.__3dvault.ui.running, [path, status], { timeout });

async function upload(page, path, comment, release = true) {
  await page.click(`button[data-action=upload][data-key="${path.toLowerCase()}"]`);
  await page.fill('#upload-comment', comment);
  if (!release) await page.uncheck('#upload-release').catch(() => {});
  await page.click('#upload-dialog button[value=ok]');
  await page.waitForFunction(() => /Subido como|No hay cambios|Bloqueado|409|no es la última/i.test(document.getElementById('sync-notice').textContent), null, { timeout: 30000 });
  return page.textContent('#sync-notice');
}

const step = (msg) => console.log(`✔ ${msg}`);

// until repite fn, desde Node, hasta que devuelva algo verdadero.
// Si la página está moviendo o borrando archivos justo al mirar (NotFoundError),
// se vuelve a mirar.
async function until(fn, what, timeout = 30000) {
  for (const end = Date.now() + timeout; Date.now() < end; await new Promise((r) => setTimeout(r, 300))) {
    try {
      if (await fn()) return;
    } catch (err) {
      if (!/NotFoundError|could not be found/.test(String(err))) throw err;
    }
  }
  throw new Error(`No pasó a tiempo: ${what}`);
}
try {
  const a = await pc('guto', 'contraseña-larga-1');
  // Proyecto y segunda usuaria, como lo haría el admin en la web.
  await a.evaluate(async () => {
    await fetch('/api/projects', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ name: 'Camiones', description: '' }) });
    const f = new URLSearchParams({ username: 'ana', display_name: 'Ana', password: 'contraseña-larga-2' });
    await fetch('/admin/users', { method: 'POST', body: f });
  });
  await openSync(a);

  // 12 MiB pseudoaleatorios.
  await a.evaluate(async () => {
    const b = new Uint8Array(12 << 20);
    for (let i = 0; i < b.length; i += 65536) crypto.getRandomValues(b.subarray(i, i + 65536));
    window.v1 = b;
    await writeFile('modelos/camion.blend', b);
  });
  await a.click('[data-action=sync-now]');
  await waitRow(a, 'modelos/camion.blend', 'new');
  const n1 = await upload(a, 'modelos/camion.blend', 'Primera versión');
  assert.match(n1, /Subido como v1/);
  step(`PC A agrega un archivo nuevo: ${n1.trim()}`);

  const b = await pc('ana', 'contraseña-larga-2');
  await openSync(b);
  await waitRow(b, 'modelos/camion.blend', 'ok');
  const hashA1 = await a.evaluate(() => readHash('modelos/camion.blend'));
  assert.equal(await b.evaluate(() => readHash('modelos/camion.blend')), hashA1);
  step('PC B lo recibe idéntico al marcar el proyecto');

  // A bloquea, cambia 300 KiB en medio y sube con liberar.
  await a.click('button[data-action=lock][data-key="modelos/camion.blend"]');
  await waitRow(a, 'modelos/camion.blend', 'locked');
  await b.waitForFunction(() => window.row('modelos/camion.blend')?.asset.lock?.username === 'guto', null, { timeout: 15000 });
  step('PC B ve el bloqueo de A sin hacer nada');

  await a.evaluate(async () => {
    const b = window.v1.slice();
    crypto.getRandomValues(b.subarray(6 << 20, (6 << 20) + 65536));
    await writeFile('modelos/camion.blend', b);
  });
  await a.click('[data-action=sync-now]');
  await waitRow(a, 'modelos/camion.blend', 'changed');
  const downloads = [];
  b.on('request', (r) => r.url().endsWith('/download') && downloads.push(r.url()));
  const t0 = Date.now();
  const n2 = await upload(a, 'modelos/camion.blend', 'Cambio en medio');
  assert.match(n2, /Subido como v2/);
  step(`PC A sube v2: ${n2.trim()}`);

  await b.waitForFunction(() => window.row('modelos/camion.blend')?.asset.head_version === 2 && window.row('modelos/camion.blend').status === 'ok', null, { timeout: 60000 });
  const hashA2 = await a.evaluate(() => readHash('modelos/camion.blend'));
  assert.equal(await b.evaluate(() => readHash('modelos/camion.blend')), hashA2);
  assert.equal(downloads.length, 1, `B hizo ${downloads.length} descargas`);
  step(`PC B tiene v2 en ${((Date.now() - t0) / 1000).toFixed(1)} s, en una sola descarga`);

  // A bloquea de nuevo. B edita sin bloqueo y no puede subir.
  await a.click('button[data-action=lock][data-key="modelos/camion.blend"]');
  await waitRow(a, 'modelos/camion.blend', 'locked');
  await b.evaluate(async () => {
    const f = await (await (await dir('modelos/camion.blend')).d.getFileHandle('camion.blend')).getFile();
    const bytes = new Uint8Array(await f.arrayBuffer()); bytes[100] ^= 1;
    await writeFile('modelos/camion.blend', bytes);
  });
  await b.click('[data-action=sync-now]');
  await waitRow(b, 'modelos/camion.blend', 'changed');
  const n3 = await upload(b, 'modelos/camion.blend', 'Intento de B');
  assert.match(n3, /Bloqueado por/);
  step(`PC B no puede subir lo bloqueado por A: «${n3.trim()}»`);

  await b.click('button[data-action=request][data-key="modelos/camion.blend"]');
  await b.waitForFunction(() => /recibirá un aviso/.test(document.getElementById('sync-notice').textContent), null, { timeout: 15000 });
  await a.waitForFunction(() => /Ana necesita modelos\/camion\.blend/.test(document.getElementById('sync-notice').textContent), null, { timeout: 15000 });
  step('B pide el archivo y A recibe el aviso al momento');

  await a.evaluate(() => { window.realNow = Date.now; Date.now = () => window.realNow() + 2 * 86400_000; });
  await a.click('[data-action=sync-now]');
  await a.waitForFunction(() => !document.getElementById('stale-locks').hidden && /desde hace más de un día: modelos\/camion\.blend/.test(document.getElementById('stale-locks').textContent), null, { timeout: 15000 });
  await a.evaluate(() => { Date.now = window.realNow; });
  step('Un bloqueo de más de un día muestra el recordatorio');

  // Conflicto: A sube v3 mientras B tiene cambios locales. B guarda copia y baja v3.
  await a.evaluate(async () => {
    const b = window.v1.slice(); b[5000] ^= 1;
    await writeFile('modelos/camion.blend', b);
  });
  await a.click('[data-action=sync-now]');
  await waitRow(a, 'modelos/camion.blend', 'changed');
  assert.match(await upload(a, 'modelos/camion.blend', 'Tercera'), /Subido como v3/);
  await b.waitForFunction(() => window.row('modelos/camion.blend')?.asset.head_version === 3 && window.row('modelos/camion.blend').status === 'ok', null, { timeout: 60000 });
  const filesB = await b.evaluate(() => list());
  assert.equal(filesB.length, 2, filesB.join(', '));
  assert.ok(filesB.some((f) => /camion\.conflicto-ana-\d{8}-\d{4}\.blend$/.test(f)), filesB.join(', '));
  assert.equal(await b.evaluate(() => readHash('modelos/camion.blend')), await a.evaluate(() => readHash('modelos/camion.blend')));
  step(`Conflicto sin pérdida en B: ${filesB.join(', ')}`);

  // La copia de conflicto no se esconde: Mi repositorio 3D la muestra, la web también, y
  // «Usar mi copia» la pone en lugar del original para poder subirla.
  await b.waitForSelector('.skipped-conflicts >> text=/camion\\.conflicto-ana-/');
  const tabB = await b.context().newPage();
  await until(async () => { await tabB.goto(`${BASE}/projects/1`); return /Conflicto/.test(await tabB.textContent('body')); }, 'el conflicto se ve en la web');
  await tabB.close();
  await b.evaluate(async () => { const { d, name } = await dir('modelos/camion.blend'); window.keep = await (await (await d.getFileHandle(name)).getFile()).arrayBuffer(); });
  await b.click('.skipped-conflicts button[data-action=keep-conflict]');
  await waitRow(b, 'modelos/camion.blend', 'changed');
  assert.ok(!(await b.evaluate(() => list())).some((f) => /conflicto/.test(f)));
  assert.ok(await b.isHidden('.skipped-conflicts'));
  await b.evaluate(async () => writeFile('modelos/camion.blend', new Uint8Array(window.keep)));
  await b.click('[data-action=sync-now]');
  await waitRow(b, 'modelos/camion.blend', 'ok');
  step('La copia de conflicto se ve en Mi repositorio 3D y en la web, y «Usar mi copia» la deja lista para subir');

  // Borrar en B no se propaga: queda como "No está en tu carpeta" y se recupera.
  await b.evaluate(async () => { const { d, name } = await dir('modelos/camion.blend'); await d.removeEntry(name); });
  await b.click('[data-action=sync-now]');
  await waitRow(b, 'modelos/camion.blend', 'missing');
  await b.click('button[data-action=restore][data-key="modelos/camion.blend"]');
  await waitRow(b, 'modelos/camion.blend', 'ok');
  await b.waitForFunction(() => /Recuperado en tu PC: modelos\/camion\.blend/.test(document.getElementById('sync-notice').textContent));
  const assets = await a.evaluate(() => fetch('/api/projects/1/snapshot').then((r) => r.json()));
  assert.equal(assets.assets.length, 1);
  step('Un borrado local no se propaga y se recupera con Descargar');

  // Recargar conserva el estado: nada se vuelve a bajar.
  const before = downloads.length;
  await b.reload();
  await b.evaluate(helpers);
  await b.evaluate(async () => window.__3dvault.useFolder(await navigator.storage.getDirectory()));
  await waitRow(b, 'modelos/camion.blend', 'ok');
  assert.equal(downloads.length, before);
  step('Al recargar la página el estado se conserva sin descargar de nuevo');

  // Subir todo: dos archivos nuevos con un solo comentario. B los recibe.
  await a.evaluate(async () => {
    await writeFile('texturas/chapa.png', crypto.getRandomValues(new Uint8Array(40000)));
    await writeFile('modelos/pala.blend', crypto.getRandomValues(new Uint8Array(60000)));
  });
  await a.click('[data-action=sync-now]');
  await waitRow(a, 'modelos/pala.blend', 'new');
  await a.click('button[data-action=upload-all]');
  await a.fill('#upload-comment', 'Agrego pala y textura');
  await a.click('#upload-dialog button[value=ok]');
  await a.waitForFunction(() => /Listo: 2 subido/.test(document.getElementById('sync-notice').textContent), null, { timeout: 30000 });
  await b.waitForFunction(() => window.row('texturas/chapa.png')?.status === 'ok' && window.row('modelos/pala.blend')?.status === 'ok', null, { timeout: 60000 });
  step('Subir todo agrega dos archivos con un comentario y B los recibe');

  // Un borrado en B queda pendiente, con aviso arriba, hasta confirmarlo con
  // Subir cambios. Entonces se borra en 3D-Vault y en A, y va a la papelera.
  await b.evaluate(async () => { const { d, name } = await dir('texturas/chapa.png'); await d.removeEntry(name); });
  await b.click('[data-action=sync-now]');
  await waitRow(b, 'texturas/chapa.png', 'missing');
  await b.waitForSelector('#commit-bar.has-changes button[data-action=upload-all][data-tip*="1 borrado"]');
  assert.ok(await b.evaluate(() => JSON.parse(localStorage.getItem('3dvault-pendientes')).projects[1].borrados === 1));
  const tab = await b.context().newPage();
  await tab.goto(`${BASE}/projects/1`);
  await tab.waitForSelector('#pending-here >> text=1 borrado');
  assert.equal(await tab.textContent('a.nav-item[href="/sync"] .pending-count'), '1');
  await tab.close();
  await b.click('#commit-bar button[data-action=upload-all]');
  await b.waitForSelector('#upload-plan >> text=Se borran en 3D-Vault');
  await b.click('#upload-dialog button[value=ok]');
  await b.waitForFunction(() => /Listo: 1 borrado/.test(document.getElementById('sync-notice').textContent), null, { timeout: 30000 });
  await until(async () => !(await a.evaluate(() => list())).includes('texturas/chapa.png'), 'chapa.png quitada en A');
  await b.waitForSelector('#commit-bar:not(.has-changes) >> text=Todo subido');
  step('Un borrado en la PC queda pendiente con aviso y Subir cambios lo confirma en 3D-Vault y en A');

  await a.fill('#filter', 'PALA');
  await a.waitForFunction(() => [...document.querySelectorAll('#project-tables tbody tr')].length === 1, null, { timeout: 5000 });
  assert.match(await a.textContent('#project-tables tbody'), /modelos\/pala\.blend/);
  await a.fill('#filter', '');
  await a.check('#only-pending');
  await a.waitForFunction(() => /Ningún archivo coincide/.test(document.getElementById('project-tables').textContent), null, { timeout: 5000 });
  await a.uncheck('#only-pending');
  step('El buscador y "Solo lo que necesita algo de mí" filtran la tabla');

  // Lo que hace soltar una carpeta: copiarla con su estructura e ignorar respaldos.
  const copied = await a.evaluate(async () => {
    const src = await (await navigator.storage.getDirectory()).getDirectoryHandle('fuera', { create: true });
    const sub = await src.getDirectoryHandle('ruedas', { create: true });
    for (const [d, n] of [[sub, 'rueda.blend'], [sub, 'rueda.blend1'], [src, 'nota.txt']]) {
      const w = await (await d.getFileHandle(n, { create: true })).createWritable(); await w.write('x'); await w.close();
    }
    const keys = new Set();
    await window.__3dvault.copyIn(window.__3dvault.ui.engines.get(1).root, src, '', keys);
    return [...keys].sort();
  });
  assert.deepEqual(copied, ['fuera/nota.txt', 'fuera/ruedas/rueda.blend']);
  step(`Soltar una carpeta copia su estructura sin respaldos: ${copied.join(', ')}`);

  // Renombrar en el Explorador de B: se detecta y se mueve en el servidor sin perder historial.
  await b.evaluate(async () => {
    const { d } = await dir('modelos/camion.blend');
    const f = await (await d.getFileHandle('camion.blend')).getFile();
    const w = await (await d.getFileHandle('camion_797F.blend', { create: true })).createWritable();
    await f.stream().pipeTo(w);
    await d.removeEntry('camion.blend');
  });
  await b.click('[data-action=sync-now]');
  await waitRow(b, 'modelos/camion_797F.blend', 'moved');
  assert.equal(await b.evaluate(() => window.row('modelos/camion.blend')), undefined);
  await b.click('button[data-action=move][data-key="modelos/camion_797f.blend"]');
  await waitRow(b, 'modelos/camion_797F.blend', 'ok');
  const moved = await a.evaluate(() => fetch('/api/projects/1/snapshot').then((r) => r.json()).then((s) => s.assets.find((x) => x.path === 'modelos/camion_797F.blend')));
  assert.equal(moved?.head_version, 3);
  await a.waitForFunction(async () => (await list()).includes('modelos/camion_797F.blend') && !(await list()).includes('modelos/camion.blend'), null, { timeout: 60000, polling: 500 });
  step('Renombrar en el Explorador se mueve en el servidor con su historial (v3) y llega a A');

  // Subir desde la ficha del archivo, sin carpeta conectada.
  await a.goto(`${BASE}/assets/${moved.id}`);
  await a.setInputFiles('#file', { name: 'camion_797F.blend', mimeType: 'application/octet-stream', buffer: Buffer.from('versión subida desde la ficha'.repeat(1000)) });
  await a.fill('#comment', 'Desde la ficha');
  await a.click('#web-upload button[type=submit]');
  await a.waitForSelector('text=Desde la ficha', { timeout: 30000 });
  await b.waitForFunction(() => window.row('modelos/camion_797F.blend')?.asset.head_version === 4 && window.row('modelos/camion_797F.blend').status === 'ok', null, { timeout: 60000 });
  step('Subir desde la ficha crea la v4 y B la recibe');

  // Carpetas vacías, en los dos sentidos. A crea una desde el árbol del menú.
  await a.waitForSelector('.nav-project[data-project="1"] .tree-file[aria-current="page"]');
  await a.click('.nav-project[data-project="1"] .nav-row [data-new-folder]');
  await a.fill('.tree-input', 'ASSETS');
  await a.press('.tree-input', 'Enter');
  await a.waitForSelector('.nav-project[data-project="1"] [data-path="ASSETS"]');
  await a.click('.nav-project[data-project="1"] [data-path="ASSETS"] [data-new-folder]');
  await a.fill('.tree-input', 'Vehículos');
  await a.press('.tree-input', 'Enter');
  await a.waitForSelector('.nav-project[data-project="1"] [data-path="ASSETS/Vehículos"]');
  await until(async () => (await b.evaluate(() => dirs())).includes('ASSETS/Vehículos'), 'ASSETS/Vehículos en B');
  step('Una carpeta creada en el árbol del menú aparece vacía en la carpeta de B');

  await b.evaluate(() => dir('ESCENAS/Nuevas/x', true));
  await b.click('[data-action=sync-now]');
  const folders = () => a.evaluate(() => fetch('/api/projects/1/snapshot').then((r) => r.json()).then((s) => s.folders.map((f) => f.path)));
  await until(async () => (await folders()).includes('ESCENAS/Nuevas'), 'ESCENAS/Nuevas en el servidor');
  await a.goto(`${BASE}/projects/1`);
  await a.waitForSelector('[data-delete-folder="ESCENAS/Nuevas/"]');
  await a.waitForSelector('.nav-project[data-project="1"] [data-path="ESCENAS"]');
  step('Una carpeta vacía creada en la PC de B aparece en la web, en la tabla y en el árbol');

  await b.evaluate(async () => (await dir('ASSETS/Vehículos')).d.removeEntry('Vehículos'));
  await b.click('[data-action=sync-now]');
  await until(async () => !(await folders()).includes('ASSETS/Vehículos'), 'ASSETS/Vehículos borrada en el servidor');
  assert.ok((await folders()).includes('ASSETS'));
  step('Borrar una carpeta vacía en la PC de B la borra en el servidor');

  await a.click('[data-delete-folder="ESCENAS/Nuevas/"]');
  await a.click('.folder-dialog button[type=submit]');
  await a.waitForLoadState();
  await until(async () => !(await b.evaluate(() => dirs())).includes('ESCENAS/Nuevas'), 'ESCENAS/Nuevas quitada en B');
  assert.ok((await b.evaluate(() => dirs())).includes('ASSETS'));
  step('Borrar una carpeta vacía en la web la quita de la carpeta de B');

  // Renombrar una carpeta con archivos desde la web: B los cambia de lugar en su
  // disco sin volver a bajarlos.
  const sha = await b.evaluate(() => readHash('modelos/camion_797F.blend'));
  const gets = downloads.length;
  await a.goto(`${BASE}/projects/1`);
  await a.click('[data-rename-folder="modelos/"]');
  await a.waitForSelector('.folder-dialog #carpeta-nombre');
  await a.fill('.folder-dialog #carpeta-nombre', 'MAQUINAS');
  await a.click('.folder-dialog button[type=submit]');
  await a.waitForSelector('[data-rename-folder="MAQUINAS/"]');
  await until(async () => (await b.evaluate(() => list())).includes('MAQUINAS/camion_797F.blend'), 'MAQUINAS/camion_797F.blend en B');
  assert.equal(await b.evaluate(() => readHash('MAQUINAS/camion_797F.blend')), sha);
  await until(async () => !(await b.evaluate(() => dirs())).includes('modelos'), 'modelos quitada en B');
  assert.equal(downloads.length, gets, 'B volvió a bajar archivos al renombrar');
  step('Renombrar una carpeta en la web mueve sus archivos en B sin volver a bajarlos');

  // Borrar una carpeta con archivos: van a la papelera y se quitan de B. Recuperar
  // uno lo devuelve.
  await a.click('[data-delete-folder="MAQUINAS/"]');
  await a.waitForSelector('.folder-dialog >> text=Papelera del proyecto');
  await a.click('.folder-dialog button[type=submit]');
  await a.waitForLoadState();
  await until(async () => !(await b.evaluate(() => list())).some((p) => p.startsWith('MAQUINAS/')), 'MAQUINAS vacía en B');
  await a.goto(`${BASE}/projects/1/papelera`);
  await a.click('tr:has-text("MAQUINAS/pala.blend") button:has-text("Recuperar")');
  await a.waitForSelector('text=Recuperado');
  await until(async () => (await b.evaluate(() => list())).includes('MAQUINAS/pala.blend'), 'pala recuperada en B');
  step('Borrar una carpeta con archivos los manda a la papelera y Recuperar los devuelve a B');

  // Sincronización selectiva: B deja "texturas" solo en el servidor.
  const snapPaths = () => a.evaluate(() => fetch('/api/projects/1/snapshot').then((r) => r.json()).then((s) => s.assets.map((x) => x.path)));
  await a.goto(`${BASE}/sync`);
  await a.evaluate(helpers);
  await a.evaluate(async () => window.__3dvault.useFolder(await navigator.storage.getDirectory()));
  await a.evaluate(() => writeFile('texturas/a.png', crypto.getRandomValues(new Uint8Array(50000))));
  await a.click('[data-action=sync-now]');
  await a.waitForFunction(() => window.row('texturas/a.png')?.status === 'new' && !window.__3dvault.ui.running);
  await a.click('button[data-action=upload][data-key="texturas/a.png"]');
  await a.click('#upload-dialog button[value=ok]');
  await until(async () => (await b.evaluate(() => list())).includes('texturas/a.png'), 'texturas/a.png en B');
  await chooseFolders(b, { texturas: false, ASSETS: false });
  await until(async () => !(await b.evaluate(() => list())).includes('texturas/a.png') && !(await b.evaluate(() => dirs())).includes('texturas'), 'texturas quitada de B');
  await until(async () => !(await b.evaluate(() => dirs())).includes('ASSETS'), 'ASSETS quitada de B');
  await b.click('[data-action=sync-now]');
  await b.waitForFunction(() => !window.__3dvault.ui.running);
  assert.ok((await folders()).includes('ASSETS'), 'desmarcar una carpeta vacía no debe borrarla del servidor');
  await b.waitForFunction(() => /Solo en el servidor: 1 archivo/.test(document.getElementById('project-tables').textContent));
  assert.ok((await snapPaths()).includes('texturas/a.png'), 'texturas/a.png sigue en el servidor');
  await a.click('[data-action=sync-now]');
  await a.waitForFunction(() => window.row('texturas/a.png')?.status === 'ok' && !window.__3dvault.ui.running);
  assert.ok((await a.evaluate(() => list())).includes('texturas/a.png'));
  step('Desmarcar "texturas" y "ASSETS" (vacía) en B las quita de su disco y siguen en el servidor y en A');

  await a.evaluate(() => writeFile('texturas/nueva.png', crypto.getRandomValues(new Uint8Array(30000))));
  await a.click('[data-action=sync-now]');
  await a.waitForFunction(() => window.row('texturas/nueva.png')?.status === 'new' && !window.__3dvault.ui.running);
  await a.click('button[data-action=upload][data-key="texturas/nueva.png"]');
  await a.click('#upload-dialog button[value=ok]');
  await until(async () => (await snapPaths()).includes('texturas/nueva.png'), 'texturas/nueva.png en el servidor');
  await b.click('[data-action=sync-now]');
  await b.waitForFunction(() => /Solo en el servidor: 2 archivo/.test(document.getElementById('project-tables').textContent));
  assert.ok(!(await b.evaluate(() => list())).some((p) => p.startsWith('texturas/')));
  step('Lo que A sube a una carpeta que B no sincroniza no se baja en B');

  // Una carpeta con trabajo sin subir: ese archivo se queda; el resto se libera.
  await b.evaluate(async () => {
    const { d } = await dir('MAQUINAS/pala.blend');
    const bytes = new Uint8Array(await (await (await d.getFileHandle('pala.blend')).getFile()).arrayBuffer());
    bytes[10] ^= 1;
    await writeFile('MAQUINAS/pala.blend', bytes);
    await writeFile('MAQUINAS/viejo.txt', new TextEncoder().encode('sin subir'));
  });
  await chooseFolders(b, { MAQUINAS: false });
  await b.waitForFunction(() => window.row('MAQUINAS/pala.blend')?.outside && window.row('MAQUINAS/pala.blend').status === 'changed' && !window.__3dvault.ui.running);
  assert.match(await b.textContent('#project-tables'), /Su carpeta no se sincroniza en esta PC/);
  assert.ok((await b.evaluate(() => list())).includes('MAQUINAS/pala.blend'));
  assert.ok((await snapPaths()).includes('MAQUINAS/pala.blend'));
  step('Al desmarcar una carpeta, un archivo con cambios sin subir se queda en B con aviso');

  await chooseFolders(b, { MAQUINAS: true, texturas: true, ASSETS: true });
  await until(async () => { const l = await b.evaluate(() => list()); return l.includes('texturas/a.png') && l.includes('texturas/nueva.png'); }, 'texturas de vuelta en B');
  await until(async () => (await b.evaluate(() => dirs())).includes('ASSETS'), 'ASSETS de vuelta en B');
  step('Volver a marcar "texturas" la baja de nuevo');

  // Una PC nueva elige las carpetas antes de bajar nada.
  const c = await pc('ana', 'contraseña-larga-2');
  await c.goto(`${BASE}/sync`);
  await c.evaluate(helpers);
  await c.evaluate(async () => window.__3dvault.useFolder(await navigator.storage.getDirectory()));
  await c.check('[data-pick="1"]');
  await c.waitForSelector('#folders-dialog[open]');
  assert.match(await c.textContent('#folders-title'), /qué carpetas quieres en esta PC/);
  await c.locator('#folders-tree input[aria-label="MAQUINAS"]').uncheck();
  assert.match(await c.textContent('#folders-total'), /En esta PC:/);
  await c.click('#folders-dialog button[value=ok]');
  await until(async () => { const l = await c.evaluate(() => list()); return l.includes('texturas/nueva.png'); }, 'texturas en C');
  assert.ok(!(await c.evaluate(() => list())).some((p) => p.startsWith('MAQUINAS/')));
  step('Una PC nueva elige las carpetas antes de la primera descarga y no baja las que desmarca');

  // Elegir otra carpeta en la misma PC: lo que no está en la nueva se baja en vez
  // de darse por borrado, y las carpetas vacías siguen en el servidor.
  const serverFolders = await folders();
  const serverFiles = await snapPaths();
  await b.evaluate(async () => window.__3dvault.useFolder(await (await navigator.storage.getDirectory()).getDirectoryHandle('otra', { create: true })));
  await until(async () => { const l = await b.evaluate(() => list('otra/Camiones')); return serverFiles.every((f) => l.includes(f)); }, 'todo bajado en la carpeta nueva de B');
  await b.waitForFunction(() => !window.__3dvault.ui.running);
  assert.deepEqual(await b.evaluate(() => window.__3dvault.ui.engines.get(1).rows.filter((r) => r.status === 'missing').map((r) => r.key)), []);
  assert.deepEqual(await folders(), serverFolders, 'cambiar de carpeta no debe borrar carpetas del servidor');
  await b.waitForFunction(() => document.getElementById('status-title').textContent === 'Todo al día');
  assert.match(await b.textContent('#status-detail'), /archivos, .* en esta PC\. Revisado a las/);
  assert.match(await b.textContent('#sync-log'), /Camiones: se bajaron \d+ archivos/);
  step('Elegir otra carpeta baja todo de nuevo, sin dar archivos por borrados ni borrar carpetas del servidor');

  // El navegador bloqueó el permiso (ya no pregunta): la página lo dice y «Volver a
  // preguntar» abre el selector en la misma carpeta, lo que vuelve a dar acceso.
  await b.evaluate(() => {
    const P = FileSystemDirectoryHandle.prototype;
    window.realPerm = [P.queryPermission, P.requestPermission];
    P.queryPermission = async () => 'denied';
    P.requestPermission = async () => 'denied';
    window.showDirectoryPicker = async () => window.__3dvault.ui.root;
    window.__3dvault.fail(new DOMException('Sin permiso', 'NotAllowedError'));
  });
  await b.waitForSelector('#resume-denied:not([hidden])');
  assert.ok(await b.isHidden('#sync-main'));
  await b.evaluate(() => { const P = FileSystemDirectoryHandle.prototype; P.requestPermission = async () => 'denied'; });
  await b.click('#resume-denied button[data-action=resume]');
  await b.waitForSelector('#sync-main:not([hidden])');
  await b.evaluate(() => { const P = FileSystemDirectoryHandle.prototype; [P.queryPermission, P.requestPermission] = window.realPerm; });
  await b.waitForFunction(() => document.getElementById('status-title').textContent === 'Todo al día', null, { timeout: 30000 });
  assert.equal(await b.evaluate(() => [...window.__3dvault.ui.engines.values()].reduce((n, e) => n + (e.pass?.doneFiles || 0), 0)), 0);
  step('Con el permiso bloqueado, «Volver a preguntar» elige la misma carpeta y sigue sin volver a bajar nada');

  // «Buscar actualización» compara con el servidor: al día, no recarga.
  await b.click('[data-action=check-version]');
  await b.waitForFunction(() => document.querySelector('[data-version-state]').textContent === 'Estás al día.');
  assert.match(await b.textContent('#blender-version'), /^\d+\.\d+\.\d+$/);
  step('«Buscar actualización» dice que Mi repositorio 3D está al día y qué complemento de Blender hay');

  // «Lo último que subió el equipo»: quién subió qué y cuándo, para ver si a alguien le falta subir.
  await b.waitForSelector('#team-uploads:not([hidden])');
  assert.match(await b.textContent('#team-list'), /subió por última vez hace .*: .*esta semana/);
  step('Mi repositorio 3D muestra lo último que subió cada persona del equipo');

  // El servidor se actualizó: la próxima respuesta trae otra versión y la página se recarga sola.
  let once = true;
  await b.route('**/api/projects/1/snapshot', async (route) => {
    const res = await route.fetch();
    const headers = once ? { ...res.headers(), 'x-app-version': 'nueva' } : res.headers();
    once = false;
    await route.fulfill({ response: res, headers });
  });
  const reloaded = b.waitForEvent('load');
  await b.click('[data-action=sync-now]');
  await reloaded;
  step('Mi repositorio 3D se recarga sola cuando se actualiza el servidor');

  assert.deepEqual(errors.filter((e) => !/409|423|Failed to load resource/.test(e)), []);
  console.log('\nTodo bien.');
} catch (err) {
  if (errors.length) console.error('Errores del navegador:\n' + errors.join('\n'));
  throw err;
} finally {
  await browser.close();
  server.kill();
  drive.kill();
  rmSync(data, { recursive: true, force: true });
}
