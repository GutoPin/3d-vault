package agent

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"3d-vault/internal/vault"
)

type toasts struct {
	mu   sync.Mutex
	list []string
}

func (t *toasts) Notify(title, message string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.list = append(t.list, title+": "+message)
}

func (t *toasts) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.list)
}

// Cada aviso nuevo sale una sola vez en Windows, también tras reiniciar la app.
func TestNoticesToastOnce(t *testing.T) {
	s := newServer(t)
	ctx := t.Context()
	ana := newPC(t, s, "ana")
	shown := &toasts{}
	ana.e.notifier = shown

	assign := func(title string) {
		t.Helper()
		if _, err := s.svc.CreateRequest(ctx, s.admin.Actor(), vault.NewRequestInput{Title: title, Body: "Para la entrega.", ProjectID: s.project.ID, AssigneeID: s.ana.ID}); err != nil {
			t.Fatal(err)
		}
	}
	assign("Ruedas nuevas")
	ana.e.checkNotices(ctx)
	ana.e.checkNotices(ctx)
	if shown.count() != 1 || len(ana.e.Notices()) != 1 {
		t.Fatalf("avisos mostrados = %v, en la lista %d", shown.list, len(ana.e.Notices()))
	}

	// Otra vez la app, con el mismo estado guardado: lo ya mostrado no se repite.
	restarted := NewEngine(Options{Store: ana.e.store, Notifier: shown})
	restarted.checkNotices(ctx)
	if shown.count() != 1 {
		t.Fatalf("tras reiniciar se repitió: %v", shown.list)
	}
	assign("Chasis")
	restarted.checkNotices(ctx)
	if shown.count() != 2 {
		t.Fatalf("el aviso nuevo no salió: %v", shown.list)
	}

	if err := restarted.MarkNoticesSeen(ctx); err != nil {
		t.Fatal(err)
	}
	for _, n := range restarted.Notices() {
		if !n.Seen {
			t.Fatalf("aviso sin marcar como visto: %+v", n)
		}
	}
}

// La PC cuenta al servidor lo que tiene sin subir, y solo cuando cambia.
func TestPendingReportedWhenItChanges(t *testing.T) {
	s := newServer(t)
	ana := newPC(t, s, "ana")
	var mu sync.Mutex
	var bodies []string
	ana.e.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/pending") {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(raw)))
			mu.Lock()
			bodies = append(bodies, string(raw))
			mu.Unlock()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}

	ana.write("ruedas.blend", random(1024))
	ana.sync()
	ana.sync()
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"path":"ruedas.blend","status":"new"`) {
		t.Fatalf("avisos enviados = %q", bodies)
	}
}

// Una versión anterior se guarda como copia aparte sin tocar el archivo, y volver a
// ella crea una versión nueva que llega a la carpeta y deja el archivo sin bloquear.
func TestSaveAndRestoreVersion(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	a := newPC(t, s, "juan")
	v1, v2 := random(2048), random(2048)
	a.write("camion.blend", v1)
	added, err := a.e.AddNew(ctx, s.project.ID, "camion.blend", "Primera versión")
	if err != nil {
		t.Fatal(err)
	}
	id := added.Asset.ID
	if _, err := a.e.Lock(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	a.write("camion.blend", v2)
	a.sync()
	if _, err := a.e.Upload(ctx, id, "Segunda versión", true); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"camion (v1).blend", "camion (v1) 2.blend"} {
		name, err := a.e.SaveVersion(ctx, id, 1)
		if err != nil || name != want {
			t.Fatalf("SaveVersion = %q, %v; quería %q", name, err, want)
		}
		if !bytes.Equal(a.read(want), v1) {
			t.Fatalf("%s no tiene la v1", want)
		}
	}
	if !bytes.Equal(a.read("camion.blend"), v2) {
		t.Fatal("guardar una copia tocó el archivo")
	}

	if err := a.e.Restore(ctx, id, 1); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if f := a.file("camion.blend"); f.HeadVersion != 3 || f.Lock != nil || !bytes.Equal(a.read("camion.blend"), v1) {
		t.Fatalf("tras volver a la v1: %+v", f)
	}
}
