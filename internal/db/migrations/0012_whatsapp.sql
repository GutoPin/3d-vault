-- Avisos por WhatsApp.
--
-- Cada persona puede apagarlos en su perfil.
ALTER TABLE users ADD COLUMN whatsapp INTEGER NOT NULL DEFAULT 1 CHECK (whatsapp IN (0, 1));

-- Bandeja de salida: se escribe en la misma transacción que el aviso y la
-- envía un trabajador en segundo plano, con reintentos.
CREATE TABLE whatsapp_out (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    kind       TEXT    NOT NULL,
    -- template vacío: texto libre (solo dentro de las 24 h tras un mensaje de la persona).
    template   TEXT    NOT NULL,
    params     TEXT    NOT NULL,           -- JSON: los textos de {{1}}, {{2}}…
    buttons    TEXT    NOT NULL DEFAULT '[]', -- JSON: payload de cada botón
    request_id INTEGER REFERENCES requests(id),
    by_user    INTEGER REFERENCES users(id),
    count      INTEGER NOT NULL DEFAULT 1,  -- subidas agrupadas
    send_after INTEGER NOT NULL,
    state      TEXT    NOT NULL DEFAULT 'pendiente'
        CHECK (state IN ('pendiente', 'enviado', 'entregado', 'leido', 'error')),
    tries      INTEGER NOT NULL DEFAULT 0,
    wa_id      TEXT,
    error      TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    sent_at    INTEGER
) STRICT;
CREATE INDEX whatsapp_out_due ON whatsapp_out(state, send_after);
CREATE INDEX whatsapp_out_wa ON whatsapp_out(wa_id);
CREATE INDEX whatsapp_out_user ON whatsapp_out(user_id, id);

-- Mensajes entrantes ya procesados: Meta reintenta los webhooks.
CREATE TABLE whatsapp_in (
    wa_id      TEXT    PRIMARY KEY,
    created_at INTEGER NOT NULL
) STRICT;
