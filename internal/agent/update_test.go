package agent

import (
	"os"
	"path/filepath"
	"testing"

	"3d-vault/internal/server"
)

// La app baja la versión del servidor solo si es otra, y la deja completa en dest.
func TestFetchUpdate(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "3D-Vault.exe")
	if err := os.WriteFile(exe, []byte("MZ versión nueva"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newServer(t, func(c *server.Config) { c.DesktopApp = exe })
	p := newPC(t, s, "ana")
	latest, err := FileVersion(exe)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "nueva.exe")

	if got, err := p.e.FetchUpdate(t.Context(), latest, dest); err != nil || got {
		t.Fatalf("ya al día: %v %v", got, err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("bajó algo estando al día")
	}

	if got, err := p.e.FetchUpdate(t.Context(), "vieja", dest); err != nil || !got {
		t.Fatalf("desactualizada: %v %v", got, err)
	}
	if v, _ := FileVersion(dest); v != latest {
		t.Fatalf("lo bajado no es la versión del servidor: %s", v)
	}
	if _, err := os.Stat(dest + ".parcial"); !os.IsNotExist(err) {
		t.Fatal("quedó el archivo a medias")
	}

	ran := false
	if !p.e.WhenIdle(func() { ran = true }) || !ran {
		t.Fatal("sin nada en curso debería ejecutarse")
	}
}
