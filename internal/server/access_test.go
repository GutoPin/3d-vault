package server

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"3d-vault/internal/vault"
)

// Una carpeta privada de Ana no se le filtra a Juan por ningún lado, hasta que
// se la comparte; como visor la ve pero no la cambia, como editor sí.
func TestPrivateFolders(t *testing.T) {
	e := newEnv(t)
	team := e.newProject()
	priv, err := e.svc.CreatePrivateProject(e.ctx, e.ana.Actor(), "Borradores", "")
	if err != nil {
		t.Fatal(err)
	}
	m := e.upload(e.anaToken, randomBytes(t, 4<<10))
	resp := e.do(apiCall{method: http.MethodPost, path: "/api/assets", token: e.anaToken, clientID: "pc-ana", body: map[string]any{
		"project_id": priv.ID, "path": "viejo/secreto.blend", "sha256": m.SHA256, "size_bytes": m.Size, "drive_file_id": m.DriveFileID, "comment": "Lo viejo",
	}})
	wantStatus(t, resp, http.StatusCreated)
	file := decode[vault.CommitResult](t, resp)

	juan := e.newBrowser()
	juan.login("juan")
	p, a, v := priv.ID, file.Asset.ID, file.Version.ID
	for _, path := range []string{
		fmt.Sprintf("/projects/%d", p), fmt.Sprintf("/projects/%d/download.zip", p), fmt.Sprintf("/projects/%d/papelera", p),
		fmt.Sprintf("/projects/%d/notas", p), fmt.Sprintf("/assets/%d", a), fmt.Sprintf("/assets/%d/with-links.zip", a),
		fmt.Sprintf("/versions/%d/download", v), fmt.Sprintf("/versions/%d/thumb", v), fmt.Sprintf("/activity?project=%d", p),
	} {
		resp, _ := juan.get(path)
		wantStatus(t, resp, http.StatusNotFound)
	}
	for _, call := range []apiCall{
		{method: http.MethodGet, path: fmt.Sprintf("/api/projects/%d/snapshot", p)},
		{method: http.MethodGet, path: fmt.Sprintf("/api/projects/%d/events", p)},
		{method: http.MethodGet, path: fmt.Sprintf("/api/assets/%d/versions", a)},
		{method: http.MethodGet, path: fmt.Sprintf("/api/versions/%d/download", v)},
		{method: http.MethodPost, path: fmt.Sprintf("/api/assets/%d/lock", a), clientID: "pc-juan"},
	} {
		call.token = e.juanToken
		wantStatus(t, e.do(call), http.StatusNotFound)
	}
	// Ni en las listas: menú, inicio, API de proyectos, búsqueda y actividad.
	for _, path := range []string{"/", "/search?q=secreto", "/activity", "/api/search?q=secreto"} {
		_, body := juan.get(path)
		if strings.Contains(body, "Borradores") || strings.Contains(body, "viejo/secreto") {
			t.Fatalf("%s muestra la carpeta privada", path)
		}
	}
	list := decode[struct{ Projects []vault.Project }](t, e.do(apiCall{method: http.MethodGet, path: "/api/projects", token: e.juanToken}))
	if len(list.Projects) != 1 || list.Projects[0].ID != team.ID {
		t.Fatalf("Juan ve %+v", list.Projects)
	}

	// Compartida como visor: la ve y la baja, pero no la cambia.
	ana := e.newBrowser()
	ana.login("ana")
	resp, _ = ana.post(fmt.Sprintf("/projects/%d/compartir", p), url.Values{"user": {fmt.Sprint(e.juan.ID)}, "rol": {"visor"}}, nil)
	wantStatus(t, resp, http.StatusSeeOther)
	resp, body := juan.get(fmt.Sprintf("/projects/%d", p))
	wantPage(t, resp, body, http.StatusOK, "compartida contigo como <strong>Visor</strong>")
	_, body = juan.get("/")
	if !strings.Contains(body, "Compartidas conmigo") {
		t.Fatal("el menú no muestra Compartidas conmigo")
	}
	wantStatus(t, e.do(apiCall{method: http.MethodGet, path: fmt.Sprintf("/api/versions/%d/download", v), token: e.juanToken}), http.StatusOK)
	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: fmt.Sprintf("/api/assets/%d/lock", a), token: e.juanToken, clientID: "pc-juan"}), http.StatusForbidden)
	// Juan no puede compartirla con otro.
	resp, _ = juan.post(fmt.Sprintf("/projects/%d/compartir", p), url.Values{"user": {fmt.Sprint(e.admin.ID)}, "rol": {"editor"}}, nil)
	wantStatus(t, resp, http.StatusForbidden)

	// Como editor, bloquea.
	if err := e.svc.ShareProject(e.ctx, e.ana.Actor(), p, e.juan.ID, vault.AccessEditor); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: fmt.Sprintf("/api/assets/%d/lock", a), token: e.juanToken, clientID: "pc-juan"}), http.StatusOK)

	// El admin la ve, en «Privadas de otros».
	jefa := e.newBrowser()
	jefa.login("jefa")
	resp, body = jefa.get(fmt.Sprintf("/projects/%d", p))
	wantPage(t, resp, body, http.StatusOK, "Privadas de otros", "De Ana")
}

