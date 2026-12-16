package server

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"time"
)

// desktopVersionOf es la versión de la app de escritorio: el SHA-256 de su .exe.
// La app calcula el mismo de sí misma, así que no hace falta numerar versiones:
// si el servidor entrega otro .exe, es otra versión. Vacío si no hay app.
func desktopVersionOf(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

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
	s.serveDesktopApp(w, r)
}

// apiDesktopApp es la misma descarga con token: la usa la app para actualizarse sola.
func (s *Server) apiDesktopApp(w http.ResponseWriter, r *http.Request) {
	s.serveDesktopApp(w, r)
}

func (s *Server) serveDesktopApp(w http.ResponseWriter, r *http.Request) {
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
	w.Header().Set("X-Desktop-Version", s.desktopVersion)
	http.ServeContent(w, r, "3D-Vault.exe", info.ModTime(), f)
}
