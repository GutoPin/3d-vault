package agent

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"3d-vault/internal/client"
	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("abrir el archivo: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("leer el archivo: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileView es un archivo tal como lo muestra el panel.
type FileView struct {
	AssetID      int64
	ProjectID    int64
	ProjectName  string
	Path         string
	LocalPath    string
	LocalVersion int64
	HeadVersion  int64
	SizeBytes    int64
	Status       string
	// UpdatedAt y UploadedBy son de la última versión en el servidor.
	UpdatedAt  time.Time
	UploadedBy string
	Lock       *rules.Lock
	// LockedHere: bloqueado por este usuario en esta PC.
	LockedHere bool
	// LockedElsewhere: bloqueado por este usuario en otra PC.
	LockedElsewhere bool
	Busy            bool
	// ReadOnly: el proyecto se lo compartieron como visor.
	ReadOnly bool
}

// Files devuelve los archivos conocidos de los proyectos elegidos.
func (e *Engine) Files(ctx context.Context) ([]FileView, error) {
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := e.store.Projects(ctx)
	if err != nil {
		return nil, err
	}

	views := []FileView{}
	for _, p := range projects {
		if !p.Selected {
			continue
		}
		e.mu.Lock()
		snap, hasSnapshot := e.snapshots[p.ID]
		e.mu.Unlock()

		records, err := e.store.Files(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		byID := make(map[int64]FileRecord, len(records))
		for _, rec := range records {
			byID[rec.AssetID] = rec
		}

		dir, err := projectDir(cfg, p.Name)
		if err != nil {
			continue
		}
		excluded, err := e.store.Excluded(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		outside := outsideOf(excluded)
		seen := make(map[int64]bool)
		if hasSnapshot {
			for _, asset := range snap.Assets {
				seen[asset.ID] = true
				if _, here := byID[asset.ID]; !here && outside(asset.Path) {
					continue // se queda en el servidor
				}
				views = append(views, e.viewOf(cfg, p, dir, asset, byID))
			}
		}
		// Sin conexión todavía no hay estado del servidor, pero el trabajo local se
		// sigue mostrando.
		for _, rec := range records {
			if seen[rec.AssetID] {
				continue
			}
			views = append(views, FileView{
				AssetID: rec.AssetID, ProjectID: p.ID, ProjectName: p.Name, Path: rec.Path,
				LocalPath: filepath.Join(dir, filepath.FromSlash(rec.Path)), LocalVersion: rec.Version,
				HeadVersion: rec.Version, SizeBytes: rec.Size, Status: rec.Status, Busy: e.isBusy(rec.AssetID),
			})
		}
	}
	slices.SortFunc(views, func(a, b FileView) int {
		if c := strings.Compare(a.ProjectName, b.ProjectName); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path))
	})
	for i := range views {
		views[i].ReadOnly = e.readOnly(views[i].ProjectID)
	}
	return views, nil
}

func (e *Engine) viewOf(cfg Config, p Project, dir string, asset vault.Asset, records map[int64]FileRecord) FileView {
	view := FileView{
		AssetID:     asset.ID,
		ProjectID:   p.ID,
		ProjectName: p.Name,
		Path:        asset.Path,
		LocalPath:   filepath.Join(dir, filepath.FromSlash(asset.Path)),
		HeadVersion: asset.HeadVersion,
		SizeBytes:   asset.SizeBytes,
		UpdatedAt:   asset.UpdatedAt,
		UploadedBy:  asset.UploadedBy,
		Lock:        asset.Lock,
		Busy:        e.isBusy(asset.ID),
	}
	if rec, ok := records[asset.ID]; ok {
		view.LocalVersion = rec.Version
		view.Status = rec.Status
	}
	if asset.Lock != nil && asset.Lock.UserID == cfg.UserID {
		view.LockedHere = asset.Lock.ClientID == cfg.ClientID
		view.LockedElsewhere = !view.LockedHere
	}
	return view
}

// NewFiles devuelve los archivos locales que el servidor no conoce.
func (e *Engine) NewFiles() []NewFile {
	e.mu.Lock()
	defer e.mu.Unlock()
	all := []NewFile{}
	for _, files := range e.newFiles {
		all = append(all, files...)
	}
	slices.SortFunc(all, func(a, b NewFile) int {
		if c := strings.Compare(a.ProjectName, b.ProjectName); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	return all
}

// CurrentStatus devuelve el resumen para el panel y el ícono.
func (e *Engine) CurrentStatus(ctx context.Context) Status {
	cfg, err := e.store.LoadConfig(ctx)
	status := Status{}
	e.mu.Lock()
	status.Online = e.online
	status.CurrentFile = e.current
	status.UploadFile = e.uploading
	status.UploadIndex, status.UploadCount = e.uploadIndex, e.uploadCount
	if status.CurrentFile == "" {
		status.CurrentFile = e.uploading
	}
	status.LastSync = e.lastSync
	status.Errors = slices.Clone(e.syncErrors)
	status.Activity = slices.Clone(e.activity)
	busy := len(e.busy) + len(e.busyPaths)
	e.mu.Unlock()
	status.DoneBytes = e.doneBytes.Load()
	status.TotalBytes = e.totalBytes.Load()

	pending := 0
	if files, err := e.Files(ctx); err == nil {
		for _, f := range files {
			if f.Status == StatusChanged || f.Status == StatusMissing {
				pending++
			}
		}
	}
	pending += len(e.NewFiles())
	if conflicts, err := e.store.Conflicts(ctx); err == nil {
		pending += len(conflicts)
	}

	switch {
	case err != nil:
		status.State, status.Message = StateError, err.Error()
	case !cfg.Ready():
		status.State, status.Message = StateSetup, "Falta configurar esta PC."
	case cfg.Paused:
		status.State, status.Message = StatePaused, "Sincronización en pausa."
	case len(status.Errors) > 0:
		status.State, status.Message = StateError, "Hay problemas para sincronizar."
	case busy > 0:
		status.State, status.Message = StateTransfer, "Subiendo archivos."
	case status.CurrentFile != "":
		status.State, status.Message = StateTransfer, "Bajando archivos."
	case pending > 0:
		status.State, status.Message = StatePending, "Tienes cambios sin subir: revísalos en Cambios."
	default:
		status.State, status.Message = StateOK, "Todo sincronizado."
	}
	return status
}

// clientFor devuelve el cliente de la cuenta conectada.
func (e *Engine) clientFor(ctx context.Context) (Config, *client.Client, error) {
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil {
		return Config{}, nil, err
	}
	if !cfg.Ready() {
		return Config{}, nil, errors.New("esta PC aún no está configurada")
	}
	return cfg, e.newClient(cfg), nil
}

// Client devuelve el cliente de la cuenta conectada.
func (e *Engine) Client(ctx context.Context) (*client.Client, error) {
	_, c, err := e.clientFor(ctx)
	return c, err
}

// LockResult es el resultado de bloquear.
type LockResult struct {
	// Warning es un aviso para el usuario, si hay algo que debe tener presente.
	Warning string
}

// recentUpdate es cuánto tiempo se considera que Blender puede tener abierta una
// versión anterior de un archivo que se acaba de actualizar.
const recentUpdate = 8 * time.Hour

// Lock bloquea un archivo y sincroniza para dejarlo editable en su última versión.
func (e *Engine) Lock(ctx context.Context, assetID int64, takeover bool) (LockResult, error) {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return LockResult{}, err
	}
	if _, err := c.Lock(ctx, assetID, takeover); err != nil {
		return LockResult{}, err
	}
	if err := e.SyncNow(ctx); err != nil {
		e.log.WarnContext(ctx, "fallo al sincronizar tras bloquear")
	}

	var result LockResult
	rec, found, err := e.store.File(ctx, assetID)
	if err != nil {
		return result, err
	}
	// Blender no nota que el archivo cambió: guardar desde una sesión abierta antes
	// de la última actualización perdería esa versión.
	if found && e.now().Sub(rec.UpdatedAt) < recentUpdate {
		result.Warning = "Este archivo se actualizó hace poco. Si ya lo tenías abierto en Blender, usa Archivo → Revertir antes de editar."
	}
	return result, nil
}

// Unlock libera un bloqueo propio y vuelve a dejar el archivo en solo lectura.
func (e *Engine) Unlock(ctx context.Context, assetID int64) error {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return err
	}
	if err := c.Unlock(ctx, assetID); err != nil {
		return err
	}
	if err := e.SyncNow(ctx); err != nil {
		e.log.WarnContext(ctx, "fallo al sincronizar tras liberar")
	}
	return nil
}

func (e *Engine) claim(assetID int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy[assetID] {
		return false
	}
	e.busy[assetID] = true
	return true
}

func (e *Engine) release(assetID int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.busy, assetID)
}

