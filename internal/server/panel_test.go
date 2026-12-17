package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPanel(t *testing.T) {
	e := newEnv(t)
	project := e.newProject()
	e.newAsset(project.ID, "modelos/pala.blend")

	ana := e.newBrowser()
	ana.login("ana")
	resp, body := ana.get("/panel")
	wantPage(t, resp, body, http.StatusForbidden)

	jefa := e.newBrowser()
	jefa.login("jefa")
	resp, body = jefa.get("/panel")
	wantPage(t, resp, body, http.StatusOK, "Horas del equipo", "Mina Norte", "Sin solicitudes", "modelos/pala.blend", "Ver como tabla", "<svg", `value="09:00"`)

	resp, _ = jefa.post("/panel/jornada", url.Values{"dias": {"1", "2", "3", "4", "5", "6"}, "entrada": {"08:30"}, "salida": {"17:30"}}, nil)
	wantStatus(t, resp, http.StatusSeeOther)
	wd, err := e.svc.GetWorkday(e.ctx)
	if err != nil || !wd.Days[6] || wd.Days[0] || wd.Start != 510 || wd.End != 1050 {
		t.Fatalf("jornada: %+v %v", wd, err)
	}
	resp, body = ana.post("/panel/jornada", url.Values{"entrada": {"08:00"}, "salida": {"09:00"}}, nil)
	wantPage(t, resp, body, http.StatusForbidden)
}

func TestProjectStatus(t *testing.T) {
	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	due := start.AddDate(0, 0, 10)
	for _, tt := range []struct {
		now            time.Time
		progress, late int
		want           projectStatus
	}{
		{start.AddDate(0, 0, 5), 50, 0, statusOnTime},
		{start.AddDate(0, 0, 5), 30, 0, statusAtRisk}, // 50 % del tiempo, 30 % hecho
		{start.AddDate(0, 0, 5), 60, 1, statusAtRisk},
		{start.AddDate(0, 0, 11), 90, 0, statusLate},
		{start.AddDate(0, 0, 11), 100, 0, statusOnTime},
	} {
		if got := statusOf(start, due, tt.progress, tt.late, tt.now); got != tt.want {
			t.Errorf("%v %d%% %d atrasadas: %s, quiero %s", tt.now, tt.progress, tt.late, got.Label, tt.want.Label)
		}
	}
	if got := statusOf(start, time.Time{}, 0, 0, start); got != statusNoDue {
		t.Errorf("sin fecha: %s", got.Label)
	}
}

// Reportes: el admin ve a todos y baja el CSV; los demás, solo lo suyo.
func TestReports(t *testing.T) {
	e := newEnv(t)
	project := e.newProject()
	e.newAsset(project.ID, "modelos/pala.blend")

	jefa := e.newBrowser()
	jefa.login("jefa")
	resp, body := jefa.get("/reportes?periodo=mes")
	wantPage(t, resp, body, http.StatusOK, "Todo el equipo", "Juan", "Ana", "Mina Norte")
	resp, body = jefa.get("/reportes?periodo=semana&formato=csv&por=proyecto")
	wantPage(t, resp, body, http.StatusOK, "Proyecto,Horas", "Mina Norte,0.0,0.0,1,")
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}

	ana := e.newBrowser()
	ana.login("ana")
	resp, body = ana.get("/reportes")
	wantPage(t, resp, body, http.StatusOK, "Solo lo tuyo", "<td>Ana</td>", "Nada registrado en este periodo")
	if strings.Contains(body, "<td>Juan</td>") {
		t.Fatalf("Ana ve datos de otros:\n%s", body)
	}
}

func TestPlanProject(t *testing.T) {
	e := newEnv(t)
	project := e.newProject()
	path := "/projects/" + strconv.FormatInt(project.ID, 10)
	form := url.Values{"description": {"Flota completa"}, "estimate": {"120"}, "due": {"2030-03-31"}}

	ana := e.newBrowser()
	ana.login("ana")
	resp, body := ana.post(path+"/plan", form, nil)
	wantPage(t, resp, body, http.StatusForbidden)

	jefa := e.newBrowser()
	jefa.login("jefa")
	resp, body = jefa.post(path+"/plan", form, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("plan = %d: %s", resp.StatusCode, body)
	}
	resp, body = jefa.get(path)
	wantPage(t, resp, body, http.StatusOK, "Estimado: 120 h", "Entrega: 31 mar 2030", "Flota completa")
}
