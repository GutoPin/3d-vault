-- Qué baja cada persona y desde qué equipo. Un admin marca cada equipo como de
-- la empresa o personal: no se puede saber solo. Sin claves foráneas a
-- versiones ni proyectos: la purga los borra y el registro debe quedar.
CREATE TABLE devices (
    client_id  TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL,
    kind       TEXT    NOT NULL DEFAULT '' CHECK (kind IN ('', 'empresa', 'personal')),
    last_ip    TEXT    NOT NULL DEFAULT '',
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE downloads (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    client_id  TEXT    NOT NULL,
    what       TEXT    NOT NULL,
    bytes      INTEGER NOT NULL,
    ip         TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX downloads_client ON downloads(client_id, created_at);
