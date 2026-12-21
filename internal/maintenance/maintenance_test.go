package maintenance

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"3d-vault/internal/auth"
	"3d-vault/internal/db"
	"3d-vault/internal/drive/drivetest"
	"3d-vault/internal/events"
	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// folder es la carpeta de 3D-Vault en el Drive falso.
const folder = "carpeta-3dvault"

type fixture struct {
	dir      string
	database *db.DB
	drive    *drivetest.Server
	svc      *vault.Service
	actor    rules.Actor
	project  vault.Project
	data     []byte
	result   vault.CommitResult
}

func openData(t *testing.T, dir string, fake *drivetest.Server) (*db.DB, *vault.Service) {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(dir, DatabaseFile))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	svc := vault.New(vault.Config{
		DB: database, Drive: fake.Client(), Folder: folder, Hub: events.NewHub(),
		MaxFileSize: 1 << 30, Argon: auth.Params{Memory: 1024, Time: 1, Threads: 1},
	})
	return database, svc
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	fake := drivetest.New()
	t.Cleanup(fake.Close)
	database, svc := openData(t, dir, fake)

	user, err := svc.CreateUser(ctx, 0, vault.NewUserInput{Username: "juan", DisplayName: "Juan", Password: "contraseña-larga"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	actor := rules.Actor{UserID: user.ID, CanAssign: true, ClientID: "pc-1", ClientName: "PC"}
	project, err := svc.CreateProject(ctx, actor, "Mina", "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	data := make([]byte, 3<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	f := &fixture{dir: dir, database: database, drive: fake, svc: svc, actor: actor, project: project, data: data}
	f.result, err = svc.CreateAsset(ctx, actor, vault.CreateAssetInput{ProjectID: project.ID, Path: "a.blend", Content: f.upload(data), Comment: "Primera"})
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	return f
}

// upload deja data en el Drive falso como lo haría un cliente.
func (f *fixture) upload(data []byte) vault.Content {
	sha := shaOf(data)
	id := f.drive.Put(folder, "subida", data, map[string]string{"sha256": sha})
	return vault.Content{SHA256: sha, Size: int64(len(data)), DriveFileID: id}
}

func shaOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (f *fixture) check(t *testing.T, database *db.DB) CheckReport {
	t.Helper()
	report, err := Check(context.Background(), database, f.drive.Client(), folder)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return report
}

func epoch(t *testing.T, database *db.DB) string {
	t.Helper()
	var value string
	if err := database.ReadTx(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, db.MetaServerEpoch).Scan(&value)
	}); err != nil {
		t.Fatal(err)
	}
	return value
}

