// Al escribir @ en un <textarea data-mentions> sugiere a las personas de
// 3D-Vault. Flechas para elegir, Enter o Tab para completar, Escape para cerrar.

let users = null;
async function loadUsers() {
  if (!users) {
    users = fetch('/usuarios.json', { headers: { Accept: 'application/json' } })
      .then((r) => (r.ok ? r.json() : []))
      .catch(() => []);
  }
  return users;
}

const fold = (s) => s.normalize('NFD').replace(/[̀-ͯ]/g, '').toLowerCase();

// queryAt devuelve lo escrito tras la @ más cercana al cursor, si es una mención.
function queryAt(area) {
  const upto = area.value.slice(0, area.selectionStart);
  const m = /(^|[^\w@.])@([\w.-]{0,32})$/.exec(upto);
  return m ? { text: m[2], start: upto.length - m[2].length - 1 } : null;
}

function attach(area) {
  const menu = document.createElement('ul');
  menu.className = 'mention-menu';
  menu.setAttribute('role', 'listbox');
  menu.hidden = true;
  document.body.append(menu);
  let items = [];
  let active = 0;
  let query = null;

  const close = () => { menu.hidden = true; items = []; };
  const pick = (u) => {
    if (!u || !query) return;
    const before = area.value.slice(0, query.start);
    const after = area.value.slice(area.selectionStart);
    const insert = `@${u.username} `;
    area.value = before + insert + after;
    const pos = before.length + insert.length;
    area.setSelectionRange(pos, pos);
    close();
    area.focus();
  };
  const draw = () => {
    menu.replaceChildren(...items.map((u, i) => {
      const li = document.createElement('li');
      li.setAttribute('role', 'option');
      li.setAttribute('aria-selected', String(i === active));
      li.append(Object.assign(document.createElement('b'), { textContent: u.name }),
        Object.assign(document.createElement('span'), { className: 'sub', textContent: `@${u.username}` }));
      li.addEventListener('mousedown', (e) => { e.preventDefault(); pick(u); });
      return li;
    }));
  };
  const place = () => {
    const r = area.getBoundingClientRect();
    menu.style.left = `${window.scrollX + r.left}px`;
    menu.style.top = `${window.scrollY + r.bottom + 4}px`;
  };

  area.addEventListener('input', async () => {
    query = queryAt(area);
    if (!query) return close();
    const q = fold(query.text);
    const list = await loadUsers();
    items = list.filter((u) => fold(u.username).startsWith(q) || fold(u.name).split(/\s+/).some((w) => w.startsWith(q))).slice(0, 8);
    if (!items.length) return close();
    active = 0;
    draw();
    place();
    menu.hidden = false;
  });
  area.addEventListener('keydown', (e) => {
    if (menu.hidden) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      active = (active + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length;
      draw();
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      pick(items[active]);
    } else if (e.key === 'Escape') {
      close();
    }
  });
  area.addEventListener('blur', () => setTimeout(close, 150));
}

document.querySelectorAll('textarea[data-mentions]').forEach(attach);
