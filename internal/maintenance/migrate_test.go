package maintenance

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"3d-vault/internal/chunker"
	"3d-vault/internal/store"
)

// TestMigrateToDrive deja a.blend como antes de Drive (solo en trozos), lo migra,
// y repite como si un intento anterior se hubiera cortado tras subir.
func TestMigrateToDrive(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	sha := f.result.Version.FileSHA256

	chunks, err := store.New(filepath.Join(f.dir, ChunksDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chunks.Close() })
	f.exec(t, `INSERT INTO manifests(file_sha256, chunk_count, size_bytes) VALUES (?, 0, ?)`, sha, len(f.data))
	c := chunker.New(bytes.NewReader(f.data))
	for idx := 0; ; idx++ {
		chunk, err := c.Next()
		if err != nil {
			break
		}
		stored, err := chunks.Put(chunk.Hash, chunk.Data)
		if err != nil {
			t.Fatal(err)
		}
		f.exec(t, `INSERT OR IGNORE INTO chunks(sha256, size, stored_size, created_at) VALUES (?, ?, ?, 0)`, chunk.Hash.String(), len(chunk.Data), stored)
		f.exec(t, `INSERT INTO manifest_chunks(manifest_id, idx, chunk_sha256, size) SELECT id, ?, ?, ? FROM manifests WHERE file_sha256 = ?`, idx, chunk.Hash.String(), len(chunk.Data), sha)
	}
	// Sin el archivo en Drive ni su registro, como antes de migrar.
	f.exec(t, `DELETE FROM blobs`)
	f.drive.Mu.Lock()
	clear(f.drive.Files)
	f.drive.Mu.Unlock()
	if r := f.check(t, f.database); len(r.Missing) != 1 {
		t.Fatalf("Check antes de migrar = %+v", r)
	}

	migrate := func() MigrateReport {
		t.Helper()
		var calls int
		report, err := MigrateToDrive(ctx, f.database, chunks, f.drive.Client(), folder, func(done, total int, name string) { calls++ })
		if err != nil {
			t.Fatalf("MigrateToDrive: %v", err)
		}
		if calls != report.Uploaded+report.Found {
			t.Errorf("progreso llamado %d veces, informe %+v", calls, report)
		}
		return report
	}

	if r := migrate(); r.Uploaded != 1 || r.Found != 0 || r.Bytes != int64(len(f.data)) {
		t.Fatalf("primera migración = %+v", r)
	}
	if r := f.check(t, f.database); !r.OK() || r.Orphans != 0 {
		t.Fatalf("Check tras migrar = %+v", r)
	}
	if got := readVersion(t, f.svc, f.result.Version.ID); !bytes.Equal(got, f.data) {
		t.Fatal("el contenido migrado no coincide")
	}

	// Corte tras subir y antes de registrar: lo encuentra y no vuelve a subirlo.
	f.exec(t, `DELETE FROM blobs`)
	if r := migrate(); r.Uploaded != 0 || r.Found != 1 {
		t.Fatalf("migración repetida = %+v", r)
	}
	// Ya no queda nada por hacer.
	if r := migrate(); r != (MigrateReport{}) {
		t.Fatalf("migración sin pendientes = %+v", r)
	}
	if r := f.check(t, f.database); !r.OK() || r.Orphans != 0 {
		t.Fatalf("Check final = %+v", r)
	}
}