// readVersion lee de Drive el contenido de una versión.
func readVersion(t *testing.T, svc *vault.Service, versionID int64) []byte {
	t.Helper()
	ctx := context.Background()
	file, err := svc.GetVersionFile(ctx, versionID)
	if err != nil {
		t.Fatalf("GetVersionFile: %v", err)
	}
	res, err := svc.OpenContent(ctx, file.Version.FileSHA256, "")
	if err != nil {
		t.Fatalf("OpenContent: %v", err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestBackupAndRestoreDrill es el simulacro de recuperación: restaurar la base en
// un entorno limpio, validar con Check contra Drive y seguir trabajando.
func TestBackupAndRestoreDrill(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	backupDir := t.TempDir()

	if err := Backup(ctx, f.database, backupDir); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	// Un cambio posterior a la copia no debe aparecer al restaurar.
	if _, err := f.svc.Lock(ctx, f.actor, f.result.Asset.ID, false); err != nil {
		t.Fatal(err)
	}

	restored := t.TempDir()
	if err := Restore(ctx, backupDir, restored, false, time.Now()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	database, svc := openData(t, restored, f.drive)

	if report := f.check(t, database); !report.OK() || report.Checked == 0 {
		t.Fatalf("Check tras restaurar = %+v", report)
	}
	if got := readVersion(t, svc, f.result.Version.ID); !bytes.Equal(got, f.data) {
		t.Fatal("el contenido restaurado no coincide")
	}
	asset, err := svc.GetAsset(ctx, f.result.Asset.ID)
	if err != nil {
		t.Fatalf("GetAsset: %v", err)
	}
	if asset.Lock != nil {
		t.Fatal("el bloqueo es posterior a la copia y no debería estar")
	}
	if epoch(t, database) == epoch(t, f.database) {
		t.Fatal("restaurar debe cambiar el epoch: los agentes tienen que volver a sincronizar")
	}

	// El sistema restaurado sigue funcionando.
	more := f.upload([]byte("una versión nueva tras restaurar"))
	if _, err := svc.CommitVersion(ctx, f.actor, vault.CommitInput{AssetID: asset.ID, BaseVersion: 1, Content: more, Comment: "Tras restaurar"}); err != nil {
		t.Fatalf("CommitVersion tras restaurar: %v", err)
	}
}

func TestRestoreRefusesToOverwrite(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	backupDir := t.TempDir()
	if err := Backup(ctx, f.database, backupDir); err != nil {
		t.Fatal(err)
	}

	target := t.TempDir()
	marker := []byte("base anterior")
	dst := filepath.Join(target, DatabaseFile)
	if err := os.WriteFile(dst, marker, 0o640); err != nil {
		t.Fatal(err)
	}

	if err := Restore(ctx, backupDir, target, false, time.Now()); !errors.Is(err, ErrDataExists) {
		t.Fatalf("Restore = %v, quiero ErrDataExists", err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, marker) {
		t.Fatal("no debe tocar la base existente")
	}

	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	if err := Restore(ctx, backupDir, target, true, now); err != nil {
		t.Fatalf("Restore con force: %v", err)
	}
	aside := dst + ".antes-de-restaurar-20261104-120000"
	if got, err := os.ReadFile(aside); err != nil || !bytes.Equal(got, marker) {
		t.Fatalf("la base anterior debe quedar apartada: %v", err)
	}
}

func TestRestoreWithoutBackupFails(t *testing.T) {
	t.Parallel()

	if err := Restore(context.Background(), t.TempDir(), t.TempDir(), false, time.Now()); err == nil {
		t.Fatal("quería un error")
	}
}

func TestCheckFindsDamage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	if report := f.check(t, f.database); !report.OK() || report.Orphans != 0 || report.Checked != 1 {
		t.Fatalf("Check inicial = %+v", report)
	}

	second, err := f.svc.CommitVersion(ctx, f.actor, vault.CommitInput{AssetID: f.result.Asset.ID, BaseVersion: 1, Content: f.upload([]byte("segunda")), Comment: "Otra"})
	if err != nil {
		t.Fatal(err)
	}
	idOf := func(sha string) string {
		var id string
		if err := f.database.ReadTx(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT drive_file_id FROM blobs WHERE sha256 = ?`, sha).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	corrupt, missing := f.result.Version.FileSHA256, second.Version.FileSHA256
	f.drive.Mu.Lock()
	f.drive.Files[idOf(corrupt)].SHA256Checksum = shaOf([]byte("otro"))
	delete(f.drive.Files, idOf(missing))
	f.drive.Mu.Unlock()
	f.drive.Put(folder, "suelto", []byte("subida sin confirmar"), nil)

	report := f.check(t, f.database)
	if report.OK() {
		t.Fatal("debería detectar el daño")
	}
	if len(report.Corrupt) != 1 || report.Corrupt[0] != corrupt {
		t.Errorf("Corrupt = %v", report.Corrupt)
	}
	if len(report.Missing) != 1 || report.Missing[0] != missing {
		t.Errorf("Missing = %v", report.Missing)
	}
	if report.Orphans != 1 {
		t.Errorf("Orphans = %d", report.Orphans)
	}
}

func TestLockDataDirIsExclusive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	lock, err := LockDataDir(dir)
	if err != nil {
		t.Fatalf("LockDataDir: %v", err)
	}
	if _, err := LockDataDir(dir); !errors.Is(err, ErrDataInUse) {
		t.Fatalf("segundo LockDataDir = %v, quiero ErrDataInUse", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := LockDataDir(dir)
	if err != nil {
		t.Fatalf("LockDataDir tras liberar: %v", err)
	}
	_ = again.Close()
}

// TestRecordedBackupIsRestorable es la copia automática: la función que llama el
// servidor cada día deja una copia que se restaura y verifica.
func TestRecordedBackupIsRestorable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	f := newFixture(t)
	backupDir := t.TempDir()
	statusPath := filepath.Join(f.dir, StatusFile)

	if _, err := RecordedBackup(ctx, f.database, backupDir, statusPath); err != nil {
		t.Fatalf("RecordedBackup: %v", err)
	}
	status, err := ReadBackupStatus(statusPath)
	if err != nil {
		t.Fatal(err)
	}
	if status.LastOK.IsZero() || status.Dir != backupDir || status.Failing() {
		t.Fatalf("estado = %+v", status)
	}

	restored := t.TempDir()
	if err := Restore(ctx, backupDir, restored, false, time.Now()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	database, svc := openData(t, restored, f.drive)
	if report := f.check(t, database); !report.OK() || report.Checked == 0 {
		t.Fatalf("Check = %+v", report)
	}
	if got := readVersion(t, svc, f.result.Version.ID); !bytes.Equal(got, f.data) {
		t.Fatal("el contenido restaurado no coincide")
	}
}

// Una copia que falla no estropea la anterior y queda registrada.
func TestFailedBackupKeepsPreviousCopy(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root escribe en carpetas de solo lectura")
	}

	ctx := context.Background()
	f := newFixture(t)
	backupDir := t.TempDir()
	statusPath := filepath.Join(f.dir, StatusFile)
	if _, err := RecordedBackup(ctx, f.database, backupDir, statusPath); err != nil {
		t.Fatal(err)
	}

	if _, err := f.svc.CreateAsset(ctx, f.actor, vault.CreateAssetInput{ProjectID: f.project.ID, Path: "b.blend", Content: f.upload([]byte("nueva")), Comment: "Nueva"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(backupDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(backupDir, 0o750) })
	if _, err := RecordedBackup(ctx, f.database, backupDir, statusPath); err == nil {
		t.Fatal("la copia debería fallar")
	}
	status, err := ReadBackupStatus(statusPath)
	if err != nil || !status.Failing() || status.LastError == "" || status.LastOK.IsZero() {
		t.Fatalf("estado = %+v, %v", status, err)
	}

	restored := t.TempDir()
	if err := Restore(ctx, backupDir, restored, false, time.Now()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	database, svc := openData(t, restored, f.drive)
	if report := f.check(t, database); !report.OK() {
		t.Fatalf("la copia anterior debe seguir sana: %+v", report)
	}
	snap, err := svc.GetSnapshot(ctx, f.project.ID)
	if err != nil || len(snap.Assets) != 1 {
		t.Fatalf("la copia debe ser la anterior: %+v, %v", snap.Assets, err)
	}
}

func TestNextBackup(t *testing.T) {
	t.Parallel()

	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip("sin zonas horarias:", err)
	}
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 3, day, hour, minute, 0, 0, madrid) }
	for _, tt := range []struct {
		now  time.Time
		hour int
		want time.Time
	}{
		{at(10, 2, 59), 3, at(10, 3, 0)},
		{at(10, 3, 0), 3, at(11, 3, 0)},
		{at(10, 23, 30), 3, at(11, 3, 0)},
		{at(10, 23, 30), 0, at(11, 0, 0)},
		{at(31, 12, 0), 23, at(31, 23, 0)},
		{at(28, 22, 0), 3, at(29, 3, 0)},
	} {
		if got := NextBackup(tt.now, tt.hour); !got.Equal(tt.want) {
			t.Errorf("NextBackup(%v, %d) = %v, quiero %v", tt.now, tt.hour, got, tt.want)
		}
	}
	// La noche del cambio de hora solo pasan 4 horas de 22:00 a 03:00.
	if got := NextBackup(at(28, 22, 0), 3).Sub(at(28, 22, 0)); got != 4*time.Hour {
		t.Errorf("con cambio de hora = %v, quiero 4h", got)
	}
}
