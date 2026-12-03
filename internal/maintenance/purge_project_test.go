package maintenance

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// deletedProject crea un proyecto con dos archivos, uno con el mismo contenido
// que a.blend del proyecto activo de la fixture y otro propio, y lo borra.
func (f *fixture) deletedProject(t *testing.T, name string) (vault.Project, []byte) {
	t.Helper()
	ctx := context.Background()
	p, err := f.svc.CreateProject(ctx, f.actor, name, "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := f.svc.CreateAsset(ctx, f.actor, vault.CreateAssetInput{ProjectID: p.ID, Path: "copia.blend", Content: f.upload(f.data), Comment: "Igual"}); err != nil {
		t.Fatalf("CreateAsset copia: %v", err)
	}
	own := bytes.Repeat([]byte("solo de este proyecto "), 1000)
	own = append(own, name...)
	if _, err := f.svc.CreateAsset(ctx, f.actor, vault.CreateAssetInput{ProjectID: p.ID, Path: "propio.blend", Content: f.upload(own), Comment: "Propio"}); err != nil {
		t.Fatalf("CreateAsset propio: %v", err)
	}
	if err := f.svc.DeleteProject(ctx, f.actor, p.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	return p, own
}

func (f *fixture) purgeProjects(t *testing.T, apply bool, ids ...int64) ProjectPurgeReport {
	t.Helper()
	report, err := PurgeProjects(context.Background(), f.database, f.drive.Client(), ids, apply, time.Now())
	if err != nil {
		t.Fatalf("PurgeProjects: %v", err)
	}
	return report
}

func (f *fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.database.ReadTx(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(query, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestPurgeProjectKeepsContentSharedWithActive: lo que el proyecto borrado comparte
// con uno activo se queda en Drive; solo se libera lo propio.
func TestPurgeProjectKeepsContentSharedWithActive(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addVersions(t, 3) // historial del activo: no se debe recortar
	p, own := f.deletedProject(t, "PROYECTO CISTERNA")
	// La copia subida de nuevo queda sin registrar (se usa la que ya había): no es de la purga.
	before := f.check(t, f.database).Orphans

	report := f.purgeProjects(t, true, p.ID)
	got := report.Projects[0]
	if got.Name != "PROYECTO CISTERNA" || got.Files != 2 || got.Versions != 2 || got.Blobs != 1 || got.Bytes != int64(len(own)) {
		t.Fatalf("informe = %+v", got)
	}
	if f.trashed() != 1 {
		t.Fatalf("en la papelera de Drive hay %d, quiero 1 (solo el propio)", f.trashed())
	}
	// El activo conserva todo su historial y su contenido.
	if n := f.numbers(t); len(n) != 3 {
		t.Fatalf("el proyecto activo perdió versiones: quedan %v", n)
	}
	if got := readVersion(t, f.svc, f.result.Version.ID); !bytes.Equal(got, f.data) {
		t.Fatal("el archivo del proyecto activo perdió su contenido")
	}
	if n := f.count(t, `SELECT COUNT(*) FROM versions v JOIN assets a ON a.id = v.asset_id WHERE a.project_id = ?`, p.ID); n != 0 {
		t.Fatalf("quedan %d versiones del proyecto vaciado", n)
	}
	// Quedan las filas de los archivos (actividad y eventos apuntan a ellas).
	if n := f.count(t, `SELECT COUNT(*) FROM assets WHERE project_id = ?`, p.ID); n != 2 {
		t.Fatalf("quedan %d archivos del proyecto, quiero 2 filas", n)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM activity WHERE project_id = ?`, p.ID); n == 0 {
		t.Fatal("se perdió la actividad del proyecto")
	}
	if r := f.check(t, f.database); !r.OK() || r.Orphans != before {
		t.Fatalf("Check tras vaciar = %+v (antes %d sin registrar)", r, before)
	}
	// Repetirlo no hace nada.
	again := f.purgeProjects(t, true, p.ID)
	if !again.Projects[0].AlreadyPurged || again.Blobs != 0 {
		t.Fatalf("segunda vez = %+v", again)
	}
}

func TestPurgeProjectRejectsActive(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()
	if _, err := FindDeletedProjects(ctx, f.database, []string{"Mina"}); err == nil || !strings.Contains(err.Error(), "no está borrado") {
		t.Fatalf("buscar un activo por nombre = %v", err)
	}
	if _, err := PurgeProjects(ctx, f.database, f.drive.Client(), []int64{f.project.ID}, true, time.Now()); err == nil || !strings.Contains(err.Error(), "no está borrado") {
		t.Fatalf("vaciar un activo = %v", err)
	}
	if n := f.numbers(t); len(n) != 1 || f.trashed() != 0 {
		t.Fatalf("se tocó el proyecto activo: %v, papelera %d", n, f.trashed())
	}
}

func TestFindDeletedProjects(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.deletedProject(t, "Prueba1")
	q, _ := f.deletedProject(t, "pRUEBA3")

	ids, err := FindDeletedProjects(ctx, f.database, []string{"Prueba1", strconv.FormatInt(q.ID, 10), "Prueba1"})
	if err != nil || len(ids) != 2 || ids[0] != p.ID || ids[1] != q.ID {
		t.Fatalf("ids = %v, %v", ids, err)
	}
	// El nombre tiene que ser exacto.
	if _, err := FindDeletedProjects(ctx, f.database, []string{"prueba1"}); err == nil || !strings.Contains(err.Error(), "exactamente") {
		t.Fatalf("nombre con otras mayúsculas = %v", err)
	}
}

func TestPurgeProjectDryRunMatchesReal(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	p, _ := f.deletedProject(t, "prueba 4")
	q, _ := f.deletedProject(t, "Prueba2")

	simulated := f.purgeProjects(t, false, p.ID, q.ID)
	if f.trashed() != 0 || f.count(t, `SELECT COUNT(*) FROM versions`) != 5 || f.count(t, `SELECT COUNT(*) FROM projects WHERE purged_at IS NOT NULL`) != 0 {
		t.Fatal("la simulación cambió algo")
	}
	if simulated.Blobs != 2 || simulated.Bytes == 0 {
		t.Fatalf("simulación = %+v", simulated)
	}
	applied := f.purgeProjects(t, true, p.ID, q.ID)
	if len(applied.Projects) != len(simulated.Projects) || applied.Blobs != simulated.Blobs || applied.Bytes != simulated.Bytes {
		t.Fatalf("real %+v no coincide con la simulación %+v", applied, simulated)
	}
	for i := range applied.Projects {
		if applied.Projects[i] != simulated.Projects[i] {
			t.Fatalf("proyecto %d: real %+v, simulado %+v", i, applied.Projects[i], simulated.Projects[i])
		}
	}
	if f.trashed() != 2 {
		t.Fatalf("papelera = %d, quiero 2", f.trashed())
	}
}

// TestPurgeProjectThenRecover: recuperar el proyecto o sus archivos después de
// vaciarlo da un mensaje claro, no un error interno.
func TestPurgeProjectThenRecover(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.deletedProject(t, "PROYECTO N° 2 CISTERNA-QUELLAVECO")
	var assetID int64
	if err := f.database.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT id FROM assets WHERE project_id = ? AND path = 'propio.blend'`, p.ID).Scan(&assetID)
	}); err != nil {
		t.Fatal(err)
	}
	f.purgeProjects(t, true, p.ID)

	wantPurged := func(what string, err error) {
		t.Helper()
		var re *rules.Error
		if !errors.As(err, &re) || re.Code != rules.CodeProjectPurged || !strings.Contains(re.Message, "no se puede recuperar") {
			t.Fatalf("%s = %v, quiero el aviso de proyecto vaciado", what, err)
		}
	}
	wantPurged("RestoreProject", f.svc.RestoreProject(ctx, f.actor, p.ID))
	_, err := f.svc.GetAsset(ctx, assetID)
	wantPurged("GetAsset", err)
	_, err = f.svc.ListVersions(ctx, assetID)
	wantPurged("ListVersions", err)

	got, err := f.svc.GetProject(ctx, p.ID)
	if err != nil || got.PurgedAt == nil || !got.Archived {
		t.Fatalf("GetProject = %+v, %v", got, err)
	}
	// El nombre queda libre para un proyecto nuevo.
	if _, err := f.svc.CreateProject(ctx, f.actor, p.Name, ""); err != nil {
		t.Fatalf("crear otro proyecto con el mismo nombre: %v", err)
	}
}

// TestPurgeIgnoresDeletedProjects: purge normal hace lo mismo que antes y no
// vacía un proyecto borrado por estar borrado.
func TestPurgeIgnoresDeletedProjects(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	p, _ := f.deletedProject(t, "Prueba1")
	f.exec(t, `UPDATE versions SET created_at = ?`, longAgo.UnixMilli())
	f.exec(t, `UPDATE projects SET deleted_at = ? WHERE id = ?`, longAgo.UnixMilli(), p.ID)

	report := f.purge(t, 0, true)
	if report.Versions != 0 || report.Blobs != 0 {
		t.Fatalf("purge normal tocó el proyecto borrado: %+v", report)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM versions v JOIN assets a ON a.id = v.asset_id WHERE a.project_id = ?`, p.ID); n != 2 {
		t.Fatalf("quedan %d versiones del borrado, quiero 2", n)
	}
}

// TestLinksIntoDeletedProject: una escena de un proyecto activo que enlaza un
// archivo del proyecto a vaciar se avisa; un enlace a una carpeta interna del
// mismo nombre no.
func TestLinksIntoDeletedProject(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.deletedProject(t, "PROYECTO CISTERNA")
	sha := f.result.Version.FileSHA256
	f.svc.WaitBackground() // el análisis automático del .blend de prueba
	f.exec(t, `DELETE FROM blend_refs WHERE file_sha256 = ?`, sha)
	f.exec(t, `INSERT INTO blend_scans (file_sha256, scanned_at) VALUES (?, 0) ON CONFLICT DO UPDATE SET error = ''`, sha)
	f.exec(t, `INSERT INTO blend_refs (file_sha256, idx, kind, raw_path) VALUES (?, 0, 'library', '//../PROYECTO CISTERNA/propio.blend'),
		(?, 1, 'image', '//PROYECTO CISTERNA/textura.png')`, sha, sha)

	links, pending, err := f.svc.LinksInto(ctx, []int64{p.ID})
	if err != nil || pending != 0 {
		t.Fatalf("LinksInto: %v, pendientes %d", err, pending)
	}
	if len(links) != 1 || links[0].To != "PROYECTO CISTERNA" || links[0].FromProject != "Mina" || !links[0].Found {
		t.Fatalf("enlaces = %+v", links)
	}
}
