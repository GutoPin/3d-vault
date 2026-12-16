package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// FileVersion es la versión de un programa: el SHA-256 de su archivo. El servidor
// calcula la misma de la app que entrega.
func FileVersion(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FetchUpdate baja a dest la app de escritorio del servidor si es distinta de
// current. Devuelve false sin error si no hay nada nuevo o aún no hay sesión. Lo
// bajado se comprueba contra la versión anunciada: dest nunca queda a medias.
func (e *Engine) FetchUpdate(ctx context.Context, current, dest string) (bool, error) {
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil || !cfg.Connected() {
		return false, err
	}
	c := e.newClient(cfg)
	latest, err := c.DesktopVersion(ctx)
	if err != nil || latest == "" || latest == current {
		return false, err
	}

	tmp := dest + ".parcial"
	f, err := os.Create(tmp)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)
	h := sha256.New()
	served, err := c.DownloadDesktop(ctx, io.MultiWriter(f, h))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != latest || served != latest {
		// El servidor se actualizó entre las dos peticiones: se reintenta la próxima vez.
		return false, fmt.Errorf("la app bajada (%.12s) no es la anunciada (%.12s)", got, latest)
	}
	return true, os.Rename(tmp, dest)
}

// WhenIdle ejecuta fn solo si no hay una sincronización ni una acción en curso, y
// no deja empezar una nueva mientras fn corre. Devuelve si la ejecutó.
func (e *Engine) WhenIdle(fn func()) bool {
	if !e.syncMu.TryLock() {
		return false
	}
	defer e.syncMu.Unlock()
	e.mu.Lock()
	busy := len(e.busy) + len(e.busyPaths)
	e.mu.Unlock()
	if busy > 0 {
		return false
	}
	fn()
	return true
}
