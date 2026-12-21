package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"3d-vault/internal/vault"
)

// Una carpeta privada compartida como visor sale con su etiqueta y no sube nada;
// al dejar de compartirla, desaparece de la app.
func TestSharedAsViewer(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	priv, err := s.svc.CreatePrivateProject(ctx, s.admin.Actor(), "Borradores", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.svc.ShareProject(ctx, s.admin.Actor(), priv.ID, s.ana.ID, vault.AccessViewer); err != nil {
		t.Fatal(err)
	}
	a := newPC(t, s, "ana")
	if err := a.e.SetProjectSelection(ctx, []int64{s.project.ID, priv.ID}); err != nil {
		t.Fatal(err)
	}
	a.sync()
	projects, _ := a.e.Projects(ctx)
	var got Project
	for _, p := range projects {
		if p.ID == priv.ID {
			got = p
		}
	}
	if got.Badge != "Compartida por Juan · Visor" || !got.ReadOnly {
		t.Fatalf("proyecto = %+v", got)
	}

	target := filepath.Join(a.root, "Borradores", "nuevo.blend")
	if err := os.WriteFile(target, random(1000), 0o644); err != nil {
		t.Fatal(err)
	}
	a.sync()
	news := a.e.NewFiles()
	if len(news) != 1 || !strings.HasPrefix(news[0].Problem, "Solo lectura") {
		t.Fatalf("nuevos = %+v", news)
	}
	// Se lleva tal cual a otro proyecto suyo, donde sí se sube.
	if _, err := a.e.MoveNewFile(ctx, priv.ID, "nuevo.blend", priv.ID); err == nil {
		t.Error("se movió al mismo proyecto")
	}
	name, err := a.e.MoveNewFile(ctx, priv.ID, "nuevo.blend", s.project.ID)
	if err != nil || name != s.project.Name {
		t.Fatalf("mover = %q, %v", name, err)
	}
	if _, err := os.Stat(filepath.Join(a.root, s.project.Name, "nuevo.blend")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("sigue en la carpeta de solo lectura: %v", err)
	}
	a.sync()
	if news := a.e.NewFiles(); len(news) != 1 || news[0].ProjectID != s.project.ID || news[0].Problem != "" {
		t.Fatalf("nuevos tras mover = %+v", news)
	}

	if err := s.svc.UnshareProject(ctx, s.admin.Actor(), priv.ID, s.ana.ID); err != nil {
		t.Fatal(err)
	}
	a.sync()
	if projects, _ = a.e.Projects(ctx); len(projects) != 1 {
		t.Fatalf("tras dejar de compartir = %+v", projects)
	}
}

// Entrar no deja una carpeta vacía: aparece al bajar el primer proyecto.
func TestRootCreatedOnFirstSync(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "agente.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e := NewEngine(Options{Store: store, StableFor: time.Nanosecond, FreeSpace: func(string) (uint64, error) { return 1 << 40, nil }})
	if err := e.Connect(ctx, s.url, "ana", password); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "3D-Vault")
	if err := e.SetRoot(ctx, root); err != nil {
		t.Fatal(err)
	}
	if err := e.SyncNow(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("se creó sin proyectos: %v", err)
	}
	if _, err := e.RefreshProjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.SetProjectSelection(ctx, []int64{s.project.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.SyncNow(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, s.project.Name)); err != nil {
		t.Fatal(err)
	}
}