// ErrBusy indica que el archivo ya se está transfiriendo.
var ErrBusy = errors.New("este archivo ya se está transfiriendo")

// Upload sube los cambios de un archivo como una versión nueva. Parte de la versión
// que esta PC tenía: si otro subió entretanto, el servidor lo rechaza en lugar de
// reemplazar su trabajo.
func (e *Engine) Upload(ctx context.Context, assetID int64, comment string, release bool) (vault.CommitResult, error) {
	if _, err := rules.CheckComment(comment); err != nil {
		return vault.CommitResult{}, err
	}
	if !e.claim(assetID) {
		return vault.CommitResult{}, ErrBusy
	}
	defer e.release(assetID)

	cfg, c, err := e.clientFor(ctx)
	if err != nil {
		return vault.CommitResult{}, err
	}
	rec, found, err := e.store.File(ctx, assetID)
	if err != nil {
		return vault.CommitResult{}, err
	}
	if !found {
		return vault.CommitResult{}, errors.New("este archivo no está en esta PC")
	}
	dir, target, err := e.pathsOf(ctx, cfg, rec)
	if err != nil {
		return vault.CommitResult{}, err
	}
	_ = dir
	defer e.markUploading(rec.Path)()

	// Se mira antes de leer: si cambia durante la subida, la fecha ya no coincidirá
	// y el archivo volverá a marcarse como pendiente.
	info, err := os.Stat(target)
	if err != nil {
		return vault.CommitResult{}, fmt.Errorf("consultar el archivo: %w", err)
	}
	scan, err := client.ScanFile(target)
	if err != nil {
		return vault.CommitResult{}, err
	}
	e.totalBytes.Add(scan.Size)
	defer e.finishTransfer(scan.Size)
	if scan, _, err = c.Upload(ctx, target, rec.Path, scan, func(n int64) { e.doneBytes.Add(n) }); err != nil {
		return vault.CommitResult{}, err
	}
	result, err := c.CommitVersion(ctx, client.CommitInput{
		AssetID:     assetID,
		BaseVersion: rec.Version,
		Content:     scan,
		Comment:     comment,
		ReleaseLock: release,
	})
	if err != nil {
		return vault.CommitResult{}, err
	}

	sha := scan.SHA256
	rec.Version, rec.VersionID = result.Asset.HeadVersion, result.Asset.HeadVersionID
	rec.SHA256, rec.Size = sha, scan.Size
	rec.SeenSize, rec.SeenMTime, rec.LocalSHA = info.Size(), info.ModTime().UnixNano(), sha
	rec.Status, rec.UpdatedAt = StatusSynced, e.now()
	if err := e.store.PutFile(ctx, rec); err != nil {
		return vault.CommitResult{}, err
	}
	if result.NoChanges {
		e.note(ctx, "%s: no hay cambios que subir", rec.Path)
	} else {
		e.note(ctx, "%s subido como v%d", rec.Path, result.Version.Number)
	}
	e.Wake()
	return result, nil
}

