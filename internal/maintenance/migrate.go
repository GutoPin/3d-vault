package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"time"

	"3d-vault/internal/chunker"
	"3d-vault/internal/db"
	"3d-vault/internal/drive"
	"3d-vault/internal/store"
)

// MigrateReport resume una migración a Drive.
type MigrateReport struct {
	// Uploaded son los contenidos subidos ahora; Found, los que ya estaban en
	// Drive de un intento anterior cortado.
	Uploaded int
	Found    int
	Bytes    int64
}

// MigrateToDrive sube a Drive el contenido de cada versión que aún no tiene
// archivo en Drive, armándolo desde los trozos. Se puede repetir: lo ya subido se
// reconoce por su SHA-256 y no se vuelve a subir. progress, si no es nil, recibe
// cada contenido terminado.
func MigrateToDrive(ctx context.Context, database *db.DB, chunks *store.Store, drv *drive.Client, folder string, progress func(done, total int, name string)) (MigrateReport, error) {
	type pending struct {
		sha, name string
	}
	var todo []pending
	err := database.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT v.file_sha256, MIN(a.path) FROM versions v JOIN assets a ON a.id = v.asset_id
			WHERE NOT EXISTS (SELECT 1 FROM blobs b WHERE b.sha256 = v.file_sha256)
			GROUP BY v.file_sha256`)
		if err != nil {
			return fmt.Errorf("listar contenidos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var p pending
			if err := rows.Scan(&p.sha, &p.name); err != nil {
				return err
			}
			todo = append(todo, p)
		}
		return rows.Err()
	})
	if err != nil || len(todo) == 0 {
		return MigrateReport{}, err
	}

	// Lo subido por un intento anterior que se cortó antes de registrarlo.
	files, err := drv.List(ctx, folder)
	if err != nil {
		return MigrateReport{}, fmt.Errorf("listar la carpeta de Drive: %w", err)
	}
	inDrive := make(map[string]drive.File)
	for _, f := range files {
		if f.SHA256Checksum == f.AppProperties["sha256"] {
			inDrive[f.SHA256Checksum] = f
		}
	}

	var report MigrateReport
	for i, p := range todo {
		f, found := inDrive[p.sha]
		if !found {
			if f, err = uploadFromChunks(ctx, database, chunks, drv, folder, p.sha, p.name); err != nil {
				return report, fmt.Errorf("%s: %w", p.name, err)
			}
			report.Uploaded++
		} else {
			report.Found++
		}
		err := database.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO blobs(sha256, drive_file_id, size, created_at) VALUES (?, ?, ?, ?)`,
				p.sha, f.ID, f.Size, time.Now().UnixMilli())
			return err
		})
		if err != nil {
			return report, fmt.Errorf("registrar %s: %w", p.name, err)
		}
		report.Bytes += f.Size
		if progress != nil {
			progress(i+1, len(todo), p.name)
		}
	}
	return report, nil
}

func uploadFromChunks(ctx context.Context, database *db.DB, chunks *store.Store, drv *drive.Client, folder, sha, name string) (drive.File, error) {
	r := &chunkReaderAt{store: chunks}
	err := database.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT mc.chunk_sha256, mc.size FROM manifests m
			JOIN manifest_chunks mc ON mc.manifest_id = m.id
			WHERE m.file_sha256 = ? ORDER BY mc.idx`, sha)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				text string
				size int64
			)
			if err := rows.Scan(&text, &size); err != nil {
				return err
			}
			h, err := chunker.ParseHash(text)
			if err != nil {
				return err
			}
			r.hashes = append(r.hashes, h)
			r.starts = append(r.starts, r.size)
			r.size += size
		}
		return rows.Err()
	})
	if err != nil {
		return drive.File{}, fmt.Errorf("leer el manifiesto: %w", err)
	}
	if r.size == 0 && sha != emptySHA256 {
		return drive.File{}, errors.New("no hay manifiesto para este contenido")
	}

	session, err := drv.CreateUploadSession(ctx, folder, path.Base(name)+" · "+sha[:8], r.size, map[string]string{"sha256": sha}, "")
	if err != nil {
		return drive.File{}, err
	}
	f, err := drive.Upload(ctx, nil, session, r, r.size, nil)
	if err != nil {
		return drive.File{}, err
	}
	if f.SHA256Checksum != sha || f.Size != r.size {
		_ = drv.Trash(context.WithoutCancel(ctx), f.ID)
		return drive.File{}, fmt.Errorf("Drive recibió otro contenido (%s, %d bytes)", f.SHA256Checksum, f.Size)
	}
	return f, nil
}

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// chunkReaderAt lee un archivo armado con trozos. Guarda el último trozo leído:
// una subida lee en orden, en bloques mucho más chicos que un trozo.
type chunkReaderAt struct {
	store  *store.Store
	hashes []chunker.Hash
	starts []int64
	size   int64

	cached int
	data   []byte
}

func (r *chunkReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) {
		if off >= r.size {
			return n, io.EOF
		}
		i := sort.Search(len(r.starts), func(i int) bool { return r.starts[i] > off }) - 1
		if r.data == nil || r.cached != i {
			data, err := r.store.Get(r.hashes[i])
			if err != nil {
				return n, fmt.Errorf("leer trozo: %w", err)
			}
			r.cached, r.data = i, data
		}
		c := copy(p[n:], r.data[off-r.starts[i]:])
		n += c
		off += int64(c)
	}
	return n, nil
}
