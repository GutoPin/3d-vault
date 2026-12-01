package server

import (
	"net/http"
	"os"
	"time"
)

// desktopApp abre el instalador de la app de escritorio, si el servidor lo tiene.
func (s *Server) desktopApp() (*os.File, os.FileInfo, bool) {
	if s.desktopPath == "" {
		return nil, nil, false
	}
	f, err := os.Open(s.desktopPath)
	if err != nil {
		return nil, nil, false
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		_ = f.Close()
		return nil, nil, false
	}
	return f, info, true
}

// webDesktopApp descarga la app de escritorio. Solo con sesión iniciada: la app es
// privada de la empresa y no se publica en ningún otro sitio.
func (s *Server) webDesktopApp(w http.ResponseWriter, r *http.Request) {
	f, info, ok := s.desktopApp()
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	extendDeadlines(w, 0, 30*time.Minute)
	w.Header().Set("Content-Type", "application/vnd.microsoft.portable-executable")
	w.Header().Set("Content-Disposition", `attachment; filename="3D-Vault.exe"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "3D-Vault.exe", info.ModTime(), f)
}