// UploadBatch anota qué archivo de la tanda se sube (index de count); 0 y 0 la
// dan por terminada. Solo sirve para mostrar el avance en el panel.
func (e *Engine) UploadBatch(index, count int) {
	e.mu.Lock()
	e.uploadIndex, e.uploadCount = index, count
	e.mu.Unlock()
}

// markUploading anota el archivo que se sube y devuelve con qué limpiarlo.
func (e *Engine) markUploading(path string) func() {
	e.mu.Lock()
	e.uploading = path
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		if e.uploading == path {
			e.uploading = ""
		}
		e.mu.Unlock()
	}
}

// finishTransfer deja el progreso limpio tras una subida, aunque falle.
func (e *Engine) finishTransfer(size int64) {
	e.totalBytes.Add(-size)
	if e.totalBytes.Load() <= 0 {
		e.totalBytes.Store(0)
		e.doneBytes.Store(0)
	}
}

func (e *Engine) pathsOf(ctx context.Context, cfg Config, rec FileRecord) (dir, target string, err error) {
	name, err := e.projectName(ctx, rec.ProjectID)
	if err != nil {
		return "", "", err
	}
	dir, err = projectDir(cfg, name)
	if err != nil {
		return "", "", err
	}
	target, err = localPath(dir, rec.Path)
	return dir, target, err
}