// El flujo de eventos sin lista de proyectos no trae los de carpetas privadas ajenas.
func TestStreamHidesPrivate(t *testing.T) {
	e := newEnv(t)
	team := e.newProject()
	priv, err := e.svc.CreatePrivateProject(e.ctx, e.juan.Actor(), "Lo mío", "")
	if err != nil {
		t.Fatal(err)
	}
	stream, stop := e.openStream("?projects=", nil) // como Ana
	defer stop()
	if hello := nextEvent(t, stream); hello.name != "hello" {
		t.Fatalf("saludo = %+v", hello)
	}
	e.newAsset(priv.ID, "privado.blend")
	e.newAsset(team.ID, "del-equipo.blend")
	if ev := nextEvent(t, stream); !strings.Contains(ev.data, "del-equipo.blend") {
		t.Fatalf("llegó %+v", ev)
	}
}

// Una escena del equipo que enlaza algo de una carpeta privada no delata a quien
// no la ve qué hay ahí: ni en la ficha, ni en los enlaces, ni en el render.
func TestLinksIntoPrivate(t *testing.T) {
	e := newEnv(t)
	team := e.newProject()
	priv, err := e.svc.CreatePrivateProject(e.ctx, e.ana.Actor(), "Privado", "")
	if err != nil {
		t.Fatal(err)
	}
	m := e.upload(e.anaToken, randomBytes(t, 4<<10))
	resp := e.do(apiCall{method: http.MethodPost, path: "/api/assets", token: e.anaToken, clientID: "pc-ana", body: map[string]any{
		"project_id": priv.ID, "path": "secreto.png", "sha256": m.SHA256, "size_bytes": m.Size, "drive_file_id": m.DriveFileID, "comment": "Lo mío",
	}})
	wantStatus(t, resp, http.StatusCreated)
	secret := decode[vault.CommitResult](t, resp)
	scene := e.newAsset(team.ID, "escena.blend")
	err = e.db.WriteTx(e.ctx, func(tx *sql.Tx) error {
		sha := scene.Version.FileSHA256
		if _, err := tx.Exec(`DELETE FROM blend_refs WHERE file_sha256 = ?`, sha); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO blend_scans(file_sha256, scanned_at, error) VALUES (?, 1, '')`, sha); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO blend_refs(file_sha256, idx, kind, raw_path) VALUES (?, 0, 'image', '//../Privado/secreto.png')`, sha)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	juan := e.newBrowser()
	juan.login("juan")
	for _, path := range []string{fmt.Sprintf("/assets/%d", scene.Asset.ID), fmt.Sprintf("/projects/%d", team.ID)} {
		resp, body := juan.get(path)
		wantStatus(t, resp, http.StatusOK)
		if strings.Contains(body, fmt.Sprintf("/assets/%d\"", secret.Asset.ID)) {
			t.Errorf("%s delata la carpeta privada", path)
		}
	}
	for _, path := range []string{fmt.Sprintf("/api/assets/%d/links", scene.Asset.ID), fmt.Sprintf("/api/assets/%d/render", scene.Asset.ID)} {
		resp := e.do(apiCall{method: http.MethodGet, path: path, token: e.juanToken})
		wantStatus(t, resp, http.StatusOK)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(body), `"status":"ok"`) || strings.Contains(string(body), `"name":"Privado/`) || strings.Contains(string(body), `"matches"`) {
			t.Errorf("%s delata la carpeta privada: %s", path, body)
		}
	}
	// Ana sí la ve: el enlace está bien.
	resp = e.do(apiCall{method: http.MethodGet, path: fmt.Sprintf("/api/assets/%d/render", scene.Asset.ID), token: e.anaToken})
	wantStatus(t, resp, http.StatusOK)
	if plan := decode[vault.RenderPlan](t, resp); len(plan.Files) != 2 {
		t.Errorf("Ana: plan = %+v", plan)
	}

	// Corregir horas en una carpeta que no ve es como si no existiera.
	if err := e.svc.AddAdjustment(e.ctx, e.juan.Actor(), e.juan.ID, priv.ID, time.Now().Format(time.DateOnly), 60, "Prueba"); err == nil {
		t.Error("Juan corrigió horas en una carpeta privada ajena")
	}
}
