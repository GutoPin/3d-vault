// Barra de búsqueda de arriba: combobox que mezcla comandos («clave» → cambiar
// contraseña) con archivos, proyectos, personas y solicitudes. Ctrl K o «/» la
// enfoca. Sin JS sigue siendo un formulario que lleva a /search.

import { count, el } from './lib.js';
import { icon } from './ui.js';
import { matchCommands, COMMANDS } from './commands.js';

const form = document.querySelector('form[data-cmd]');
if (form) {
  const input = form.querySelector('input');
  const pop = form.querySelector('.cmd-pop');
  const list = pop.querySelector('[role=listbox]');
  const status = pop.querySelector('.cmd-status');
  const who = { admin: 'admin' in form.dataset, assign: 'assign' in form.dataset };
  const GROUPS = { proyecto: 'Proyectos', solicitud: 'Solicitudes', persona: 'Personas', archivo: 'Archivos' };
  const ICONS = { proyecto: 'package', solicitud: 'hand', persona: 'user', archivo: 'file' };
  let options = [];
  let active = -1;
  let timer = 0;
  let pending = null;

  const open = (on) => {
    pop.hidden = !on;
    input.setAttribute('aria-expanded', String(on));
    if (!on) setActive(-1);
  };

  function setActive(i) {
    options.forEach((o, j) => o.setAttribute('aria-selected', String(j === i)));
    active = i;
    if (i >= 0) {
      input.setAttribute('aria-activedescendant', options[i].id);
      options[i].scrollIntoView({ block: 'nearest' });
    } else input.removeAttribute('aria-activedescendant');
  }

  function render(commands, hits, note) {
    list.replaceChildren();
    options = [];
    const add = (label, sub, href, iconName) => {
      const li = el('li', { role: 'option', id: `cmd-opt-${options.length}`, 'data-href': href, 'aria-selected': 'false' },
        icon(iconName), el('span', { class: 'cmd-label' }, label), sub ? el('span', { class: 'cmd-sub' }, sub) : null);
      options.push(li);
      list.append(li);
    };
    const group = (title) => list.append(el('li', { role: 'presentation', class: 'cmd-group' }, title));
    if (commands.length) {
      group('Ir a');
      for (const c of commands) add(c.label, '', c.href, c.icon);
    }
    for (const kind of Object.keys(GROUPS)) {
      const mine = hits.filter((h) => h.kind === kind);
      if (!mine.length) continue;
      group(GROUPS[kind]);
      for (const h of mine) add(h.label, h.sub, h.href, ICONS[kind]);
    }
    status.textContent = note ?? (options.length ? count(options.length, 'resultado', 'resultados') : '');
    setActive(options.length ? 0 : -1);
    open(true);
  }

  function update() {
    const q = input.value.trim();
    clearTimeout(timer);
    pending?.abort();
    if (!q) {
      render(COMMANDS.filter((c) => !c.who || who[c.who]).slice(0, 6), [], 'Escribe lo que buscas o lo que quieres hacer.');
      return;
    }
    const commands = matchCommands(q, who);
    if (q.length < 2) {
      render(commands, []);
      return;
    }
    render(commands, [], 'Buscando…');
    timer = setTimeout(async () => {
      pending = new AbortController();
      try {
        const res = await fetch(`/api/search?q=${encodeURIComponent(q)}`, { signal: pending.signal });
        const hits = res.ok ? await res.json() : [];
        if (input.value.trim() !== q) return;
        render(commands, hits, commands.length || hits.length ? null : `Nada con «${q}». Enter busca en todos los archivos.`);
      } catch (err) {
        if (err.name !== 'AbortError') render(commands, [], 'No se pudo buscar. Revisa la conexión.');
      }
    }, 150);
  }

  const go = (li) => { location.href = li.dataset.href; };

  input.addEventListener('input', update);
  input.addEventListener('focus', update);
  input.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (pop.hidden) update();
      const n = options.length;
      if (n) setActive((active + (e.key === 'ArrowDown' ? 1 : -1) + n) % n);
    } else if (e.key === 'Enter' && !pop.hidden && active >= 0) {
      e.preventDefault();
      go(options[active]);
    } else if (e.key === 'Escape') {
      if (!pop.hidden) open(false);
      else input.blur();
    }
  });
  list.addEventListener('mousedown', (e) => e.preventDefault()); // no perder el foco al hacer clic
  list.addEventListener('click', (e) => {
    const li = e.target.closest('[role=option]');
    if (li) go(li);
  });
  input.addEventListener('blur', () => open(false));

  document.addEventListener('keydown', (e) => {
    const typing = e.target.closest?.('input, textarea, select, [contenteditable]');
    if ((e.key === 'k' && (e.ctrlKey || e.metaKey)) || (e.key === '/' && !typing)) {
      e.preventDefault();
      input.focus();
      input.select();
    }
  });
}
