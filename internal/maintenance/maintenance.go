// Package maintenance implementa las copias de seguridad, su restauración y la
// verificación del contenido en Drive. La usan los comandos de administración del servidor.
package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"3d-vault/internal/db"
	"3d-vault/internal/drive"
)

const (
	// DatabaseFile es el nombre de la base dentro de DATA_DIR y de una copia.
	DatabaseFile = "vault.db"
	// ChunksDir guarda los trozos de antes de Drive, hasta que migrate-drive los
	// copie y el administrador los borre.
	ChunksDir = "chunks"

	dirPerm = 0o750
)

// Backup copia la base a dir y puede ejecutarse con el servidor en marcha. El
// contenido de los archivos está en Drive, que guarda lo borrado 30 días en su
// papelera. La base nueva reemplaza a la anterior al final, así que si la copia
// falla a medias, la carpeta conserva la copia anterior completa.
func Backup(ctx context.Context, database *db.DB, dir string) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("crear la carpeta de copia: %w", err)
	}
	// Un nombre único: dos copias a la vez en la misma carpeta no se pisan.
	// ponytail: si el proceso muere aquí, queda un vault.db.nueva-* que se borra a mano.
	tmp, err := os.CreateTemp(dir, DatabaseFile+".nueva-*")
	if err != nil {
		return fmt.Errorf("crear la copia de la base: %w", err)
	}
	_ = tmp.Close()
	newDB := tmp.Name()
	defer os.Remove(newDB) // Ya no existe si la copia terminó bien.
	if err := database.BackupTo(ctx, newDB); err != nil {
		return err
	}
	if err := os.Rename(newDB, filepath.Join(dir, DatabaseFile)); err != nil {
		return fmt.Errorf("mover la copia de la base: %w", err)
	}
	return nil
}

// ErrDataExists indica que el destino de una restauración ya tiene datos.
var ErrDataExists = errors.New("ya existe una base de datos en el destino: usa --force para apartarla y restaurar")

// Restore recupera un backup en dataDir. Con force, aparta la base existente en
// lugar de borrarla. El servidor debe estar detenido.
func Restore(ctx context.Context, from, dataDir string, force bool, now time.Time) error {
	src := filepath.Join(from, DatabaseFile)
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("no hay copia en %s: %w", from, err)
	}
	if err := os.MkdirAll(dataDir, dirPerm); err != nil {
		return fmt.Errorf("crear la carpeta de datos: %w", err)
	}

	dst := filepath.Join(dataDir, DatabaseFile)
	if _, err := os.Stat(dst); err == nil {
		if !force {
			return ErrDataExists
		}
		if err := setAside(dst, now); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("consultar la base de datos: %w", err)
	}

	if err := copyFileAtomic(src, dst); err != nil {
		return err
	}

	// Sin esto, un agente seguiría pidiendo eventos desde un número que ya no
	// significa lo mismo y se saltaría cambios.
	database, err := db.Open(ctx, dst)
	if err != nil {
		return err
	}
	defer database.Close()
	return database.RegenerateEpoch(ctx)
}

func setAside(path string, now time.Time) error {
	suffix := ".antes-de-restaurar-" + now.UTC().Format("20060102-150405")
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Rename(name, name+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("apartar la base de datos: %w", err)
		}
	}
	return nil
}

func copyFileAtomic(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("abrir la copia: %w", err)
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp-*")
	if err != nil {
		return fmt.Errorf("crear temporal: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return fmt.Errorf("copiar la base de datos: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sincronizar la base de datos: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("cerrar la base de datos: %w", err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return fmt.Errorf("mover la base de datos: %w", err)
	}
	return nil
}

// CheckReport es el resultado de comparar la base con la carpeta de Drive.
type CheckReport struct {
	Checked int
	// Missing son contenidos de versiones que no están en Drive, por ejemplo
	// porque falta migrate-drive. Corrupt, los que están con otro tamaño o hash.
	Missing []string
	Corrupt []string
	// Orphans son archivos de la carpeta que ninguna versión usa. Son inofensivos:
	// quedan de subidas que no se terminaron de confirmar.
	Orphans int
}

// OK indica que todo el contenido de las versiones está bien en Drive.
func (r CheckReport) OK() bool {
	return len(r.Corrupt) == 0 && len(r.Missing) == 0
}

// Check comprueba con el listado de la carpeta de Drive, que trae tamaño y
// SHA-256 de cada archivo, que el contenido de todas las versiones esté allí.
func Check(ctx context.Context, database *db.DB, drv *drive.Client, folder string) (CheckReport, error) {
	files, err := drv.List(ctx, folder)
	if err != nil {
		return CheckReport{}, fmt.Errorf("listar la carpeta de Drive: %w", err)
	}
	byID := make(map[string]drive.File, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}

	var report CheckReport
	used := make(map[string]bool)
	err = database.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT DISTINCT v.file_sha256, b.drive_file_id, b.size FROM versions v
			LEFT JOIN blobs b ON b.sha256 = v.file_sha256`)
		if err != nil {
			return fmt.Errorf("listar contenidos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				sha     string
				driveID sql.NullString
				size    sql.NullInt64
			)
			if err := rows.Scan(&sha, &driveID, &size); err != nil {
				return fmt.Errorf("leer contenido: %w", err)
			}
			report.Checked++
			f, ok := byID[driveID.String]
			switch {
			case !driveID.Valid || !ok:
				report.Missing = append(report.Missing, sha)
			case f.Size != size.Int64 || f.SHA256Checksum != sha:
				report.Corrupt = append(report.Corrupt, sha)
			}
			used[driveID.String] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
		// Un contenido registrado sin versión que lo use todavía no es huérfano:
		// lo quita purge.
		rows2, err := tx.QueryContext(ctx, `SELECT drive_file_id FROM blobs`)
		if err != nil {
			return fmt.Errorf("listar contenidos: %w", err)
		}
		defer rows2.Close()
		for rows2.Next() {
			var id string
			if err := rows2.Scan(&id); err != nil {
				return err
			}
			used[id] = true
		}
		return rows2.Err()
	})
	if err != nil {
		return CheckReport{}, err
	}
	for _, f := range files {
		if !used[f.ID] {
			report.Orphans++
		}
	}
	return report, nil
}
