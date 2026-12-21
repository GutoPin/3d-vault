package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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

	if err := s.svc.UnshareProject(ctx, s.admin.Actor(), priv.ID, s.ana.ID); err != nil {
		t.Fatal(err)
	}
	a.sync()
	if projects, _ = a.e.Projects(ctx); len(projects) != 1 {
		t.Fatalf("tras dejar de compartir = %+v", projects)
	}
}
