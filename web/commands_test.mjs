import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fold, matchCommands } from './server/static/commands.js';

const first = (q, who) => matchCommands(q, who)[0]?.label;

test('palabras clave sin tildes ni mayúsculas', () => {
  assert.equal(fold('Contraseña Teléfono'), 'contrasena telefono');
  assert.equal(first('clave'), 'Cambiar contraseña');
  assert.equal(first('Contraseña'), 'Cambiar contraseña');
  assert.equal(first('whatsapp'), 'Mi perfil y teléfono');
  assert.equal(first('informe mes'), 'Reportes');
});

test('lo del admin solo lo ve el admin', () => {
  assert.equal(first('kpi'), undefined);
  assert.equal(first('kpi', { admin: true }), 'Panel');
  assert.notEqual(first('asignar'), 'Nueva solicitud');
  assert.equal(first('asignar', { assign: true }), 'Nueva solicitud');
});

test('el nombre pesa más que las claves', () => {
  assert.equal(first('sol'), 'Solicitudes');
  assert.deepEqual(matchCommands('zzz'), []);
});
