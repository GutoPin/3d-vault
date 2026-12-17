package server

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// webProjectZip entrega en un .zip la última versión de cada archivo del
// proyecto, con su ruta, o solo los de una carpeta con ?prefix=carpeta/. Se arma
// en streaming, trozo a trozo, y sin comprimir: los .blend ya vienen comprimidos o
// se comprimen mal, y así no gasta CPU.
func (s *Server) webProjectZip(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	project, err := s.svc.GetProject(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	snap, err := s.svc.GetSnapshot(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}

	prefix := strings.Trim(r.URL.Query().Get("prefix"), "/")
	if prefix != "" {
		prefix += "/"
	}
	// ids: solo los archivos marcados en la tabla.
	marked := map[string]bool{}
	for _, id := range r.URL.Query()["ids"] {
		marked[id] = true
	}
	var assets []vault.Asset
	for _, a := range snap.Assets {
		if strings.HasPrefix(a.Path, prefix) && (len(marked) == 0 || marked[strconv.FormatInt(a.ID, 10)]) {
			assets = append(assets, a)
		}
	}
	if len(assets) == 0 {
		s.webFail(w, r, &rules.Error{Code: rules.CodeNotFound, Message: "No hay archivos que descargar ahí."})
		return
	}

	entries := make([]zipEntry, len(assets))
	for i, a := range assets {
		entries[i] = zipEntry{name: a.Path, versionID: a.HeadVersionID, size: a.SizeBytes}
	}
	s.writeZip(w, r, project.Name+".zip", entries)
}

type zipEntry struct {
	name      string
	versionID int64
	size      int64
}

// writeZip envía un .zip con una versión por entrada.
func (s *Server) writeZip(w http.ResponseWriter, r *http.Request, filename string, entries []zipEntry) {
	var total int64
	for _, e := range entries {
		total += e.size
	}
	s.recordDownload(w, r, fmt.Sprintf("%s (%s)", filename, plural(len(entries), "archivo", "archivos")), total)
	// Sin Content-Length: si se corta, el navegador no puede darlo por bueno.
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))

	rc := http.NewResponseController(w)
	zw := zip.NewWriter(w)
	for _, e := range entries {
		file, err := s.svc.GetVersionFile(r.Context(), e.versionID)
		if err != nil {
			s.abortZip(r, e.versionID, err)
		}
		entry, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store, Modified: file.Version.CreatedAt.Local()})
		if err != nil {
			return
		}
		err = s.copyContent(r.Context(), file.Version.FileSHA256, entry, func(int) {
			_ = rc.SetWriteDeadline(time.Now().Add(writeStall))
		})
		if err != nil {
			s.abortZip(r, e.versionID, err)
		}
	}
	_ = zw.Close()
}

// abortZip corta la conexión, igual que una descarga suelta: con las cabeceras ya
// enviadas, es la única forma de que el navegador no guarde un .zip incompleto.
func (s *Server) abortZip(r *http.Request, versionID int64, err error) {
	if r.Context().Err() == nil {
		s.log.ErrorContext(r.Context(), "error al armar un .zip", slog.Int64("versión", versionID), slog.Any("error", err))
	}
	panic(http.ErrAbortHandler)
}

// copyContent copia un contenido de Drive a dst. each recibe cada bloque copiado.
// Un fallo al escribir en dst también se devuelve.
func (s *Server) copyContent(ctx context.Context, sha string, dst io.Writer, each func(n int)) error {
	res, err := s.svc.OpenContent(ctx, sha, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	buf := make([]byte, 1<<20)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			each(n)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