func (e *Engine) projectName(ctx context.Context, id int64) (string, error) {
	projects, err := e.store.Projects(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range projects {
		if p.ID == id {
			return p.Name, nil
		}
	}
	return "", errors.New("proyecto desconocido")
}

// AddNew sube un archivo nuevo de la carpeta del proyecto.
func (e *Engine) AddNew(ctx context.Context, projectID int64, relPath, comment string) (vault.CommitResult, error) {
	if _, err := rules.CheckComment(comment); err != nil {
		return vault.CommitResult{}, err
	}
	path, err := rules.NormalizePath(relPath)
	if err != nil {
		return vault.CommitResult{}, err
	}
	cfg, c, err := e.clientFor(ctx)
	if err != nil {
		return vault.CommitResult{}, err
	}
	name, err := e.projectName(ctx, projectID)
	if err != nil {
		return vault.CommitResult{}, err
	}
	dir, err := projectDir(cfg, name)
	if err != nil {
		return vault.CommitResult{}, err
	}
	// La ruta llega del formulario del panel: solo se aceptan archivos de la carpeta.
	target, err := localPath(dir, relPath)
	if err != nil {
		return vault.CommitResult{}, err
	}

	e.mu.Lock()
	if e.busyPaths[path.Key] {
		e.mu.Unlock()
		return vault.CommitResult{}, ErrBusy
	}
	e.busyPaths[path.Key] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.busyPaths, path.Key)
		e.mu.Unlock()
	}()
	defer e.markUploading(path.Clean)()

	info, err := os.Stat(target)
	if err != nil {
		return vault.CommitResult{}, fmt.Errorf("consultar el archivo: %w", err)
	}
	scan, err := client.ScanFile(target)
	if err != nil {
		return vault.CommitResult{}, err
	}
	e.totalBytes.Add(scan.Size)
	defer e.finishTransfer(scan.Size)
	if scan, _, err = c.Upload(ctx, target, path.Clean, scan, func(n int64) { e.doneBytes.Add(n) }); err != nil {
		return vault.CommitResult{}, err
	}
	result, err := c.CreateAsset(ctx, projectID, path.Clean, scan, comment)
	if err != nil {
		return vault.CommitResult{}, err
	}

	rec := e.recordFor(Project{ID: projectID}, result.Asset)
	rec.SeenSize, rec.SeenMTime, rec.LocalSHA = info.Size(), info.ModTime().UnixNano(), scan.SHA256
	if err := e.store.PutFile(ctx, rec); err != nil {
		return vault.CommitResult{}, err
	}
	e.note(ctx, "%s agregado", path.Clean)
	if err := e.SyncNow(ctx); err != nil {
		e.log.WarnContext(ctx, "fallo al sincronizar tras agregar")
	}
	return result, nil
}

