-- Notas en el proyecto, en una carpeta o en un archivo, para dar indicaciones a
-- los demás. path vacío es el proyecto entero. Se guardan por ruta, no por
-- archivo: una carpeta no tiene fila propia si no está vacía.
CREATE TABLE notes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id INTEGER NOT NULL REFERENCES projects(id),
    path       TEXT    NOT NULL,
    path_key   TEXT    NOT NULL,
    body       TEXT    NOT NULL,
    created_by INTEGER NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    deleted_at INTEGER
) STRICT;

CREATE INDEX notes_place ON notes(project_id, path_key);

-- Solicitudes: alguien pide un modelo; lo toma un modelador (o se asigna a uno)
-- y pasa por abierta → en curso → por revisar → resuelta.
CREATE TABLE requests (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    title       TEXT    NOT NULL,
    body        TEXT    NOT NULL,
    project_id  INTEGER REFERENCES projects(id),
    folder      TEXT    NOT NULL DEFAULT '',
    assignee_id INTEGER REFERENCES users(id),
    status      TEXT    NOT NULL,
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX requests_status ON requests(status);

CREATE TABLE request_comments (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id INTEGER NOT NULL REFERENCES requests(id),
    user_id    INTEGER NOT NULL REFERENCES users(id),
    body       TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX request_comments_request ON request_comments(request_id);

-- Avisos para una persona: la mencionaron con @, le asignaron una solicitud o
-- cambió una que pidió. seen_at vacío: sin leer.
CREATE TABLE notices (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    kind       TEXT    NOT NULL,
    by_user    INTEGER NOT NULL REFERENCES users(id),
    note_id    INTEGER REFERENCES notes(id),
    request_id INTEGER REFERENCES requests(id),
    text       TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    seen_at    INTEGER
) STRICT;

CREATE INDEX notices_user ON notices(user_id, seen_at);
