// Prueba de punta a punta de la app de escritorio: dos apps (dos PCs) contra un
// servidor real con el Drive falso, manejadas desde su ventana local en Chromium.
// Fuera de Windows la ventana es una página del navegador; el motor es el mismo.
//
// Uso: make e2e-desktop. Con SHOTS=carpeta guarda capturas de cada pantalla.
import { chromium } from 'playwright-core';
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, chmodSync, existsSync, readdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { randomBytes } from 'node:crypto';
import assert from 'node:assert/strict';

const REPO = resolve(import.meta.dirname, '../..');
const PW = `${process.env.HOME}/.cache/ms-playwright`;
const CHROME = process.env.CHROME || `${PW}/${readdirSync(PW).filter((d) => /^chromium-\d+$/.test(d)).sort().pop()}/chrome-linux64/chrome`;
const PORT = 18081;
const BASE = `http://127.0.0.1:${PORT}`;
const SHOTS = process.env.SHOTS;
const tmp = mkdtempSync(join(tmpdir(), '3dvault-desktop-e2e-'));
const procs = [];

const drive = spawn(join(REPO, 'bin/drivefake'), [], { stdio: ['ignore', 'pipe', 'inherit'] });
procs.push(drive);
const DRIVE = await new Promise((ok) => drive.stdout.once('data', (d) => ok(String(d).trim())));
const env = {
  ...process.env, SECRET_KEY: 'x'.repeat(48), DATA_DIR: join(tmp, 'server'), LISTEN_ADDR: `127.0.0.1:${PORT}`, INSECURE_COOKIES: 'true',
  GOOGLE_DRIVE_OAUTH_CLIENT_ID: 'id', GOOGLE_DRIVE_OAUTH_CLIENT_SECRET: 'secreto', GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN: 'refresh',
  GOOGLE_DRIVE_FOLDER_ID: 'carpeta-3dvault', GOOGLE_DRIVE_API_BASE: DRIVE, GOOGLE_DRIVE_TOKEN_URL: `${DRIVE}/token`,
  DESKTOP_APP: join(REPO, 'bin/3dvault-desktop'),
};
mkdirSync(env.DATA_DIR);
const SERVER = join(REPO, 'bin/3dvault-server');
execFileSync(SERVER, ['create-admin', '--username', 'guto', '--name', 'Guto'], { env, input: 'contraseña-larga-1\n' });
procs.push(spawn(SERVER, ['serve'], { env, stdio: ['ignore', 'ignore', 'inherit'] }));
for (let i = 0; i < 50; i++) {
  try { if ((await fetch(`${BASE}/healthz`)).ok) break; } catch {}
  await new Promise((r) => setTimeout(r, 100));
}

// Proyecto y segunda usuaria, como lo haría el admin en la web.
{
  const login = await fetch(`${BASE}/api/login`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username: 'guto', password: 'contraseña-larga-1' }) });
  const cookie = login.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ');
  const h = { Cookie: cookie, Origin: BASE };
  const project = await fetch(`${BASE}/api/projects`, { method: 'POST', headers: { ...h, 'Content-Type': 'application/json' }, body: JSON.stringify({ name: 'Camiones', description: '' }) });
  assert.ok(project.ok, `crear proyecto: ${project.status}`);
  const user = await fetch(`${BASE}/admin/users`, { method: 'POST', headers: h, redirect: 'manual', body: new URLSearchParams({ username: 'ana', display_name: 'Ana', password: 'contraseña-larga-2' }) });
  assert.ok(user.status < 400, `crear usuaria: ${user.status}`);
}

// app arranca una app de escritorio con su propia carpeta de datos y su HOME.
async function app(name) {
  const home = join(tmp, name);
  mkdirSync(home);
  // Lo que la app abriría en el navegador queda anotado en un archivo.
  writeFileSync(join(home, 'xdg-open'), `#!/bin/sh\nprintf %s "$1" > '${join(home, 'abierto')}'\n`, { mode: 0o755 });
  const p = spawn(join(REPO, 'bin/3dvault-desktop'), ['-sin-ventana', '-datos', join(home, 'datos')], { env: { ...process.env, HOME: home, PATH: `${home}:${process.env.PATH}` }, stdio: ['ignore', 'pipe', 'inherit'] });
  procs.push(p);
  const url = await new Promise((ok) => p.stdout.once('data', (d) => ok(String(d).trim())));
  return { url, root: join(home, '3D-Vault'), opened: join(home, 'abierto') };
}

const browser = await chromium.launch({ executablePath: CHROME });
const errors = [];

