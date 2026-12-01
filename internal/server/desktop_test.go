package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// La app de escritorio solo se baja con sesión, y Mi repositorio 3D la ofrece solo si
// el servidor la tiene.
func TestDesktopAppDownload(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "3D-Vault.exe")
	if err := os.WriteFile(exe, []byte("MZ programa"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *Config) { c.DesktopApp = exe })

	anon := e.newBrowser()
	if resp, _ := anon.get("/descargar"); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/login") {
		t.Fatalf("sin sesión: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	b := e.newBrowser()
	b.login("juan")
	resp, body := b.get("/descargar")
	if resp.StatusCode != http.StatusOK || body != "MZ programa" || !strings.Contains(resp.Header.Get("Content-Disposition"), `filename="3D-Vault.exe"`) {
		t.Fatalf("con sesión: %d %q %q", resp.StatusCode, body, resp.Header.Get("Content-Disposition"))
	}
	if _, page := b.get("/sync"); !strings.Contains(page, `href="/descargar"`) {
		t.Fatal("Mi repositorio 3D no ofrece la app")
	}

	without := newEnv(t).newBrowser()
	without.login("juan")
	if resp, _ := without.get("/descargar"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("sin app en el servidor: %d", resp.StatusCode)
	}
	if _, page := without.get("/sync"); strings.Contains(page, `href="/descargar"`) {
		t.Fatal("ofrece una app que no hay")
	}
}
