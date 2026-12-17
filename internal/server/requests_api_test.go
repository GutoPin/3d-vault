package server

import (
	"net/http"
	"strconv"
	"testing"

	"3d-vault/internal/vault"
)

// La app de escritorio maneja solicitudes y avisos por la API: un modelador no
// crea solicitudes, marca su avance, y quien tiene un bloqueo recibe el aviso de
// que otro necesita el archivo.
func TestRequestsAndNoticesAPI(t *testing.T) {
	e := newEnv(t)
	project := e.newProject()
	asset := e.newAsset(project.ID, "modelos/pala.blend")
	adminToken := e.newToken(e.admin.ID)

	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: "/api/requests", token: e.anaToken, body: map[string]any{"title": "Pala", "body": "x"}}), http.StatusForbidden)
	resp := e.do(apiCall{method: http.MethodPost, path: "/api/requests", token: adminToken, body: map[string]any{
		"title": "Pala", "body": "Pala hidráulica", "project_id": project.ID, "assignee_id": e.ana.ID, "estimate": "12", "due": "2030-01-31",
	}})
	wantStatus(t, resp, http.StatusCreated)
	req := decode[vault.Request](t, resp)
	if req.EstimateMinutes != 720 || req.DueAt.IsZero() || req.Status != vault.RequestWorking {
		t.Fatalf("creada: %+v", req)
	}
	path := "/api/requests/" + strconv.FormatInt(req.ID, 10)
	resp = e.do(apiCall{method: http.MethodPost, path: path, token: e.anaToken, body: map[string]any{"action": "avance", "progress": 40}})
	wantStatus(t, resp, http.StatusOK)
	if got := decode[vault.Request](t, resp); got.Progress != 40 {
		t.Fatalf("avance: %+v", got)
	}
	mine := decode[[]vault.Request](t, e.do(apiCall{method: http.MethodGet, path: "/api/requests?ver=mias", token: e.anaToken}))
	if len(mine) != 1 || mine[0].ID != req.ID {
		t.Fatalf("mías: %+v", mine)
	}

	// Juan tiene bloqueado el archivo; Ana se lo pide.
	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: "/api/assets/" + strconv.FormatInt(asset.Asset.ID, 10) + "/lock", token: e.juanToken, clientID: "pc-1"}), http.StatusOK)
	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: "/api/assets/" + strconv.FormatInt(asset.Asset.ID, 10) + "/request-unlock", token: e.anaToken, clientID: "pc-2"}), http.StatusNoContent)
	notices := decode[[]noticeView](t, e.do(apiCall{method: http.MethodGet, path: "/api/notices", token: e.juanToken}))
	if len(notices) != 1 || notices[0].Kind != "liberar" || notices[0].AssetID != asset.Asset.ID || notices[0].Seen {
		t.Fatalf("avisos de Juan: %+v", notices)
	}
	wantStatus(t, e.do(apiCall{method: http.MethodPost, path: "/api/notices/seen", token: e.juanToken}), http.StatusNoContent)
	if n, _ := e.svc.UnseenNotices(e.ctx, e.juan.ID); n != 0 {
		t.Fatalf("sin leer: %d", n)
	}
}
