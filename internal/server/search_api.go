package server

import (
	"net/http"
	"strconv"
	"strings"

	"3d-vault/internal/vault"
)

// searchHit es un resultado de la barra de búsqueda.
type searchHit struct {
	Kind  string `json:"kind"` // archivo, proyecto, persona, solicitud
	Label string `json:"label"`
	Sub   string `json:"sub,omitempty"`
	Href  string `json:"href"`
}

const hitsPerKind = 5

// apiSearch busca a la vez archivos, proyectos, personas y solicitudes, para la
// barra de arriba. Sin tildes ni mayúsculas.
func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	hits := []searchHit{}
	if len([]rune(q)) < 2 {
		writeJSON(w, http.StatusOK, hits)
		return
	}
	ctx := r.Context()
	want := vault.SearchKey(q)
	has := func(text string) bool { return strings.Contains(vault.SearchKey(text), want) }
	me, _ := currentUser(r)

	projects, err := s.svc.VisibleProjects(ctx, me.Actor())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	names := map[int64]string{}
	n := 0
	for _, p := range projects {
		if p.Archived {
			continue
		}
		names[p.ID] = p.Name
		if n < hitsPerKind && has(p.Name) {
			hits = append(hits, searchHit{Kind: "proyecto", Label: p.Name, Href: "/projects/" + strconv.FormatInt(p.ID, 10)})
			n++
		}
	}
	actor := me.Actor()
	reqs, err := s.svc.ListRequests(ctx, vault.RequestFilter{Status: "todas", All: true, Viewer: &actor})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	n = 0
	for _, q := range reqs {
		if n < hitsPerKind && has(q.Title) {
			hits = append(hits, searchHit{Kind: "solicitud", Label: q.Title, Sub: q.StatusLabel(), Href: "/solicitudes/" + strconv.FormatInt(q.ID, 10)})
			n++
		}
	}
	users, err := s.activeUsers(r)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	n = 0
	for _, u := range users {
		if n < hitsPerKind && (has(u.DisplayName) || has(u.Username)) {
			href := "/activity?user=" + strconv.FormatInt(u.ID, 10)
			if me.IsAdmin {
				href = "/mi-trabajo?persona=" + strconv.FormatInt(u.ID, 10)
			}
			hits = append(hits, searchHit{Kind: "persona", Label: u.DisplayName, Sub: "@" + u.Username + " · " + u.RoleLabel(), Href: href})
			n++
		}
	}
	assets, err := s.svc.SearchAssets(ctx, actor, q, hitsPerKind)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	for _, a := range assets {
		hits = append(hits, searchHit{Kind: "archivo", Label: a.Path, Sub: names[a.ProjectID], Href: "/assets/" + strconv.FormatInt(a.ID, 10)})
	}
	writeJSON(w, http.StatusOK, hits)
}
