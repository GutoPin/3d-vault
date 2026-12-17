package desktop

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"3d-vault/internal/agent"
)

const origin = "http://127.0.0.1:4567"

func newHandler(t *testing.T) http.Handler {
	t.Helper()
	store, err := agent.OpenStore(t.Context(), filepath.Join(t.TempDir(), "agente.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return New(Options{Engine: agent.NewEngine(agent.Options{Store: store}), Origin: origin, Secret: "secreto"})
}

func do(h http.Handler, method, target string, mod func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(`{"Paused":true}`))
	r.Host = "127.0.0.1:4567"
	if mod != nil {
		mod(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Solo la ventana abierta por la app usa la API: ni otra web en el navegador ni
// un dominio que apunte a 127.0.0.1.
func TestOnlyTheWindowUsesTheAPI(t *testing.T) {
	h := newHandler(t)
	key := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: keyCookie, Value: "secreto"}) }

	cases := []struct {
		name   string
		method string
		target string
		mod    func(*http.Request)
		want   int
	}{
		{"sin secreto", "GET", "/api/state", nil, http.StatusForbidden},
		{"secreto equivocado", "GET", "/api/state", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: keyCookie, Value: "otro"}) }, http.StatusForbidden},
		{"con secreto", "GET", "/api/state", key, http.StatusOK},
		{"otro host (rebinding de DNS)", "GET", "/api/state", func(r *http.Request) { key(r); r.Host = "malo.example:4567" }, http.StatusMisdirectedRequest},
		{"POST desde otra web", "POST", "/api/pause", func(r *http.Request) { key(r); r.Header.Set("Origin", "https://malo.example") }, http.StatusForbidden},
		{"POST desde la ventana", "POST", "/api/pause", func(r *http.Request) { key(r); r.Header.Set("Origin", origin) }, http.StatusOK},
		{"página sin secreto", "GET", "/", nil, http.StatusForbidden},
		{"enlace con secreto equivocado", "GET", "/?k=otro", nil, http.StatusForbidden},
		{"página con la cookie", "GET", "/", key, http.StatusOK},
	}
	for _, c := range cases {
		if got := do(h, c.method, c.target, c.mod).Code; got != c.want {
			t.Errorf("%s: código %d, quiero %d", c.name, got, c.want)
		}
	}

	w := do(h, "GET", "/?k=secreto", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("entrar con el enlace: %d %q", w.Code, w.Header().Get("Location"))
	}
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Value != "secreto" || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v", c)
	}
}

// La ventana solo llega a las solicitudes del servidor, no al resto de la API.
func TestServerPaths(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/requests": true, "/api/requests/12": true, "/api/requests?ver=libres": true, "/api/people": true, "/api/me": true,
		"/api/tokens": false, "/api/requests/12/../../tokens": false, "/api/requests?ver=todas": false, "/api/me/": false,
	} {
		if serverPaths.MatchString(path) != want {
			t.Errorf("%s: permitido = %v", path, !want)
		}
	}
}
