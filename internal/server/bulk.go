package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"3d-vault/internal/rules"
)

// Acciones sobre varios archivos marcados a la vez: mover a la papelera y
// recuperar. Cada archivo sigue sus reglas (un bloqueo de otro lo protege): se
// hace lo que se puede y se dice qué no y por qué.

const maxBulk = 500

// formIDs lee los ids marcados (ids=1&ids=2…).
func formIDs(values []string) ([]int64, error) {
	if len(values) == 0 {
		return nil, &rules.Error{Code: rules.CodeInvalidInput, Message: "Marca al menos un archivo."}
	}
	if len(values) > maxBulk {
		return nil, &rules.Error{Code: rules.CodeInvalidInput, Message: "Son demasiados archivos de una vez: marca " + strconv.Itoa(maxBulk) + " o menos."}
	}
	ids := make([]int64, 0, len(values))
	for _, v := range values {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return nil, &rules.Error{Code: rules.CodeInvalidInput, Message: "La selección no es válida."}
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// bulkSummary arma el aviso: «3 archivos a la papelera. No se pudo con 1: a.blend (bloqueado por Ana).»
func bulkSummary(done int, what string, failed []string) string {
	text := plural(done, "archivo", "archivos") + " " + what + "."
	if done == 0 {
		text = "No se pudo con ninguno."
	}
	if len(failed) > 0 {
		shown := failed
		if len(shown) > 4 {
			shown = shown[:4]
		}
		if done > 0 {
			text += " No se pudo con " + strconv.Itoa(len(failed)) + ":"
		}
		text += " " + strings.Join(shown, "; ")
		if len(failed) > len(shown) {
			text += " y " + strconv.Itoa(len(failed)-len(shown)) + " más"
		}
		text += "."
	}
	return text
}

func failure(path string, err error) string {
	var re *rules.Error
	if errors.As(err, &re) {
		return path + " (" + strings.TrimSuffix(re.Message, ".") + ")"
	}
	return path + " (error del servidor)"
}

// bulk ejecuta fn con cada archivo marcado y vuelve a back con el resumen.
// paths: los archivos del proyecto sobre los que se puede actuar, por id.
func (s *Server) bulk(w http.ResponseWriter, r *http.Request, what, back string, paths map[int64]string, fn func(id int64) error) {
	ids, err := formIDs(r.PostForm["ids"])
	if err != nil {
		var re *rules.Error
		errors.As(err, &re)
		s.flash(w, re.Message)
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	done := 0
	var failed []string
	for _, id := range ids {
		path, ok := paths[id]
		if !ok {
			failed = append(failed, "#"+strconv.FormatInt(id, 10)+" (ya no está aquí)")
			continue
		}
		if err := fn(id); err != nil {
			var re *rules.Error
			if !errors.As(err, &re) {
				s.log.Error("acción sobre varios archivos", "asset", id, "error", err)
			}
			failed = append(failed, failure(path, err))
			continue
		}
		done++
	}
	s.flash(w, bulkSummary(done, what, failed))
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// webDeleteAssets mueve a la papelera los archivos marcados en el proyecto.
func (s *Server) webDeleteAssets(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	snap, err := s.svc.GetSnapshot(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	paths := map[int64]string{}
	heads := map[int64]int64{}
	for _, a := range snap.Assets {
		paths[a.ID], heads[a.ID] = a.Path, a.HeadVersion
	}
	s.bulk(w, r, "a la papelera", "/projects/"+strconv.FormatInt(id, 10), paths, func(asset int64) error {
		return s.svc.Delete(r.Context(), webActor(r), asset, heads[asset])
	})
}

// webUndeleteAssets recupera los archivos marcados en la papelera.
func (s *Server) webUndeleteAssets(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	files, err := s.svc.ListDeleted(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	paths := map[int64]string{}
	for _, f := range files {
		paths[f.ID] = f.Path
	}
	s.bulk(w, r, "recuperados", "/projects/"+strconv.FormatInt(id, 10)+"/papelera", paths, func(asset int64) error {
		_, err := s.svc.Undelete(r.Context(), webActor(r), asset)
		return err
	})
}
