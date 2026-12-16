// Prueba corta de la app de escritorio: en Cambios se suben varios archivos de una
// vez, con el avance a la vista, y se borran en 3D-Vault varios de una vez.
//
// Uso: make e2e-desktop-lote. Con SHOTS=carpeta guarda capturas.
import { chromium } from 'playwright-core';
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, chmodSync, existsSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { randomBytes } from 'node:crypto';
import assert from 'node:assert/strict';

const REPO = resolve(import.meta.dirname, '../..');
const PW = `${process.env.HOME}/.cache/ms-playwright`;
const CHROME = process.env.CHROME || `${PW}/${readdirSync(PW).filter((d) => /^chromium-\d+$/.test(d)).sort().pop()}/chrome-linux64/chrome`;
const PORT = 18082;
const BASE = `http://127.0.0.1:${PORT}`;
const SHOTS = process.env.SHOTS;
const tmp = mkdtempSync(join(tmpdir(), '3dvault-lote-e2e-'));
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
  // Cada aviso queda anotado: algunos duran menos que lo que tarda la prueba en mirar.
  await page.addInitScript(() => {
    window.__toasts = [];
    new MutationObserver((ms) => { for (const m of ms) for (const n of m.addedNodes) if (n.classList?.contains('toast')) window.__toasts.push(n.textContent); })
      .observe(document, { childList: true, subtree: true });
  });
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
  try {
    await page.waitForFunction((src) => (window.__toasts || []).some((t) => new RegExp(src).test(t)), re.source, { timeout: 60000 });
  } catch (err) {
    throw new Error(`no apareció el aviso ${re}; avisos: ${JSON.stringify(await page.evaluate(() => window.__toasts))}`);
  }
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
  mkdirSync(join(a.root, 'Camiones', 'modelos'), { recursive: true });
  const names = ['uno.blend', 'dos.blend', 'tres.blend'];
  for (const n of names) writeFileSync(a.file(`modelos/${n}`), randomBytes(24 << 20));
  await syncUntil(a, 'A ve los tres archivos', async () => (await a.page.locator('#count-cambios').textContent()) === '3');

  // Subir los tres de una vez: Marcar todo y un comentario.
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#cambios');
  await a.page.check('#pick-all');
  assert.match(await a.page.locator('#commit-btn').textContent(), /Subir 3 archivos/);
  assert.ok(await a.page.locator('#bulk-delete').isHidden(), 'sin borrados no hay botón de borrar');
  await a.page.fill('#comment', 'Primera versión');
  await a.page.click('#commit-btn');
  // El avance aparece mientras sube (con el Drive falso puede ser muy rápido).
  const sawProgress = await a.page.waitForSelector('#upload-progress:not([hidden])', { timeout: 5000 }).then(() => true, () => false);
  if (sawProgress) {
    await shot(a.page, 'cambios-subiendo');
    console.log('Avance:', await a.page.locator('#upload-progress').innerText());
  }
  await toast(a.page, /3 archivos subidos/);
  await waitFor('el avance se oculta al terminar', async () => a.page.locator('#upload-progress').isHidden());

  // En Archivos, la carpeta dice cuándo se subió lo último que tiene dentro.
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#archivos');
  await a.page.waitForSelector('.folder-date');
  assert.match(await a.page.locator('.folder-date').first().textContent(), /modificado/);
  await shot(a.page, 'archivos-fechas');

  // Borrar dos en la PC y luego en 3D-Vault de una vez.
  for (const n of names.slice(0, 2)) rmSync(a.file(`modelos/${n}`));
  await syncUntil(a, 'A ve los dos borrados', async () => (await a.page.locator('#count-cambios').textContent()) === '2');
  await a.page.goto(a.page.url().replace(/#.*$/, '') + '#cambios');
  await a.page.waitForSelector('#bulk-delete:not([hidden])');
  assert.ok(await a.page.locator('#delete-btn').isDisabled(), 'sin marcar, el botón está apagado');
  assert.ok(await a.page.locator('#commit').isHidden(), 'sin nada que subir no hay formulario de subida');
  await a.page.check('#pick-all');
  assert.match(await a.page.locator('#delete-btn').textContent(), /Borrar 2 archivos en 3D-Vault/);
  await shot(a.page, 'cambios-borrar');
  await a.page.click('#delete-btn');
  await toast(a.page, /2 archivos borrados en 3D-Vault/);
  await waitFor('Cambios queda vacío', async () => a.page.locator('#count-cambios').isHidden());

  // En el servidor solo queda el tercero.
  const login = await fetch(`${BASE}/api/login`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username: 'guto', password: 'contraseña-larga-1' }) });
  const { token } = await login.json().catch(() => ({}));
  const cookie = login.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ');
  const projects = await (await fetch(`${BASE}/api/projects`, { headers: token ? { Authorization: `Bearer ${token}` } : { Cookie: cookie } })).json();
  const p = (projects.projects || projects).find((x) => x.name === 'Camiones');
  const snap = await (await fetch(`${BASE}/api/projects/${p.id}/snapshot`, { headers: token ? { Authorization: `Bearer ${token}` } : { Cookie: cookie } })).json();
  const paths = JSON.stringify(snap);
  assert.ok(paths.includes('tres.blend') && !paths.includes('uno.blend') && !paths.includes('dos.blend'), `en el servidor: ${paths.slice(0, 300)}`);

  assert.deepEqual(errors, []);
  console.log(`Avance visto durante la subida: ${sawProgress ? 'sí' : 'no (subida demasiado rápida)'}`);
};

try {
  await run();
  console.log('Todo bien.');
} finally {
  await browser.close();
  for (const p of procs) p.kill();
}
