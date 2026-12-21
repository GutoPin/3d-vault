-- Carpetas privadas, compartidas como visor o editor, y super admin.
--
-- Un proyecto con dueño es una carpeta privada: solo la ven su dueño, a
-- quienes se la comparte y los administradores. Sin dueño, es del equipo.
ALTER TABLE projects ADD COLUMN owner_id INTEGER REFERENCES users(id);

CREATE TABLE project_members (
    project_id INTEGER NOT NULL REFERENCES projects(id),
    user_id    INTEGER NOT NULL REFERENCES users(id),
    role       TEXT    NOT NULL CHECK (role IN ('visor', 'editor')),
    added_by   INTEGER NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (project_id, user_id)
) STRICT;
CREATE INDEX project_members_user ON project_members(user_id);

-- El super admin es un admin con esta marca: cambiar el CHECK de role
-- obligaría a reconstruir users.
ALTER TABLE users ADD COLUMN is_super INTEGER NOT NULL DEFAULT 0 CHECK (is_super IN (0, 1));
