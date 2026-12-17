// Respuesta visible a cada acción, en todas las páginas: avisos (toast), una
// pregunta en un <dialog> en lugar de confirm() y botones que muestran que
// están trabajando. Se carga desde layout.html.

const OK_MS = 4000;

function region() {
  let box = document.getElementById('toasts');
  if (!box) {
    box = Object.assign(document.createElement('div'), { id: 'toasts', className: 'toasts' });
    box.setAttribute('aria-live', 'polite');
    document.body.append(box);
  }
  return box;
}

// icon devuelve un icono del sprite como nodo, para armar la interfaz desde JS.
export function icon(name) {
  const ns = 'http://www.w3.org/2000/svg';
  const s = document.createElementNS(ns, 'svg');
  s.setAttribute('class', 'icon');
  s.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(ns, 'use');
  use.setAttribute('href', `/static/icons.svg#${name}`);
  s.append(use);
  return s;
}

const svg = (name) => `<svg class="icon" aria-hidden="true" focusable="false"><use href="/static/icons.svg#${name}"></use></svg>`;

// arm da a un aviso su botón de cerrar y, si es de éxito, lo quita solo. Los
// errores se quedan hasta cerrarlos: hay que poder leerlos.
function arm(t) {
  const close = () => {
    t.classList.add('leaving');
    setTimeout(() => t.remove(), 200);
  };
  t.querySelector('.toast-close')?.addEventListener('click', close);
  if (!t.classList.contains('error')) setTimeout(close, OK_MS);
}

const TOAST_ICONS = { ok: 'circle-check', error: 'circle-alert', warn: 'triangle-alert', info: 'info' };

// toast muestra un aviso. kind: 'ok', 'info', 'warn' o 'error'.
export function toast(message, kind = 'ok') {
  const t = document.createElement('div');
  t.className = `toast ${kind}`;
  t.setAttribute('role', kind === 'error' ? 'alert' : 'status');
  t.innerHTML = `${svg(TOAST_ICONS[kind] || 'circle-check')}<span></span><button class="toast-close" type="button" aria-label="Cerrar aviso">${svg('x')}</button>`;
  t.querySelector('span').textContent = message;
  region().append(t);
  arm(t);
}

// toastAfterReload deja un aviso para la página que se carga a continuación.
export function toastAfterReload(message, kind = 'ok') {
  sessionStorage.setItem('3dvault-toast', JSON.stringify({ message, kind }));
}

// ask pregunta antes de algo que no se deshace fácil. Resuelve true si se acepta.
// list: renglones que detallan qué va a pasar.
export function ask(message, { ok = 'Sí, seguir', danger = false, list = [] } = {}) {
  return new Promise((resolve) => {
    const box = document.createElement('dialog');
    box.className = 'panel ask-dialog';
    box.setAttribute('aria-labelledby', 'ask-text');
    box.innerHTML = `<form method="dialog"><p id="ask-text"></p><ul class="upload-plan"></ul><div class="form-foot"><button class="btn ghost" value="">Cancelar</button><button class="btn ${danger ? 'danger' : 'primary'}" value="ok"></button></div></form>`;
    box.querySelector('p').textContent = message;
    const ul = box.querySelector('ul');
    for (const line of list) ul.append(Object.assign(document.createElement('li'), { textContent: line }));
    if (!list.length) ul.remove();
    box.querySelector('[value=ok]').textContent = ok;
    box.addEventListener('close', () => {
      box.remove();
      resolve(box.returnValue === 'ok');
    });
    document.body.append(box);
    box.showModal();
    // En lo peligroso el foco queda en Cancelar: un Enter sin leer no borra nada.
    box.querySelector(danger ? '[value=""]' : '[value=ok]').focus();
  });
}