async function window(name, user, pass) {
  const { url, root, opened } = await app(name);
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 760 } });
  const page = await ctx.newPage();
  page.on('pageerror', (e) => errors.push(`${name}: ${e.message}`));
  page.on('console', (m) => m.type() === 'error' && !/422/.test(m.text()) && errors.push(`${name}: ${m.text()}`));
  await page.addInitScript(() => new MutationObserver(() => document.querySelector('dialog.ask-dialog[open] button[value=ok]')?.click())
    .observe(document, { childList: true, subtree: true, attributes: true, attributeFilter: ['open'] }));
  await page.goto(url);
  assert.ok(!page.url().includes('k='), 'el secreto sigue en la barra de direcciones');
  await page.waitForSelector('#login:not([hidden])');
  if (name === 'a') await shot(page, 'entrar');
  await page.click('#login summary');
  await page.fill('#server', BASE);
  await page.fill('#username', user);
  await page.fill('#password', pass);
  await page.click('#login-form button[type=submit]');
  await page.waitForSelector('#app:not([hidden])');
  // Primera vez: lleva a elegir proyectos.
  await page.waitForSelector('[data-view=proyectos]:not([hidden]) #projects input');
  await page.check('#projects input');
  if (name === 'a') await shot(page, 'proyectos');
  await page.click('#projects-form button[type=submit]');
  await toast(page, /Los proyectos elegidos se bajan/);
  return { page, root, opened, file: (rel) => join(root, 'Camiones', rel) };
}

async function toast(page, re) {
  await page.waitForFunction((src) => [...document.querySelectorAll('.toast')].some((t) => new RegExp(src).test(t.textContent)), re.source, { timeout: 30000 });
}

async function shot(page, name) {
  if (!SHOTS) return;
  mkdirSync(SHOTS, { recursive: true });
  await page.evaluate(() => document.querySelectorAll('.toasts .toast').forEach((t) => t.remove()));
  for (const scheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(300); // que terminen las transiciones de color
    await page.screenshot({ path: join(SHOTS, `${name}-${scheme}.png`) });
  }
  await page.emulateMedia({ colorScheme: 'light' });
}

async function waitFor(what, fn, timeout = 40000) {
  for (const end = Date.now() + timeout; Date.now() < end; await new Promise((r) => setTimeout(r, 400))) {
    if (await fn()) return;
  }
  throw new Error(`No pasó a tiempo: ${what}`);
}