// RecoverMissing vuelve a descargar un archivo que falta en la carpeta.
func (e *Engine) RecoverMissing(ctx context.Context, assetID int64) error {
	rec, found, err := e.store.File(ctx, assetID)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("este archivo no está en esta PC")
	}
	// Sin registro, el archivo se trata como nuevo en esta PC y se descarga. Si
	// mientras tanto reapareció con otro contenido, se aparta en lugar de pisarlo.
	if err := e.store.DeleteFile(ctx, rec.AssetID); err != nil {
		return err
	}
	return e.SyncNow(ctx)
}

// DeleteOnServer borra en el servidor un archivo que falta en la carpeta. Solo se
// hace a petición del usuario: un borrado local nunca se propaga solo.
func (e *Engine) DeleteOnServer(ctx context.Context, assetID int64) error {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return err
	}
	rec, found, err := e.store.File(ctx, assetID)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("este archivo no está en esta PC")
	}
	if err := c.Delete(ctx, assetID, rec.Version); err != nil {
		return err
	}
	e.note(ctx, "%s borrado en el servidor", rec.Path)
	return e.SyncNow(ctx)
}

// MoveOnServer registra en el servidor un renombrado hecho en el Explorador, y así
// el archivo conserva su historial en lugar de empezar uno nuevo.
func (e *Engine) MoveOnServer(ctx context.Context, assetID int64, newPath string) error {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return err
	}
	rec, found, err := e.store.File(ctx, assetID)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("este archivo no está en esta PC")
	}
	asset, err := c.Move(ctx, assetID, rec.Version, newPath)
	if err != nil {
		return err
	}
	// La ruta local ya es la nueva: se anota para que sincronizar no intente moverlo.
	oldPath := rec.Path
	rec.Path, rec.Status = asset.Path, StatusSynced
	rec.SeenSize, rec.SeenMTime, rec.LocalSHA = 0, 0, ""
	if err := e.store.PutFile(ctx, rec); err != nil {
		return err
	}
	e.note(ctx, "%s renombrado a %s en el servidor", oldPath, asset.Path)
	return e.SyncNow(ctx)
}

// Versions devuelve el historial de un archivo, la más nueva primero.
func (e *Engine) Versions(ctx context.Context, assetID int64) ([]vault.Version, error) {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return nil, err
	}
	return c.Versions(ctx, assetID)
}

// localFile devuelve lo que esta PC sabe de un archivo y dónde está.
func (e *Engine) localFile(ctx context.Context, assetID int64) (Config, *client.Client, FileRecord, string, string, error) {
	cfg, c, err := e.clientFor(ctx)
	if err != nil {
		return cfg, nil, FileRecord{}, "", "", err
	}
	rec, found, err := e.store.File(ctx, assetID)
	if err == nil && !found {
		err = errors.New("este archivo no está en esta PC")
	}
	if err != nil {
		return cfg, nil, rec, "", "", err
	}
	dir, target, err := e.pathsOf(ctx, cfg, rec)
	return cfg, c, rec, dir, target, err
}

// SaveVersion baja una versión anterior junto al archivo, como «nombre (v3).ext».
// No toca el archivo sincronizado ni pisa otra copia. Devuelve el nombre de la copia.
func (e *Engine) SaveVersion(ctx context.Context, assetID, number int64) (string, error) {
	_, c, rec, dir, target, err := e.localFile(ctx, assetID)
	if err != nil {
		return "", err
	}
	versions, err := c.Versions(ctx, assetID)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(versions, func(v vault.Version) bool { return v.Number == number })
	if i < 0 {
		return "", errors.New("esa versión ya no existe")
	}
	v := versions[i]

	label := fmt.Sprintf("%s (v%d)", rec.Path, number)
	e.mu.Lock()
	e.current = label
	e.mu.Unlock()
	e.totalBytes.Add(v.SizeBytes)
	defer func() {
		e.finishTransfer(v.SizeBytes)
		e.mu.Lock()
		if e.current == label {
			e.current = ""
		}
		e.mu.Unlock()
	}()
	// shortcut: en Linux la limpieza de temporales de una sincronización a la vez
	// podría borrar este; en Windows un archivo abierto no se borra.
	tmp, err := c.Download(ctx, v, filepath.Join(dir, tmpDirName), func(n int64) { e.doneBytes.Add(n) })
	if err != nil {
		return "", err
	}
	ext := filepath.Ext(target)
	stem := strings.TrimSuffix(target, ext)
	dest := fmt.Sprintf("%s (v%d)%s", stem, number, ext)
	for n := 2; ; n++ {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			break
		}
		dest = fmt.Sprintf("%s (v%d) %d%s", stem, number, n, ext)
	}
	if err := e.renameRetry(ctx, tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("guardar la copia: %w", err)
	}
	e.note(ctx, "Copia de la v%d de %s guardada como %s", number, rec.Path, filepath.Base(dest))
	return filepath.Base(dest), nil
}

