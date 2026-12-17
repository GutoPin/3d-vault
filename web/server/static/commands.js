// Comandos de la barra de búsqueda: a dónde ir o qué hacer, con palabras que la
// gente usa aunque no sepa el nombre exacto («clave» → cambiar contraseña). Sin
// DOM, para probarlo con Node (web/commands_test.mjs).

// fold quita tildes y mayúsculas: «Contraseña» → «contrasena».
export const fold = (s) => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();

// who: 'admin' solo para el administrador; 'assign' para admin y desarrolladores.
export const COMMANDS = [
  { label: 'Mi trabajo', href: '/mi-trabajo', icon: 'clock', words: 'horas tiempo semana jornada mis horas corregir ajuste' },
  { label: 'Solicitudes', href: '/solicitudes', icon: 'hand', words: 'pedidos tareas encargos pendientes' },
  { label: 'Nueva solicitud', href: '/solicitudes/nueva', icon: 'plus', words: 'asignar pedir tarea encargar crear solicitud modelo', who: 'assign' },
  { label: 'Solicitudes libres', href: '/solicitudes?ver=libres', icon: 'hand', words: 'tomar libres disponibles sin asignar' },
  { label: 'Avisos', href: '/avisos', icon: 'info', words: 'notificaciones campana menciones mensajes' },
  { label: 'Reportes', href: '/reportes', icon: 'file-text', words: 'informe reporte semana mes csv excel imprimir' },
  { label: 'Panel', href: '/panel', icon: 'chart-column', words: 'kpi dashboard tablero avance equipo indicadores semaforo', who: 'admin' },
  { label: 'Cambiar contraseña', href: '/account#contrasena', icon: 'lock', words: 'clave password contrasena acceso' },
  { label: 'Mi perfil y teléfono', href: '/account#perfil', icon: 'user', words: 'telefono celular whatsapp numero nombre perfil cuenta' },
  { label: 'Mis bloqueos', href: '/account', icon: 'lock', words: 'bloqueados liberar desbloquear mis archivos' },
  { label: 'App de escritorio', href: '/sync', icon: 'monitor', words: 'descargar instalar app sincronizar carpeta windows programa' },
  { label: 'Complemento de Blender', href: '/blender/3dvault.zip', icon: 'download', words: 'blender addon complemento plugin codigo conectar' },
  { label: 'Actividad', href: '/activity', icon: 'activity', words: 'historial quien subio cambios registro log' },
  { label: 'Proyectos', href: '/', icon: 'package', words: 'todos proyectos lista inicio' },
  { label: 'Nuevo proyecto', href: '/#nuevo-proyecto', icon: 'folder-plus', words: 'crear proyecto nuevo' },
  { label: 'Proyectos borrados', href: '/#borrados', icon: 'rotate-ccw', words: 'recuperar papelera borrados eliminados restaurar' },
  { label: 'Buscar archivos', href: '/search', icon: 'search', words: 'buscar encontrar archivo' },
  { label: 'Guía', href: '/guia', icon: 'book-open', words: 'ayuda manual como tutorial' },
  { label: 'Usuarios', href: '/admin/users', icon: 'users', words: 'cuentas roles personas crear usuario modelador desarrollador', who: 'admin' },
  { label: 'Bloqueos de todos', href: '/admin/locks', icon: 'lock', words: 'bloqueos forzar desbloquear liberar', who: 'admin' },
  { label: 'Equipos', href: '/admin/devices', icon: 'monitor', words: 'pcs dispositivos descargas', who: 'admin' },
  { label: 'Versiones de programas', href: '/admin/versiones', icon: 'circle-check', words: 'actualizar desactualizado version app blender', who: 'admin' },
  { label: 'Espacio en Drive', href: '/admin/storage', icon: 'hard-drive', words: 'espacio disco drive almacenamiento liberar vaciar', who: 'admin' },
];

const words = (s) => fold(s).split(/[^\p{L}\p{N}]+/u).filter(Boolean);

// score: 0 si no coincide. Cada palabra buscada tiene que empezar alguna palabra
// del nombre o de las claves; el nombre pesa más.
export function score(cmd, query) {
  const q = words(query);
  if (!q.length) return 0;
  const label = words(cmd.label);
  const keys = words(cmd.words);
  let total = 0;
  for (const w of q) {
    if (label.some((l) => l.startsWith(w))) total += 3;
    else if (keys.some((k) => k.startsWith(w))) total += 1;
    else return 0;
  }
  if (fold(cmd.label).startsWith(fold(query.trim()))) total += 2;
  return total;
}

// matchCommands devuelve los comandos para esa búsqueda y esa persona, mejores primero.
export function matchCommands(query, { admin = false, assign = false } = {}, limit = 6) {
  return COMMANDS
    .filter((c) => !c.who || (c.who === 'admin' ? admin : assign))
    .map((c) => ({ c, s: score(c, query) }))
    .filter((x) => x.s > 0)
    .sort((a, b) => b.s - a.s)
    .slice(0, limit)
    .map((x) => x.c);
}