// Un aviso que ya viene en la página no lo anuncia el lector de pantalla: se
// vuelve a insertar en la región viva para que lo lea.
document.querySelectorAll('.toasts .toast').forEach((t) => {
  const box = t.parentNode;
  t.remove();
  setTimeout(() => box.append(t), 100);
  arm(t);
});
try {
  const pending = JSON.parse(sessionStorage.getItem('3dvault-toast'));
  sessionStorage.removeItem('3dvault-toast');
  if (pending) toast(pending.message, pending.kind);
} catch { /* nada guardado */ }

// Formularios: data-confirm pregunta antes de enviar, y el botón queda ocupado
// hasta que llega la página siguiente, para que nadie haga clic dos veces sin
// saber si funcionó. Los formularios que maneja su propio JS ya cancelan el envío.
// El botón puede llevar su propio data-confirm y formmethod.
document.addEventListener('submit', async (e) => {
  const form = e.target;
  const button = e.submitter;
  if (button?.hasAttribute('data-zip')) toast('Preparando el .zip: la descarga empieza en unos segundos.', 'info');
  const method = (button?.getAttribute('formmethod') || form.getAttribute('method') || 'get').toLowerCase();
  if (e.defaultPrevented || method !== 'post' || form.hasAttribute('hx-post')) return;
  const confirm = button?.dataset.confirm || form.dataset.confirm;
  if (confirm && !form.dataset.confirmed) {
    e.preventDefault();
    const danger = button?.classList.contains('danger') || 'danger' in form.dataset;
    if (await ask(confirm, { ok: button?.textContent.trim() || 'Sí, seguir', danger })) {
      form.dataset.confirmed = '1';
      form.requestSubmit(button);
    }
    return;
  }
  delete form.dataset.confirmed;
  if (form.dataset.busy) {
    e.preventDefault();
    return;
  }
  form.dataset.busy = '1';
  button?.classList.add('busy');
  button?.setAttribute('aria-busy', 'true');
});

// Selección múltiple: en un form[data-bulk], la casilla data-bulk-all marca o
// desmarca todas (y queda a medias si hay algunas), y los botones data-bulk-action
// solo se activan con algo marcado. Delegado: sigue andando tras un cambio de htmx.
function syncBulk(form) {
  const boxes = [...form.querySelectorAll('input[name=ids]')];
  const n = boxes.filter((b) => b.checked).length;
  const all = form.querySelector('[data-bulk-all]');
  if (all) {
    all.checked = n > 0 && n === boxes.length;
    all.indeterminate = n > 0 && n < boxes.length;
  }
  form.querySelectorAll('[data-bulk-action]').forEach((b) => { b.disabled = n === 0; });
  const label = form.querySelector('[data-bulk-count]');
  if (label) label.textContent = n ? `${n} ${n === 1 ? 'marcado' : 'marcados'}` : label.dataset.none;
}
document.addEventListener('change', (e) => {
  const form = e.target.closest?.('form[data-bulk]');
  if (!form) return;
  if (e.target.matches('[data-bulk-all]')) {
    form.querySelectorAll('input[name=ids]').forEach((b) => { b.checked = e.target.checked; });
  }
  syncBulk(form);
});
const initBulk = () => document.querySelectorAll('form[data-bulk]').forEach(syncBulk);
initBulk();
document.addEventListener('htmx:afterSettle', initBulk);
document.addEventListener('click', (e) => {
  if (e.target.closest?.('a[href*="download.zip"]')) toast('Preparando el .zip: la descarga empieza en unos segundos.', 'info');
});

// Un <select data-autosubmit> envía su formulario al cambiar; data-print imprime.
document.addEventListener('change', (e) => {
  if (e.target.matches?.('select[data-autosubmit]')) e.target.form.requestSubmit();
});
document.addEventListener('click', (e) => {
  if (e.target.closest?.('[data-print]')) print();
});

// Al volver con «Atrás», el navegador restaura la página tal cual: se suelta.
addEventListener('pageshow', () => {
  document.querySelectorAll('form[data-busy]').forEach((f) => delete f.dataset.busy);
  document.querySelectorAll('.busy').forEach((b) => {
    b.classList.remove('busy');
    b.removeAttribute('aria-busy');
  });
});