// syncUntil pulsa «Sincronizar ahora» hasta que se cumple la condición: el motor
// espera a que un archivo lleve unos segundos sin cambiar antes de leerlo.
async function syncUntil(w, what, fn) {
  await waitFor(what, async () => {
    await w.page.goto(w.page.url().replace(/#.*$/, '') + '#inicio');
    await w.page.click('[data-act=sync]').catch(() => {});
    return fn();
  });
}

const run = async () => {
  const a = await window('a', 'guto', 'contraseña-larga-1');
  const b = await window('b', 'ana', 'contraseña-larga-2');

  // A crea un archivo y lo sube desde Cambios, con casilla y comentario.
  const v1 = randomBytes(3 << 20);
  mkdirSync(join(a.root, 'Camiones', 'modelos'), { recursive: true });
  writeFileSync(a.file('modelos/camion.blend'), v1);
  await syncUntil(a, 'A ve el archivo nuevo', async () => (await a.page.locator('#count-cambios').textContent()) === '1');
  await shot(a.page, 'inicio-pendiente');
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#cambios');
  await a.page.check('input[data-key]');
  await a.page.fill('#comment', 'Primera versión');
  await shot(a.page, 'cambios');
  await a.page.click('#commit-btn');
  await toast(a.page, /1 archivo subido/);
  await a.page.waitForSelector('.big-empty');

  // B lo recibe solo.
  await syncUntil(b, 'B recibe la v1', () => existsSync(b.file('modelos/camion.blend')) && readFileSync(b.file('modelos/camion.blend')).equals(v1));

  // B bloquea, edita y sube marcando «liberar».
  await b.page.goto(b.page.url().replace(/#.*$/, '') + '#archivos');
  await b.page.click('[data-act=lock]');
  await toast(b.page, /Bloqueado/);
  await b.page.waitForSelector('[data-act=unlock]');
  await shot(b.page, 'archivos');
  const v2 = randomBytes(3 << 20);
  chmodSync(b.file('modelos/camion.blend'), 0o644);
  writeFileSync(b.file('modelos/camion.blend'), v2);
  await syncUntil(b, 'B ve su cambio', async () => (await b.page.locator('#count-cambios').textContent()) === '1');
  await b.page.goto(b.page.url().replace(/#.*$/, '') + '#cambios');
  await b.page.click('#pick-all');
  await b.page.fill('#comment', 'Ruedas');
  await b.page.click('#commit-btn');
  await toast(b.page, /1 archivo subido/);

  // A recibe la v2 y ve que nadie lo tiene bloqueado.
  await syncUntil(a, 'A recibe la v2', () => readFileSync(a.file('modelos/camion.blend')).equals(v2));
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#archivos');
  await a.page.waitForSelector('[data-act=lock]');

  // A cambia el archivo sin bloquearlo: al subir, la app lo bloquea y lo libera sola.
  const v3 = randomBytes(3 << 20);
  chmodSync(a.file('modelos/camion.blend'), 0o644);
  writeFileSync(a.file('modelos/camion.blend'), v3);
  await syncUntil(a, 'A ve su cambio', async () => (await a.page.locator('#count-cambios').textContent()) === '1');
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#cambios');
  await a.page.click('#pick-all');
  await a.page.fill('#comment', 'Chasis');
  await a.page.click('#commit-btn');
  await toast(a.page, /1 archivo subido/);
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#archivos');
  await a.page.waitForSelector('[data-act=lock]');
  await syncUntil(b, 'B recibe la v3', () => readFileSync(b.file('modelos/camion.blend')).equals(v3));

  // Un borrado en A queda pendiente y se recupera desde Cambios.
  const { rmSync } = await import('node:fs');
  rmSync(a.file('modelos/camion.blend'));
  await syncUntil(a, 'A ve el borrado', async () => (await a.page.locator('#count-cambios').textContent()) === '1');
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#cambios');
  await shot(a.page, 'cambios-borrado');
  await a.page.click('[data-act=recover]');
  await toast(a.page, /Recuperado/);
  assert.ok(readFileSync(a.file('modelos/camion.blend')).equals(v3));

  // Archivos: carpetas en orden, solo .blend salvo que se pida, y cada carpeta
  // recuerda si está abierta aunque la lista se vuelva a dibujar.
  for (const rel of ['modelos/chapa.png', 'escenas/ESCENA_10.blend', 'escenas/ESCENA_2.blend']) {
    mkdirSync(join(a.file(rel), '..'), { recursive: true });
    writeFileSync(a.file(rel), randomBytes(2000));
  }
  await syncUntil(a, 'A ve los tres nuevos', async () => (await a.page.locator('#count-cambios').textContent()) === '3');
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#cambios');
  await a.page.click('#pick-all');
  await a.page.fill('#comment', 'Escenas');
  await a.page.click('#commit-btn');
  await toast(a.page, /3 archivos subidos/);
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#archivos');
  const shown = async (sel) => (await a.page.locator(`#files ${sel}`).allTextContents()).map((t) => t.trim());
  await waitFor('las carpetas en orden', async () => (await shown('.file-name')).join() === 'Camiones,escenas,modelos');
  assert.match(await a.page.textContent('#files-sub'), /^3 archivos \.blend/);
  for (const folder of ['escenas', 'modelos']) {
    const summary = a.page.locator('#files summary', { hasText: folder });
    if (!await summary.evaluate((e) => e.parentElement.open)) await summary.click();
  }
  assert.deepEqual(await shown('.file-row .change-path'), ['ESCENA_2.blend', 'ESCENA_10.blend', 'camion.blend']);
  await a.page.locator('#files summary', { hasText: 'modelos' }).click();
  await a.page.locator('.file-row', { hasText: 'ESCENA_2.blend' }).locator('[data-act=lock]').click();
  await a.page.waitForSelector('[data-act=unlock]');
  assert.equal(await a.page.locator('#files summary', { hasText: 'modelos' }).evaluate((e) => e.parentElement.open), false);
  await shot(a.page, 'archivos-carpetas');
  await a.page.click('[data-act=unlock]');
  await toast(a.page, /Liberado/);
  await a.page.check('#all-files');
  await a.page.fill('#filter', 'chapa');
  assert.deepEqual(await shown('.file-row .change-path'), ['chapa.png']);
  await a.page.fill('#filter', '');
  await a.page.uncheck('#all-files');
  await a.page.locator('.file-row', { hasText: 'ESCENA_2.blend' }).locator('[data-act=history]').click();
  await waitFor('el historial en el navegador', () => existsSync(a.opened) && /\/assets\/\d+#historial$/.test(readFileSync(a.opened, 'utf8')));
  // Cada archivo dice cuándo cambió y quién; el proyecto, dónde está y cuánto pesa.
  assert.match(await a.page.locator('.file-row', { hasText: 'ESCENA_2.blend' }).textContent(), /modificado \d+ .* por Guto/i);
  assert.ok((await a.page.locator('#files summary', { hasText: 'Camiones' }).textContent()).includes(join(a.root, 'Camiones')));

  // B elige no tener la carpeta escenas: se quita de su PC y lo demás sigue.
  await syncUntil(b, 'B recibe las escenas', () => existsSync(b.file('escenas/ESCENA_2.blend')));
  await b.page.goto(b.page.url().replace(/#.*$/, '') + '#proyectos');
  await b.page.locator('#projects li', { hasText: 'Camiones' }).locator('[data-act=folders]').click();
  await b.page.waitForSelector('#folders-dialog[open]');
  await b.page.uncheck('#folders-tree input[aria-label="escenas"]');
  assert.match(await b.page.textContent('#folders-total'), /En esta PC: .* de /);
  await shot(b.page, 'carpetas');
  await b.page.click('#folders-dialog [value=ok]');
  await toast(b.page, /Guardado/);
  await syncUntil(b, 'B libera las escenas', () => !existsSync(b.file('escenas/ESCENA_2.blend')));
  assert.ok(existsSync(b.file('modelos/camion.blend')));
  await waitFor('B ve la carpeta sin sincronizar', async () => /1 carpeta sin sincronizar/.test(await b.page.textContent('#projects')));

  // B, que no es administradora, crea un proyecto desde la app y le llega su carpeta.
  await b.page.goto(b.page.url().replace(/#.*$/, '') + '#proyectos');
  await b.page.click('[data-view=proyectos] [data-act=create]');
  await b.page.fill('#create-name', 'Planta');
  await b.page.click('#create-dialog [value=ok]');
  await toast(b.page, /Proyecto Planta creado/);
  await waitFor('la carpeta del proyecto nuevo', () => existsSync(join(b.root, 'Planta')));
  await b.page.locator('#projects li', { hasText: 'Planta' }).locator('[data-act=folders]').click();
  await toast(b.page, /todavía no tiene carpetas/);

  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#inicio');
  await shot(a.page, 'inicio');
  // El avance se lee en GB y en porcentaje.
  await a.page.route('**/api/state', async (route) => {
    const body = await (await route.fetch()).json();
    Object.assign(body.Status, { State: 'transfer', Message: 'Bajando archivos.', CurrentFile: 'escenas/ESCENA_2.blend', DoneBytes: 3.2 * 2 ** 30, TotalBytes: 10 * 2 ** 30 });
    await route.fulfill({ json: body });
  });
  await waitFor('el porcentaje', async () => /32 % · 3,2 GB de 10,0 GB/.test(await a.page.locator('#hero').textContent()));
  // Los botones no se rehacen con cada avance: un clic o el foco no se pierden.
  await a.page.focus('#hero [data-act=open-root]');
  await a.page.evaluate(() => { window.heroButton = document.activeElement; document.getElementById('hero-percent').textContent = ''; });
  await waitFor('otro avance', async () => (await a.page.textContent('#hero-percent')) === '32 %');
  assert.ok(await a.page.evaluate(() => document.activeElement === window.heroButton), 'el botón se rehízo');
  await shot(a.page, 'inicio-bajando');
  await a.page.unroute('**/api/state');
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#ajustes');
  await a.page.click('[data-act=blender]');
  await toast(a.page, /Código copiado/);
  assert.match(await a.page.inputValue('#blender-code'), /^3DV1:/);
  await shot(a.page, 'ajustes');
  await a.page.setViewportSize({ width: 600, height: 760 });
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#archivos');
  await shot(a.page, 'archivos-angosta');

  // La web ofrece la app solo con sesión.
  const web = await (await browser.newContext({ viewport: { width: 1100, height: 760 } })).newPage();
  await web.goto(`${BASE}/login`);
  await web.fill('input[name=username]', 'ana');
  await web.fill('input[name=password]', 'contraseña-larga-2');
  await web.click('button[type=submit]');
  await web.waitForURL(`${BASE}/`);
  await web.goto(`${BASE}/sync`);
  await web.waitForSelector('a[href="/descargar"]');
  await web.waitForSelector('a[href="/blender/3dvault.zip"]');
  await shot(web, 'web-mi-repositorio');
  const download = await web.evaluate(async () => (await fetch('/descargar', { headers: { Range: 'bytes=0-1' } })).status);
  assert.equal(download, 206);

  assert.deepEqual(errors, []);
};

try {
  await run();
  console.log('Todo bien.');
} finally {
  await browser.close();
  for (const p of procs) p.kill();
}
