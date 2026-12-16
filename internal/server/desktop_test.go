package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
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

	// La app se actualiza sola con su token: /api/version dice qué versión hay y
	// /api/desktop la entrega.
	sum := sha256.Sum256([]byte("MZ programa"))
	want := hex.EncodeToString(sum[:])
	wantStatus(t, e.do(apiCall{method: http.MethodGet, path: "/api/desktop"}), http.StatusUnauthorized)
	ua := http.Header{"User-Agent": {"3D-Vault Desktop/viejo"}}
	resp = e.do(apiCall{method: http.MethodGet, path: "/api/version", token: e.anaToken, clientID: "pc-ana", header: ua})
	var v map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || v["desktop"] != want {
		t.Fatalf("versión: %v %v", v, err)
	}
	resp = e.do(apiCall{method: http.MethodGet, path: "/api/desktop", token: e.anaToken, clientID: "pc-ana"})
	wantStatus(t, resp, http.StatusOK)
	raw, _ := io.ReadAll(resp.Body)
	if string(raw) != "MZ programa" || resp.Header.Get("X-Desktop-Version") != want {
		t.Fatalf("descarga con token: %q %q", raw, resp.Header.Get("X-Desktop-Version"))
	}
	ana := e.newBrowser()
	ana.login("ana")
	r, page := ana.get("/account")
	wantPage(t, r, page, http.StatusOK, "App de escritorio", "Desactualizado", `href="/descargar"`)
	resp = e.do(apiCall{method: http.MethodGet, path: "/api/version", token: e.anaToken, clientID: "pc-ana",
		header: http.Header{"User-Agent": {"3D-Vault Desktop/" + want}}})
	resp.Body.Close()
	r, page = ana.get("/account")
	wantPage(t, r, page, http.StatusOK, "App de escritorio", "Al día")

	without := newEnv(t).newBrowser()
	without.login("juan")
	if resp, _ := without.get("/descargar"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("sin app en el servidor: %d", resp.StatusCode)
	}
	if _, page := without.get("/sync"); strings.Contains(page, `href="/descargar"`) {
		t.Fatal("ofrece una app que no hay")
	}
}
