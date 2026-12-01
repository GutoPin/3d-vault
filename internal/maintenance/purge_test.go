package maintenance

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"3d-vault/internal/vault"
)

var (
	longAgo = time.Now().AddDate(-1, 0, 0)
	cutoff  = time.Now().AddDate(0, 0, -180)
)

func (f *fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := f.database.WriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// addVersions sube versiones de a.blend hasta llegar a n.
func (f *fixture) addVersions(t *testing.T, n int) {
	t.Helper()
	for i := 2; i <= n; i++ {
		in := vault.CommitInput{AssetID: f.result.Asset.ID, BaseVersion: int64(i - 1), Content: f.upload(fmt.Appendf(nil, "versión %d", i)), Comment: "Cambio"}
		if _, err := f.svc.CommitVersion(context.Background(), f.actor, in); err != nil {
			t.Fatalf("CommitVersion %d: %v", i, err)
		}
	}
}

// age hace que las versiones hasta upTo tengan un año.
func (f *fixture) age(t *testing.T, upTo int) {
	t.Helper()
	f.exec(t, `UPDATE versions SET created_at = ? WHERE asset_id = ? AND number <= ?`, longAgo.UnixMilli(), f.result.Asset.ID, upTo)
}

func (f *fixture) numbers(t *testing.T) []int64 {
	t.Helper()
	var numbers []int64
	err := f.database.ReadTx(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT number FROM versions WHERE asset_id = ? ORDER BY number`, f.result.Asset.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n int64
			if err := rows.Scan(&n); err != nil {
				return err
			}
			numbers = append(numbers, n)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return numbers
}

// trashed cuenta los archivos de la papelera del Drive falso.
func (f *fixture) trashed() int {
	f.drive.Mu.Lock()
	defer f.drive.Mu.Unlock()
	n := 0
	for _, file := range f.drive.Files {
		if file.Trashed {
			n++
		}
	}
	return n
}

func (f *fixture) purge(t *testing.T, keepLast int, apply bool) PurgeReport {
	t.Helper()
	report, err := Purge(context.Background(), f.database, f.drive.Client(), keepLast, cutoff, apply)
	if err != nil {
		t.Fatalf("Purge: %v", err)
	}
	return report
}

func TestPurgeKeepsHeadLastAndRecent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		oldUpTo  int
		keepLast int
		want     []int64
	}{
		{name: "conserva la actual", oldUpTo: 5, keepLast: 0, want: []int64{5}},
		{name: "conserva las últimas N", oldUpTo: 5, keepLast: 2, want: []int64{4, 5}},
		{name: "conserva las recientes", oldUpTo: 2, keepLast: 1, want: []int64{3, 4, 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.addVersions(t, 5)
			f.age(t, tt.oldUpTo)

			report := f.purge(t, tt.keepLast, true)
			if got := f.numbers(t); !slices.Equal(got, tt.want) {
				t.Fatalf("quedan %v, quiero %v", got, tt.want)
			}
			purged := 5 - len(tt.want)
			if report.Versions != purged || report.Files != 0 || report.Blobs != purged {
				t.Fatalf("informe = %+v", report)
			}
			if got := f.trashed(); got != purged {
				t.Fatalf("en la papelera de Drive hay %d, quiero %d", got, purged)
			}
			if r := f.check(t, f.database); !r.OK() || r.Orphans != 0 {
				t.Fatalf("Check tras purgar = %+v", r)
			}
		})
	}
}

func TestPurgeDryRunChangesNothing(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addVersions(t, 3)
	f.age(t, 3)

	simulated := f.purge(t, 0, false)
	if got := f.numbers(t); len(got) != 3 {
		t.Fatalf("la simulación borró versiones: quedan %v", got)
	}
	if simulated.Versions != 2 || simulated.Blobs != 2 || simulated.Bytes == 0 {
		t.Fatalf("simulación = %+v", simulated)
	}
	if f.trashed() != 0 {
		t.Fatal("la simulación mandó archivos a la papelera")
	}

	if applied := f.purge(t, 0, true); applied != simulated {
		t.Fatalf("la purga %+v no coincide con la simulación %+v", applied, simulated)
	}
}

// TestPurgeKeepsSharedContent borra la versión que otra restauró: su contenido
// sigue en uso y no va a la papelera.
func TestPurgeKeepsSharedContent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	f.addVersions(t, 2)
	restored, err := f.svc.Restore(ctx, f.actor, f.result.Asset.ID, 1, 2)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	f.age(t, 2)

	report := f.purge(t, 1, true)
	if got := f.numbers(t); !slices.Equal(got, []int64{3}) {
		t.Fatalf("quedan %v, quiero [3]", got)
	}
	if report.Blobs != 1 {
		t.Fatalf("debe quitar solo el contenido de v2: %+v", report)
	}
	if got := readVersion(t, f.svc, restored.Version.ID); !bytes.Equal(got, f.data) {
		t.Fatal("la versión restaurada perdió su contenido")
	}
	versions, err := f.svc.ListVersions(ctx, f.result.Asset.ID)
	if err != nil {
		t.Fatal(err)
	}
	if versions[0].RestoredFrom != nil {
		t.Fatalf("restored_from apunta a una versión purgada: %d", *versions[0].RestoredFrom)
	}
}

func TestPurgeRemovesOldDeletedFiles(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	if err := f.svc.Delete(ctx, f.actor, f.result.Asset.ID, 1); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// Recién borrado: se conserva.
	if report := f.purge(t, 0, true); report.Versions != 0 {
		t.Fatalf("Purge = %+v", report)
	}

	f.exec(t, `UPDATE assets SET deleted_at = ? WHERE id = ?`, longAgo.UnixMilli(), f.result.Asset.ID)
	report := f.purge(t, 10, true)
	if report.Files != 1 || report.Versions != 1 || report.Blobs != 1 || len(f.numbers(t)) != 0 {
		t.Fatalf("informe = %+v, quedan %v", report, f.numbers(t))
	}
	if f.trashed() != 1 {
		t.Fatal("el contenido debe ir a la papelera de Drive")
	}
}
