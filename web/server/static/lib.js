// Ayudas pequeñas que comparten los scripts de la web y la app de escritorio.

// fmtBytes: 1536 → «1,5 KB».
export const fmtBytes = (n) => {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${i ? n.toFixed(n < 10 ? 1 : 0) : n} ${units[i]}`.replace('.', ',');
};

// count: (3, 'archivo', 'archivos') → «3 archivos».
export const count = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// el arma un nodo. Los atributos van como atributos (true = vacío; false o null =
// ninguno). depth va por CSSOM porque la CSP no deja usar style.
export function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === false || v == null) continue;
    if (k === 'depth') node.style.setProperty('--d', v);
    else node.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat()) if (c != null && c !== false) node.append(c);
  return node;
}