// Restore vuelve a una versión anterior: crea una versión nueva con su contenido.
// Como al subir, bloquea el archivo si hace falta y lo libera al terminar.
func (e *Engine) Restore(ctx context.Context, assetID, number int64) error {
	cfg, c, rec, _, _, err := e.localFile(ctx, assetID)
	if err != nil {
		return err
	}
	if rec.Status == StatusChanged {
		return errors.New("tienes cambios sin subir en este archivo: súbelos antes de volver a otra versión")
	}
	e.mu.Lock()
	snap := e.snapshots[rec.ProjectID]
	e.mu.Unlock()
	i := slices.IndexFunc(snap.Assets, func(a vault.Asset) bool { return a.ID == assetID })
	lockedHere := i >= 0 && e.mineHere(cfg, snap.Assets[i].Lock)
	if !lockedHere {
		if _, err := c.Lock(ctx, assetID, false); err != nil {
			return err
		}
	}
	result, err := c.Restore(ctx, assetID, number, rec.Version)
	if !lockedHere {
		if uerr := c.Unlock(ctx, assetID); uerr != nil {
			e.log.WarnContext(ctx, "no se pudo liberar tras restaurar", slog.Any("error", uerr))
		}
	}
	if err != nil {
		return err
	}
	e.note(ctx, "%s: se volvió a la v%d (ahora es la v%d)", rec.Path, number, result.Version.Number)
	return e.SyncNow(ctx)
}

// FindLocal busca un archivo por su ruta en el disco. Lo usa la API local, que es
// por donde hablará el complemento de Blender.
func (e *Engine) FindLocal(ctx context.Context, path string) (FileView, bool, error) {
	files, err := e.Files(ctx)
	if err != nil {
		return FileView{}, false, err
	}
	want := filepath.Clean(path)
	for _, f := range files {
		if strings.EqualFold(filepath.Clean(f.LocalPath), want) {
			return f, true, nil
		}
	}
	return FileView{}, false, nil
}

