-- El contenido de los archivos pasa a Google Drive: un archivo de Drive por
-- contenido distinto, sin trozos. Las versiones lo encuentran por su SHA-256.
-- chunks, manifests y manifest_chunks quedan hasta que migrate-drive copie su
-- contenido a Drive.
CREATE TABLE blobs (
    sha256        TEXT    PRIMARY KEY,
    drive_file_id TEXT    NOT NULL UNIQUE,
    size          INTEGER NOT NULL,
    created_at    INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- versions deja de apuntar a manifests. SQLite no quita una columna con clave
-- foránea, así que se reconstruye la tabla con sus mismos ids.
CREATE TABLE versions_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    asset_id      INTEGER NOT NULL REFERENCES assets(id),
    number        INTEGER NOT NULL,
    file_sha256   TEXT    NOT NULL,
    size_bytes    INTEGER NOT NULL,
    comment       TEXT    NOT NULL,
    uploaded_by   INTEGER NOT NULL REFERENCES users(id),
    created_at    INTEGER NOT NULL,
    restored_from INTEGER REFERENCES versions(id) ON DELETE SET NULL,
    UNIQUE (asset_id, number)
) STRICT;

INSERT INTO versions_new (id, asset_id, number, file_sha256, size_bytes, comment, uploaded_by, created_at, restored_from)
    SELECT id, asset_id, number, file_sha256, size_bytes, comment, uploaded_by, created_at, restored_from FROM versions;

DELETE FROM sqlite_sequence WHERE name = 'versions_new';
INSERT INTO sqlite_sequence (name, seq)
    SELECT 'versions_new', MAX(seq) FROM (
        SELECT seq FROM sqlite_sequence WHERE name = 'versions'
        UNION ALL SELECT COALESCE(MAX(id), 0) FROM versions_new);

DROP TABLE versions;
ALTER TABLE versions_new RENAME TO versions;
CREATE INDEX versions_sha ON versions(file_sha256);
