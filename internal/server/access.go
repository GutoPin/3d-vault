package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// accessFunc da el permiso de actor sobre el recurso del id de la ruta.
type accessFunc func(ctx context.Context, actor rules.Actor, id int64) (vault.Access, error)

// guard protege una ruta con {id} de proyecto, archivo, versión o solicitud.
// Quien no la ve recibe 404, para no revelar que existe una carpeta privada.
// Para leer (GET o HEAD, o readOnly) basta ser visor; para lo demás, editor.
func (s *Server) guard(access accessFunc, readOnly bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fail := s.webFail
			if strings.HasPrefix(r.URL.Path, "/api/") {
				fail = s.writeError
			}
			id, err := pathID(r, "id")
			if err != nil {
				fail(w, r, err)
				return
			}
			user, _ := currentUser(r)
			a, err := access(r.Context(), user.Actor(), id)
			if err != nil {
				fail(w, r, err)
				return
			}
			if !a.CanRead() {
				fail(w, r, &rules.Error{Code: rules.CodeNotFound, Message: "No existe, o no tienes acceso."})
				return
			}
			write := r.Method != http.MethodGet && r.Method != http.MethodHead && !readOnly
			if write && !a.CanWrite() {
				fail(w, r, vault.ErrReadOnly())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// canWrite es la regla de guard para un id que no viene en la ruta.
func (s *Server) canWrite(r *http.Request, access accessFunc, id int64) error {
	user, _ := currentUser(r)
	a, err := access(r.Context(), user.Actor(), id)
	switch {
	case err != nil:
		return err
	case !a.CanRead():
		return &rules.Error{Code: rules.CodeNotFound, Message: "No existe, o no tienes acceso."}
	case !a.CanWrite():
		return vault.ErrReadOnly()
	}
	return nil
}

// Guardas por tipo de id.
func (s *Server) guardProject() func(http.Handler) http.Handler {
	return s.guard(s.svc.ProjectAccess, false)
}
func (s *Server) guardAsset() func(http.Handler) http.Handler {
	return s.guard(s.svc.AssetAccess, false)
}
func (s *Server) guardVersion() func(http.Handler) http.Handler {
	return s.guard(s.svc.VersionAccess, false)
}

// guardSee solo exige verlo: notas, pedir que liberen, avisar cambios pendientes
// y las solicitudes (que tienen sus propias reglas).
func (s *Server) guardSee(access accessFunc) func(http.Handler) http.Handler {
	return s.guard(access, true)
}

// hiddenProjects son las carpetas privadas que no ve quien hace la petición.
func (s *Server) hiddenProjects(r *http.Request) (map[int64]bool, error) {
	user, _ := currentUser(r)
	return s.svc.HiddenProjects(r.Context(), user.Actor())
}

// shareData llena el permiso de quien mira y, si puede compartir, con quiénes
// está compartida y a quiénes más se les puede compartir.
func (s *Server) shareData(r *http.Request, data *projectData) error {
	user, _ := currentUser(r)
	p := data.Project
	a, err := s.svc.ProjectAccess(r.Context(), user.Actor(), p.ID)
	if err != nil {
		return err
	}
	data.Access = a
	data.CanShare = p.Private && !p.Archived && (p.OwnerID == user.ID || user.IsAdmin)
	if !data.CanShare {
		return nil
	}
	if data.Members, err = s.svc.ProjectMembers(r.Context(), p.ID); err != nil {
		return err
	}
	in := map[int64]bool{p.OwnerID: true}
	for _, m := range data.Members {
		in[m.UserID] = true
	}
	users, err := s.activeUsers(r)
	if err != nil {
		return err
	}
	for _, u := range users {
		if !in[u.ID] {
			data.People = append(data.People, u)
		}
	}
	return nil
}

// webShare comparte la carpeta privada, o cambia el permiso de alguien.
func (s *Server) webShare(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, _ := pathID(r, "id")
	userID, _ := strconv.ParseInt(r.PostForm.Get("user"), 10, 64)
	back := "/projects/" + strconv.FormatInt(id, 10) + "#compartir"
	err := s.svc.ShareProject(r.Context(), webActor(r), id, userID, vault.Access(r.PostForm.Get("rol")))
	if s.flashRule(w, r, err, back) {
		return
	}
	s.flash(w, "Listo: ya la ve en «Compartidas conmigo» y le llegó un aviso.")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// webUnshare deja de compartir la carpeta privada con alguien.
func (s *Server) webUnshare(w http.ResponseWriter, r *http.Request) {
	id, _ := pathID(r, "id")
	userID, err := pathID(r, "user")
	back := "/projects/" + strconv.FormatInt(id, 10) + "#compartir"
	if err == nil {
		err = s.svc.UnshareProject(r.Context(), webActor(r), id, userID)
	}
	if s.flashRule(w, r, err, back) {
		return
	}
	s.flash(w, "Ya no la ve. Lo que bajó a su PC se queda allí.")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// flashRule muestra un rechazo como aviso de la página y vuelve a back. Dice si
// hubo error (y ya respondió).
func (s *Server) flashRule(w http.ResponseWriter, r *http.Request, err error, back string) bool {
	if err == nil {
		return false
	}
	var ruleErr *rules.Error
	if errors.As(err, &ruleErr) && ruleErr.Code != rules.CodeNotFound {
		s.flash(w, ruleErr.Message)
		http.Redirect(w, r, back, http.StatusSeeOther)
		return true
	}
	s.webFail(w, r, err)
	return true
}
