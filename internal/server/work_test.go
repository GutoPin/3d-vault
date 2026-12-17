package server

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

// Mi trabajo: cada uno ve y corrige sus horas; solo el admin mira las de otro.
func TestWorkPage(t *testing.T) {
	e := newEnv(t)
	project := e.newProject()
	ana := e.newBrowser()
	ana.login("ana")
	resp, body := ana.get("/mi-trabajo")
	wantPage(t, resp, body, http.StatusOK, "Mi trabajo", "Sin horas esta semana")

	resp, body = ana.post("/mi-trabajo/ajustes", url.Values{"dia": {"2026-12-14"}, "project": {strconv.FormatInt(project.ID, 10)}, "horas": {"1,5"}, "nota": {"Reunión"}, "semana": {"2026-12-14"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("corrección = %d: %s", resp.StatusCode, body)
	}
	resp, body = ana.get(resp.Header.Get("Location"))
	wantPage(t, resp, body, http.StatusOK, "Reunión", "+1,5 h", "Mina Norte")

	resp, body = ana.post("/mi-trabajo/ajustes", url.Values{"dia": {"2026-12-14"}, "project": {strconv.FormatInt(project.ID, 10)}, "horas": {"1"}, "nota": {"x"}, "persona": {strconv.FormatInt(e.juan.ID, 10)}}, nil)
	wantPage(t, resp, body, http.StatusForbidden)
	resp, body = ana.get("/mi-trabajo?persona=" + strconv.FormatInt(e.juan.ID, 10))
	wantPage(t, resp, body, http.StatusForbidden)

	jefa := e.newBrowser()
	jefa.login("jefa")
	resp, body = jefa.get("/mi-trabajo?semana=2026-12-14&persona=" + strconv.FormatInt(e.ana.ID, 10))
	wantPage(t, resp, body, http.StatusOK, "Trabajo de Ana", "Reunión")
}
