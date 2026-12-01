package server

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// La reunión del 2026-11-30 pidió saber qué baja cada uno y desde qué equipo.
func TestDownloadsAreMappedByDevice(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	project := e.newProject()
	created := e.newAsset(project.ID, "modelos/camion.blend")
	path := fmt.Sprintf("/api/versions/%d/download", created.Version.ID)

	get := func(header http.Header) {
		t.Helper()
		if header == nil {
			header = http.Header{}
		}
		header.Set("X-Client-Name", url.QueryEscape("PC de Juan"))
		resp := e.do(apiCall{method: http.MethodGet, path: path, token: e.juanToken, clientID: "pc-juan", header: header})
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	get(nil)
	get(http.Header{"Range": {"bytes=100-"}}) // continuación: la misma descarga

	// Desde la web, cada navegador es un equipo aparte, recordado con una cookie.
	ana := e.newBrowser()
	ana.login("ana")
	web := fmt.Sprintf("/versions/%d/download", created.Version.ID)
	req, _ := http.NewRequestWithContext(e.ctx, http.MethodGet, e.server.URL+web, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36")
	for range 2 {
		ana.send(req.Clone(e.ctx))
	}

	admin := e.newBrowser()
	admin.login("jefa")
	resp, body := admin.get("/admin/devices")
	wantPage(t, resp, body, http.StatusOK, "PC de Juan", "Navegador Chrome en Windows", "modelos/camion.blend v1")
	if n := strings.Count(body, "modelos/camion.blend v1"); n != 3 {
		t.Fatalf("debe haber 3 descargas (1 de Juan y 2 de Ana), hay %d:\n%s", n, body)
	}
	if strings.Count(body, "Navegador Chrome en Windows</a>") != 1 {
		t.Fatalf("las dos descargas de Ana son del mismo navegador:\n%s", body)
	}

	resp, body = admin.post("/admin/devices", url.Values{"client_id": {"pc-juan"}, "kind": {"personal"}}, nil)
	wantPage(t, resp, body, http.StatusSeeOther)
	resp, body = admin.get("/admin/devices?equipo=pc-juan")
	wantPage(t, resp, body, http.StatusOK, "Descargas en PC de Juan", `<span class="pill warn">Personal</span>`)

	// Solo un admin ve y marca equipos.
	resp, body = ana.post("/admin/devices", url.Values{"client_id": {"pc-juan"}, "kind": {"empresa"}}, nil)
	wantPage(t, resp, body, http.StatusForbidden)
	resp, body = admin.post("/admin/devices", url.Values{"client_id": {"pc-juan"}, "kind": {"otro"}}, nil)
	wantPage(t, resp, body, http.StatusUnprocessableEntity, "no es válido")
}

// Cada acción de la web dice qué pasó, una sola vez.
func TestActionsShowFeedbackOnce(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	project := e.newProject()
	created := e.newAsset(project.ID, "a.blend")
	juan := e.newBrowser()
	juan.login("juan")
	asset := fmt.Sprintf("/assets/%d", created.Asset.ID)

	resp, body := juan.post(asset+"/lock", url.Values{}, nil)
	wantPage(t, resp, body, http.StatusSeeOther)
	resp, body = juan.get(asset)
	wantPage(t, resp, body, http.StatusOK, `<div class="toast ok" role="status">`, "Bloqueado: solo tú puedes subir este archivo.")
	resp, body = juan.get(asset)
	wantPage(t, resp, body, http.StatusOK)
	if strings.Contains(body, "Bloqueado: solo tú") {
		t.Fatal("el aviso debe mostrarse una sola vez")
	}
}
