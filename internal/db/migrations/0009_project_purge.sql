-- Vaciar un proyecto borrado (purge --project) quita todas sus versiones y manda
-- a la papelera de Drive el contenido que ningún otro proyecto usa. La fila del
-- proyecto y las de sus archivos quedan para la actividad y los eventos, pero
-- ya no se puede recuperar. purged_at dice cuándo se vació.
ALTER TABLE projects ADD COLUMN purged_at INTEGER;
