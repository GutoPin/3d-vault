package server

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

// Marcar varios: los libres van a la papelera, el bloqueado por otro no; luego
// se recuperan juntos.
func TestBulkDeleteAndRestore(t *testing.T) {
	e := newEnv(t)
	project := e.newProject()
	a := e.newAsset(project.ID, "a.blend").Asset.ID
	b := e.newAsset(project.ID, "b.blend").Asset.ID
	locked := e.newAsset(project.ID, "c.blend").Asset.ID
	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: "/api/assets/" + strconv.FormatInt(locked, 10) + "/lock", token: e.juanToken, clientID: "pc-1"}), http.StatusOK)
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	base := "/projects/" + id(project.ID)

	ana := e.newBrowser()
	ana.login("ana")
	resp, body := ana.get(base + "/download.zip?ids=" + id(a) + "&ids=" + id(b))
	wantPage(t, resp, body, http.StatusOK, "a.blend", "b.blend")
	if resp.Header.Get("Content-Type") != "application/zip" || len(body) == 0 {
		t.Fatalf("zip: %v", resp.Header)
	}

	resp, _ = ana.post(base+"/archivos/borrar", url.Values{"ids": {id(a), id(b), id(locked)}}, nil)
	wantStatus(t, resp, http.StatusSeeOther)
	resp, body = ana.get(base)
	wantPage(t, resp, body, http.StatusOK, "2 archivos a la papelera. No se pudo con 1: c.blend (")

	resp, _ = ana.post(base+"/papelera/recuperar", url.Values{"ids": {id(a), id(b)}}, nil)
	wantStatus(t, resp, http.StatusSeeOther)
	resp, body = ana.get(base + "/papelera")
	wantPage(t, resp, body, http.StatusOK, "2 archivos recuperados.", "La papelera está vacía.")
}
