// Pruebas del núcleo de sincronización web. Se ejecuta con: node --test web/
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import { createServer } from 'node:http';
import { PIECE, scan, Sha256, uploadToDrive } from './server/static/sync/core.js';

test('Sha256 coincide con node:crypto en cualquier troceo', () => {
  for (const size of [0, 1, 55, 56, 63, 64, 65, 119, 120, 1000, 100003]) {
    const data = randomBytes(size);
    const h = new Sha256();
    for (let i = 0; i < size; i += 37) h.update(data.subarray(i, i + 37));
    assert.equal(h.hex(), createHash('sha256').update(data).digest('hex'), `tamaño ${size}`);
  }
});

test('scan da el hash y el tamaño del archivo', async () => {
  const data = randomBytes(9 << 20);
  const got = await scan(new Blob([data]));
  assert.deepEqual(got, { sha256: createHash('sha256').update(data).digest('hex'), size: data.length });
});

// session imita una sesión resumable de Drive. failFirst hace que la primera
// pieza guarde solo la mitad y falle, como una conexión que se cae.
function session({ failFirst }) {
  let stored = Buffer.alloc(0);
  let failed = false;
  const server = createServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = Buffer.concat(chunks);
    const m = /^bytes (\d+)-(\d+)\/(\d+)$/.exec(req.headers['content-range'] || '');
    const total = Number((req.headers['content-range'] || '').split('/')[1]);
    if (m) {
      if (Number(m[1]) !== stored.length) {
        res.writeHead(400).end('desfase');
        return;
      }
      if (failFirst && !failed) {
        failed = true;
        stored = Buffer.concat([stored, body.subarray(0, body.length / 2)]);
        res.writeHead(503).end();
        return;
      }
      stored = Buffer.concat([stored, body]);
    }
    if (stored.length < total) {
      res.writeHead(308, stored.length ? { Range: `bytes=0-${stored.length - 1}` } : {}).end();
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ id: 'f1', sha256Checksum: createHash('sha256').update(stored).digest('hex') }));
  });
  return new Promise((resolve) => server.listen(0, () => resolve({ server, url: `http://127.0.0.1:${server.address().port}/s`, stored: () => stored })));
}

test('uploadToDrive sube por piezas y sigue tras un corte', async () => {
  const data = randomBytes(PIECE + (3 << 20));
  const s = await session({ failFirst: true });
  try {
    const seen = [];
    const f = await uploadToDrive(s.url, new Blob([data]), (n) => seen.push(n));
    assert.equal(f.id, 'f1');
    assert.equal(f.sha256Checksum, createHash('sha256').update(data).digest('hex'));
    assert.ok(s.stored().equals(data));
    assert.equal(seen.at(-1), data.length);
  } finally {
    s.server.close();
  }
});

test('uploadToDrive sube un archivo vacío', async () => {
  const s = await session({ failFirst: false });
  try {
    const f = await uploadToDrive(s.url, new Blob([]));
    assert.equal(f.id, 'f1');
  } finally {
    s.server.close();
  }
});
