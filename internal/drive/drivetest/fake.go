// Package drivetest es un Google Drive en memoria con lo que usa 3D-Vault, para
// las pruebas: token, sesiones resumables, metadatos, contenido con Range,
// papelera, carpetas, cuota y listado.
package drivetest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"3d-vault/internal/drive"
)

// File es un archivo del Drive falso.
type File struct {
	drive.File
	Data []byte
}

// Server es el Drive falso. Files se puede leer y cambiar en las pruebas, con Mu.
type Server struct {
	*httptest.Server
	Mu    sync.Mutex
	Files map[string]*File
	// FailPieces hace fallar con 503 las próximas N piezas de subida, después
	// de guardar la mitad de cada una: así se prueba la reanudación.
	FailPieces int
	// Origins son los Origin con que se crearon las sesiones.
	Origins []string

	next     int
	sessions map[string]*session
}

type session struct {
	meta drive.File
	size int64
	data []byte
}

const token = "token-de-prueba"

// New arranca el Drive falso. Se cierra con Close.
func New() *Server {
	s := &Server{Files: map[string]*File{}, sessions: map[string]*session{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Client es un drive.Client apuntado a este servidor.
func (s *Server) Client() *drive.Client {
	return &drive.Client{ClientID: "id", ClientSecret: "secreto", RefreshToken: "refresh", APIBase: s.URL, TokenURL: s.URL + "/token"}
}

// Put agrega un archivo directamente y devuelve su id.
func (s *Server) Put(folder, name string, data []byte, props map[string]string) string {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.store(drive.File{Name: name, Parents: []string{folder}, AppProperties: props}, data).ID
}

func (s *Server) store(meta drive.File, data []byte) *File {
	s.next++
	sum := sha256.Sum256(data)
	meta.ID = fmt.Sprintf("f%d", s.next)
	meta.Size = int64(len(data))
	meta.SHA256Checksum = hex.EncodeToString(sum[:])
	f := &File{File: meta, Data: data}
	s.Files[meta.ID] = f
	return f
}

var inParents = regexp.MustCompile(`'([^']+)' in parents`)

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	path := r.URL.Path

	if path == "/token" {
		writeJSON(w, map[string]any{"access_token": token, "expires_in": 3600, "refresh_token": "refresh"})
		return
	}
	if strings.HasPrefix(path, "/upload/session/") {
		// Como Google con una sesión creada con Origin: el navegador sube directo.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Expose-Headers", "Range")
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "PUT")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Range")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.putSession(w, r, strings.TrimPrefix(path, "/upload/session/"))
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+token {
		http.Error(w, "sin token", http.StatusUnauthorized)
		return
	}

	switch {
	case path == "/upload/drive/v3/files" && r.Method == http.MethodPost:
		var meta drive.File
		_ = json.NewDecoder(r.Body).Decode(&meta)
		size, _ := strconv.ParseInt(r.Header.Get("X-Upload-Content-Length"), 10, 64)
		s.next++
		id := fmt.Sprintf("s%d", s.next)
		s.sessions[id] = &session{meta: meta, size: size}
		s.Origins = append(s.Origins, r.Header.Get("Origin"))
		w.Header().Set("Location", s.URL+"/upload/session/"+id)
	case path == "/drive/v3/about":
		var used int64
		for _, f := range s.Files {
			used += f.Size
		}
		writeJSON(w, map[string]any{"storageQuota": map[string]string{"limit": strconv.Itoa(100 << 30), "usage": strconv.FormatInt(used, 10)}})
	case path == "/drive/v3/files" && r.Method == http.MethodPost:
		var meta drive.File
		_ = json.NewDecoder(r.Body).Decode(&meta)
		writeJSON(w, s.store(meta, nil).File)
	case path == "/drive/v3/files" && r.Method == http.MethodGet:
		folder := ""
		if m := inParents.FindStringSubmatch(r.URL.Query().Get("q")); m != nil {
			folder = m[1]
		}
		var out []drive.File
		for _, f := range s.Files {
			if !f.Trashed && len(f.Parents) > 0 && f.Parents[0] == folder {
				out = append(out, f.File)
			}
		}
		writeJSON(w, map[string]any{"files": out})
	case strings.HasPrefix(path, "/drive/v3/files/"):
		f := s.Files[strings.TrimPrefix(path, "/drive/v3/files/")]
		if f == nil {
			http.Error(w, "no existe", http.StatusNotFound)
			return
		}
		switch {
		case r.Method == http.MethodPatch:
			var patch struct{ Trashed bool }
			_ = json.NewDecoder(r.Body).Decode(&patch)
			f.Trashed = patch.Trashed
			writeJSON(w, f.File)
		case r.URL.Query().Get("alt") == "media":
			http.ServeContent(w, r, f.Name, time.Time{}, bytes.NewReader(f.Data))
		default:
			writeJSON(w, f.File)
		}
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) putSession(w http.ResponseWriter, r *http.Request, id string) {
	sess := s.sessions[id]
	if sess == nil {
		http.Error(w, "sesión desconocida", http.StatusNotFound)
		return
	}
	body, _ := io.ReadAll(r.Body)
	cr := r.Header.Get("Content-Range")
	if !strings.HasPrefix(cr, "bytes */") {
		var start, end, total int64
		if _, err := fmt.Sscanf(cr, "bytes %d-%d/%d", &start, &end, &total); err != nil || start != int64(len(sess.data)) || end-start+1 != int64(len(body)) {
			http.Error(w, "Content-Range "+cr, http.StatusBadRequest)
			return
		}
		if s.FailPieces > 0 {
			s.FailPieces--
			sess.data = append(sess.data, body[:len(body)/2]...)
			http.Error(w, "falla de prueba", http.StatusServiceUnavailable)
			return
		}
		sess.data = append(sess.data, body...)
	}
	if int64(len(sess.data)) < sess.size {
		if len(sess.data) > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(sess.data)-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	f := s.store(sess.meta, sess.data)
	delete(s.sessions, id)
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(f.File)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