// SetRoot cambia la carpeta raíz moviendo su contenido.
func (e *Engine) SetRoot(ctx context.Context, root string) error {
	root = strings.TrimSpace(root)
	if root == "" || !filepath.IsAbs(root) {
		return errors.New("indica una ruta completa, por ejemplo D:\\3D-Vault")
	}
	root = filepath.Clean(root)

	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil {
		return err
	}
	if cfg.Root == root {
		return nil
	}
	if cfg.Root != "" {
		e.mu.Lock()
		transferring := len(e.busy)+len(e.busyPaths) > 0
		e.mu.Unlock()
		if transferring {
			return errors.New("espera a que terminen las subidas para cambiar la carpeta")
		}
		if entries, err := os.ReadDir(cfg.Root); err == nil && len(entries) == 0 {
			// Aún vacía (recién creada al entrar): no hay nada que mover, sirve en cualquier disco.
			if err := os.Remove(cfg.Root); err != nil {
				return fmt.Errorf("quitar la carpeta vacía: %w", err)
			}
			if err := e.store.ForgetFiles(ctx); err != nil {
				return err
			}
		} else if err == nil {
			if _, err := os.Stat(root); err == nil {
				return errors.New("esa carpeta ya existe: elige una que no exista, y el contenido se moverá allí")
			}
			if err := os.MkdirAll(filepath.Dir(root), 0o750); err != nil {
				return fmt.Errorf("crear la carpeta: %w", err)
			}
			if err := os.Rename(cfg.Root, root); err != nil {
				slog.Warn("mover la carpeta de 3D-Vault", "de", cfg.Root, "a", root, "error", err)
				return fmt.Errorf("no se pudo mover la carpeta allí; si es otro disco, cierra 3D-Vault, mueve «%s» a mano a %s y vuelve a elegirla", cfg.Root, root)
			}
		} else if err := e.store.ForgetFiles(ctx); err != nil {
			// La carpeta anterior ya no está: sus registros harían que todo pareciera
			// borrado en esta PC.
			return err
		}
	}
	// Solo se comprueba que se pueda crear: la carpeta aparece al bajar el primer
	// proyecto (o al abrirla). Así no queda una carpeta vacía por solo entrar.
	if err := os.MkdirAll(filepath.Dir(root), 0o750); err != nil {
		return fmt.Errorf("crear la carpeta: %w", err)
	}
	cfg.Root = root
	if err := e.store.SaveConfig(ctx, cfg); err != nil {
		return err
	}
	e.mu.Lock()
	e.watchedDirs = make(map[string]bool)
	e.mu.Unlock()
	e.Reconnect()
	e.Wake()
	return nil
}

// SetProjectSelection guarda los proyectos elegidos.
func (e *Engine) SetProjectSelection(ctx context.Context, selected []int64) error {
	projects, err := e.store.Projects(ctx)
	if err != nil {
		return err
	}
	for _, p := range projects {
		if err := e.store.SetSelected(ctx, p.ID, slices.Contains(selected, p.ID)); err != nil {
			return err
		}
	}
	e.Reconnect()
	e.Wake()
	return nil
}

// Config devuelve la configuración guardada en esta PC.
func (e *Engine) Config(ctx context.Context) (Config, error) { return e.store.LoadConfig(ctx) }

