package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// Una nota en una carpeta con @ana: se ve en la carpeta, cuenta en el proyecto y
// a Ana le llega un aviso con su mención resaltada.
func TestWebNotesAndNotices(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	project := e.newProject()
	e.newAsset(project.ID, "Modelos/Camiones/cabina.blend")
	pid := strconv.FormatInt(project.ID, 10)

	juan := e.newBrowser()
	juan.login("juan")
	resp, body := juan.post("/projects/"+pid+"/notas", url.Values{"ruta": {"Modelos/Camiones"}, "body": {"@ana usa <b>escala</b> real\nGracias"}}, nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "ruta=Modelos%2FCamiones") {
		t.Fatalf("guardar nota = %d %s: %s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	resp, body = juan.get("/projects/" + pid + "/notas?ruta=Modelos/Camiones")
	wantPage(t, resp, body, http.StatusOK, "Notas de esta carpeta", `<span class="mention">@ana</span>`, "&lt;b&gt;escala&lt;/b&gt;", "<br>Gracias")
	resp, body = juan.post("/projects/"+pid+"/notas", url.Values{"ruta": {""}, "body": {"   "}}, nil)
	wantPage(t, resp, body, http.StatusUnprocessableEntity, "Escribe la nota.")

	// El proyecto muestra la fecha de la carpeta y cuántas notas tiene.
	resp, body = juan.get("/projects/" + pid)
	wantPage(t, resp, body, http.StatusOK, "1 nota", `data-label="Modificada:">hoy, `)

	ana := e.newBrowser()
	ana.login("ana")
	resp, body = ana.get("/projects/" + pid)
	wantPage(t, resp, body, http.StatusOK, `<span class="nav-count" aria-label="1 sin leer">1</span>`)
	resp, body = ana.get("/avisos")
	wantPage(t, resp, body, http.StatusOK, "<b>Juan</b> te mencionó en una nota de", `<span class="mention me">@ana</span>`, "Nuevo")
	// Al verlos, quedan leídos.
	resp, body = ana.get("/avisos")
	wantPage(t, resp, body, http.StatusOK)
	if strings.Contains(body, `class="nav-count"`) || strings.Contains(body, ">Nuevo<") {
		t.Fatal("los avisos siguen sin leer tras verlos")
	}

	// Sugerencias de @: solo cuentas activas, sin datos de más.
	resp, body = ana.get("/usuarios.json")
	var users []map[string]string
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &users) != nil || len(users) != 3 || users[0]["username"] == "" || strings.Contains(body, "hash") {
		t.Fatalf("usuarios.json = %d %s", resp.StatusCode, body)
	}

	// Ana no puede borrar la nota de Juan.
	noteID := strings.Split(strings.Split(e.mustGet(juan, "/projects/"+pid+"/notas?ruta=Modelos/Camiones"), `action="/notas/`)[1], "/")[0]
	resp, _ = ana.post("/notas/"+noteID+"/borrar", url.Values{}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Ana borra la nota de Juan = %d", resp.StatusCode)
	}
	resp, _ = juan.post("/notas/"+noteID+"/borrar", url.Values{}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Juan borra su nota = %d", resp.StatusCode)
	}
}

func (e *env) mustGet(b *browser, path string) string {
	e.t.Helper()
	resp, body := b.get(path)
	wantPage(e.t, resp, body, http.StatusOK)
	return body
}

// Solicitud completa desde la web: la jefa la pide libre, Ana la toma y la marca
// por revisar, la jefa la resuelve. El menú cuenta lo que espera a cada una.
func TestWebRequestFlow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	project := e.newProject()

	boss := e.newBrowser()
	boss.login("jefa")
	resp, body := boss.get("/solicitudes/nueva?proyecto=" + strconv.FormatInt(project.ID, 10))
	wantPage(t, resp, body, http.StatusOK, "Nueva solicitud", "Libre: que la tome quien pueda", "(@ana)")
	resp, body = boss.post("/solicitudes", url.Values{"title": {""}, "body": {"x"}}, nil)
	wantPage(t, resp, body, http.StatusUnprocessableEntity, "Escribe qué necesitas.")
	resp, body = boss.post("/solicitudes", url.Values{
		"title": {"Camión 793F"}, "body": {"Con tolva. @juan tiene las fotos."}, "project": {strconv.FormatInt(project.ID, 10)},
		"folder": {"Modelos/Camiones"}, "assignee": {"0"},
	}, nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/solicitudes/") {
		t.Fatalf("crear = %d: %s", resp.StatusCode, body)
	}
	href := resp.Header.Get("Location")
	resp, body = boss.get(href)
	wantPage(t, resp, body, http.StatusOK, "Camión 793F", "Abierta", "Libre", "Modelos/Camiones", `<span class="mention">@juan</span>`)

	ana := e.newBrowser()
	ana.login("ana")
	resp, body = ana.get("/solicitudes?ver=libres")
	wantPage(t, resp, body, http.StatusOK, "Camión 793F")
	resp, _ = ana.post(href+"/accion", url.Values{"accion": {"tomar"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("tomar = %d", resp.StatusCode)
	}
	resp, body = ana.get("/solicitudes?ver=mias")
	wantPage(t, resp, body, http.StatusOK, "Camión 793F", "<b>Tú</b>", `<span class="nav-count" aria-label="1 esperándote">1</span>`)
	resp, _ = ana.post(href+"/mensajes", url.Values{"body": {"¿Con cabina? @jefa"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("mensaje = %d", resp.StatusCode)
	}
	resp, _ = ana.post(href+"/accion", url.Values{"accion": {"terminar"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("terminar = %d", resp.StatusCode)
	}

	resp, body = boss.get(href)
	wantPage(t, resp, body, http.StatusOK, "Por revisar", "Ana la tomó.", "¿Con cabina?", "Marcar resuelta", "Devolver")
	resp, body = boss.get("/avisos")
	wantPage(t, resp, body, http.StatusOK, "la marcó como lista para revisar", "<b>Ana</b> te mencionó en la solicitud")
	resp, _ = boss.post(href+"/accion", url.Values{"accion": {"resolver"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("resolver = %d", resp.StatusCode)
	}
	resp, body = boss.get("/solicitudes?ver=resueltas")
	wantPage(t, resp, body, http.StatusOK, "Camión 793F", "Resuelta")
	resp, body = boss.get("/solicitudes")
	wantPage(t, resp, body, http.StatusOK, "No hay solicitudes aquí.")
	resp, body = boss.post(href+"/accion", url.Values{"accion": {"inventada"}}, nil)
	wantPage(t, resp, body, http.StatusUnprocessableEntity, "Acción no válida.")
}
