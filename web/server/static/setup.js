// Ponerme al día: marca cada paso apenas el servidor lo detecta (la app de
// escritorio al día, Blender conectado con el complemento nuevo).

const $ = (id) => document.getElementById(id);

const STATES = {
  done: 'Listo',
  old: 'Versión vieja',
  todo: 'Pendiente',
};

function paint(st) {
  const steps = { app: st.app, blender: st.blender, ack: st.ack };
  for (const [name, ok] of Object.entries(steps)) {
    const li = document.querySelector(`[data-step="${name}"]`);
    if (!li) continue;
    li.classList.toggle('done', ok);
    li.classList.toggle('old', name === 'blender' && !ok && st.blender_old);
    const state = li.querySelector('[data-state]');
    const kind = ok ? 'done' : name === 'blender' && st.blender_old ? 'old' : 'todo';
    state.textContent = STATES[kind];
    state.className = `setup-state pill ${kind === 'done' ? 'pos' : 'warn'}`;
    const detail = li.querySelector('[data-detail]');
    if (detail && name !== 'ack') detail.textContent = name === 'app' ? st.app_detail : st.blender_detail;
  }
  $('ack').hidden = st.ack;
  $('setup-count').textContent = st.done ? 'Todo listo' : `${3 - st.left} de 3 listos`;
  $('setup-done').hidden = !st.done;
}

async function refresh() {
  try {
    const res = await fetch('/api/setup', { cache: 'no-store' });
    if (res.ok) paint(await res.json());
  } catch { /* sin red: se reintenta */ }
}

// Cada 4 s mientras la página se ve: así el paso se marca al momento.
refresh();
setInterval(() => document.visibilityState === 'visible' && refresh(), 4000);
document.addEventListener('visibilitychange', () => document.visibilityState === 'visible' && refresh());

$('ack').addEventListener('click', async () => {
  $('ack').disabled = true;
  await fetch('/api/setup/entendido', { method: 'POST' }).catch(() => {});
  $('ack').disabled = false;
  refresh();
});