// Projects devuelve los proyectos conocidos, sin consultar el servidor.
func (e *Engine) Projects(ctx context.Context) ([]Project, error) {
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := e.store.Projects(ctx)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	remote := e.remote
	e.mu.Unlock()
	for i := range projects {
		p := &projects[i]
		p.Dir, _ = projectDir(cfg, p.Name)
		p.Badge = badge(remote[p.ID], cfg.UserID)
		p.ReadOnly = remote[p.ID].Access == vault.AccessViewer
		if p.Excluded, err = e.store.Excluded(ctx, p.ID); err != nil {
			return nil, err
		}
		records, err := e.store.Files(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		for _, rec := range records {
			if rec.Status != StatusMissing {
				p.LocalBytes += rec.Size
			}
		}
	}
	return projects, nil
}

// SetExcluded guarda las carpetas de un proyecto que esta PC no sincroniza. La
// próxima pasada libera las que ya estaban aquí, salvo el trabajo sin subir.
func (e *Engine) SetExcluded(ctx context.Context, projectID int64, folders []string) error {
	clean := make([]string, 0, len(folders))
	for _, f := range folders {
		parsed, err := rules.NormalizePath(f)
		if err != nil {
			return err
		}
		clean = append(clean, parsed.Clean)
	}
	if err := e.store.SetExcluded(ctx, projectID, clean); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// CreateProject crea un proyecto en 3D-Vault y lo elige en esta PC.
func (e *Engine) CreateProject(ctx context.Context, name string) (Project, error) {
	cfg, c, err := e.clientFor(ctx)
	if err != nil {
		return Project{}, err
	}
	if _, err := projectDir(cfg, strings.TrimSpace(name)); err != nil {
		return Project{}, errors.New("El nombre no puede tener «/» ni caracteres que Windows no acepta en una carpeta.")
	}
	created, err := c.CreateProject(ctx, name, "")
	if err != nil {
		return Project{}, err
	}
	if _, err := e.RefreshProjects(ctx); err != nil {
		return Project{}, err
	}
	if err := e.store.SetSelected(ctx, created.ID, true); err != nil {
		return Project{}, err
	}
	e.Reconnect()
	e.Wake()
	return Project{ID: created.ID, Name: created.Name, Selected: true}, nil
}

// Conflicts devuelve las copias apartadas que el usuario aún no revisó.
func (e *Engine) Conflicts(ctx context.Context) ([]Conflict, error) { return e.store.Conflicts(ctx) }

// DismissConflict quita el aviso de una copia apartada. La copia no se toca.
func (e *Engine) DismissConflict(ctx context.Context, id int64) error {
	return e.store.DismissConflict(ctx, id)
}

// BackgroundFlag es el argumento con el que el inicio de sesión arranca la app:
// sincroniza sin abrir la ventana.
const BackgroundFlag = "-segundo-plano"

// BlenderCode genera el código de conexión del complemento de Blender. Lleva un
// token propio («Blender · PC», revocable en Mi cuenta) y la identidad de esta
// app: lo que bloquea la app cuenta como bloqueado por esta PC también en Blender.
func (e *Engine) BlenderCode(ctx context.Context) (string, error) {
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil {
		return "", err
	}
	if !cfg.Connected() {
		return "", errors.New("esta PC no está conectada")
	}
	token, err := e.newClient(cfg).CreateToken(ctx, "Blender · "+cfg.ClientName)
	if err != nil {
		e.forgetSessionIf(ctx, err)
		return "", err
	}
	raw, err := json.Marshal(map[string]string{"s": cfg.Server, "t": token, "c": cfg.ClientID, "n": cfg.ClientName})
	if err != nil {
		return "", err
	}
	return "3DV1:" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// MoveNewFile lleva un archivo nuevo, todavía sin subir, a la misma ruta dentro
// de otro proyecto de esta PC. Es para lo que se guardó donde no se puede subir,
// como una carpeta compartida como visor. Devuelve el nombre del proyecto destino.
func (e *Engine) MoveNewFile(ctx context.Context, fromID int64, path string, toID int64) (string, error) {
	var file *NewFile
	for _, n := range e.NewFiles() {
		if n.ProjectID == fromID && n.Path == path && n.RenamedFrom == nil {
			file = &n
			break
		}
	}
	if file == nil {
		return "", errors.New("ese archivo ya no está entre los cambios; actualiza la lista")
	}
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil {
		return "", err
	}
	projects, err := e.store.Projects(ctx)
	if err != nil {
		return "", err
	}
	var to *Project
	for i := range projects {
		if projects[i].ID == toID && projects[i].Selected {
			to = &projects[i]
		}
	}
	if to == nil || toID == fromID {
		return "", errors.New("elige otro proyecto de esta PC")
	}
	if e.readOnly(toID) {
		return "", fmt.Errorf("«%s» también es de solo lectura para ti", to.Name)
	}
	parsed, err := rules.NormalizePath(path)
	if err != nil {
		return "", err
	}
	fromDir, err := projectDir(cfg, file.ProjectName)
	if err != nil {
		return "", err
	}
	toDir, err := projectDir(cfg, to.Name)
	if err != nil {
		return "", err
	}
	src := filepath.Join(fromDir, filepath.FromSlash(parsed.Clean))
	dst := filepath.Join(toDir, filepath.FromSlash(parsed.Clean))
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("ya hay un %s en «%s»; cámbiale el nombre primero", filepath.Base(dst), to.Name)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return "", fmt.Errorf("crear la carpeta: %w", err)
	}
	if err := os.Rename(src, dst); err != nil {
		return "", fmt.Errorf("no se pudo mover: %w", err)
	}
	e.mu.Lock()
	kept := e.newFiles[fromID][:0:0]
	for _, n := range e.newFiles[fromID] {
		if n.Path != path {
			kept = append(kept, n)
		}
	}
	e.newFiles[fromID] = kept
	e.mu.Unlock()
	e.note(ctx, "%s movido de %s a %s", parsed.Clean, file.ProjectName, to.Name)
	e.Wake()
	return to.Name, nil
}
