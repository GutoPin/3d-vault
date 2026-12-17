-- Roles, teléfono, estimaciones y horas.
--
-- Cada cuenta tiene un rol en lugar de is_admin: admin (administra y asigna),
-- desarrollador (asigna solicitudes) o modelador. El teléfono servirá para los
-- avisos por WhatsApp.
ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'modelador'
    CHECK (role IN ('admin', 'modelador', 'desarrollador'));
UPDATE users SET role = 'admin' WHERE is_admin = 1;
ALTER TABLE users DROP COLUMN is_admin;
ALTER TABLE users ADD COLUMN phone TEXT NOT NULL DEFAULT '';

-- Horas estimadas (en minutos; 0 = sin estimar) y fecha de entrega.
ALTER TABLE projects ADD COLUMN estimate_minutes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN due_at INTEGER;
ALTER TABLE requests ADD COLUMN estimate_minutes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE requests ADD COLUMN due_at INTEGER;
-- El avance que declara quien hace la solicitud.
ALTER TABLE requests ADD COLUMN progress INTEGER NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100);
-- Cuándo se resolvió: updated_at también cambia con cada mensaje.
ALTER TABLE requests ADD COLUMN resolved_at INTEGER;
UPDATE requests SET resolved_at = updated_at WHERE status = 'resuelta';

-- Un aviso de «necesito este archivo» apunta al archivo.
ALTER TABLE notices ADD COLUMN asset_id INTEGER REFERENCES assets(id);

-- Correcciones a mano de las horas medidas: minutos que se suman (o restan) a
-- una persona en un proyecto un día concreto (YYYY-MM-DD en la zona del servidor).
CREATE TABLE time_adjustments (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    project_id INTEGER NOT NULL REFERENCES projects(id),
    day        TEXT    NOT NULL,
    minutes    INTEGER NOT NULL,
    note       TEXT    NOT NULL,
    created_by INTEGER NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX time_adjustments_day ON time_adjustments(day);
