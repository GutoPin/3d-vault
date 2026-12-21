package server

import (
	"net/http"
	"strconv"
	"time"

	"3d-vault/internal/vault"
)

// API de solicitudes y avisos: la usa la app de escritorio para mostrarlos sin
// mandar a nadie al navegador.

func (s *Server) apiListRequests(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	f := vault.RequestFilter{}
	switch r.URL.Query().Get("ver") {
	case "mias":
		f = vault.RequestFilter{AssigneeID: user.ID}
	case "libres":
		f = vault.RequestFilter{Free: true, Status: vault.RequestOpen}
	case "pedidas":
		f = vault.RequestFilter{CreatedBy: user.ID}
	}
	actor := user.Actor()
	f.Viewer = &actor
	list, err := s.svc.ListRequests(r.Context(), f)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) apiGetRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	req, err := s.svc.GetRequest(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) apiCreateRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title      string `json:"title"`
		Body       string `json:"body"`
		ProjectID  int64  `json:"project_id"`
		Folder     string `json:"folder"`
		AssigneeID int64  `json:"assignee_id"`
		Estimate   string `json:"estimate"` // horas, como en la web
		Due        string `json:"due"`      // AAAA-MM-DD
	}
	if err := decodeJSON(w, r, maxJSONBody, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	minutes, err := parseHours(in.Estimate)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	due, err := parseDay(in.Due)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	user, _ := currentUser(r)
	req, err := s.svc.CreateRequest(r.Context(), user.Actor(), vault.NewRequestInput{
		Title: in.Title, Body: in.Body, ProjectID: in.ProjectID, Folder: in.Folder, AssigneeID: in.AssigneeID,
		EstimateMinutes: minutes, DueAt: due,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, req)
}

// apiChangeRequest: {action: tomar|asignar|terminar|resolver|reabrir|avance|mensaje,
// assignee_id, progress, body}.
func (s *Server) apiChangeRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var in struct {
		Action     string `json:"action"`
		AssigneeID int64  `json:"assignee_id"`
		Progress   int    `json:"progress"`
		Body       string `json:"body"`
	}
	if err := decodeJSON(w, r, maxJSONBody, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	user, _ := currentUser(r)
	switch in.Action {
	case "avance":
		_, err = s.svc.SetRequestProgress(r.Context(), user.Actor(), id, in.Progress)
	case "mensaje":
		err = s.svc.CommentRequest(r.Context(), user.Actor(), id, in.Body)
	default:
		_, err = s.svc.ChangeRequest(r.Context(), user.Actor(), id, in.Action, in.AssigneeID)
	}
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	req, err := s.svc.GetRequest(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

// noticeView es un aviso en una frase, con adónde lleva.
type noticeView struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Message   string    `json:"message"`
	Link      string    `json:"link"`
	AssetID   int64     `json:"asset_id,omitempty"`
	RequestID int64     `json:"request_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Seen      bool      `json:"seen"`
}

func describeNotice(n vault.Notice) noticeView {
	v := noticeView{ID: n.ID, Kind: n.Kind, AssetID: n.AssetID, RequestID: n.RequestID, CreatedAt: n.CreatedAt, Seen: n.Seen}
	switch {
	case n.Kind == "liberar":
		v.Message = n.By + " necesita " + n.Text + " y te pide que lo liberes."
		v.Link = "/assets/" + strconv.FormatInt(n.AssetID, 10)
	case n.Note != nil:
		v.Message = n.By + " te mencionó en una nota de " + n.Note.ProjectName
		v.Link = notesHref(n.Note.ProjectID, n.Note.Path)
	case n.RequestID != 0 && (n.Kind == "solicitud_cambio" || n.Kind == "solicitud_revisar"):
		v.Message = "Solicitud «" + n.Request + "»: " + n.Text
		v.Link = "/solicitudes/" + strconv.FormatInt(n.RequestID, 10)
	case n.RequestID != 0:
		v.Message = n.By + " " + n.Text + " la solicitud «" + n.Request + "»"
		v.Link = "/solicitudes/" + strconv.FormatInt(n.RequestID, 10)
	default:
		v.Message = n.By + " " + n.Text
		v.Link = "/avisos"
	}
	return v
}

func (s *Server) apiNotices(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	list, err := s.svc.ListNotices(r.Context(), user.ID, 50)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]noticeView, len(list))
	for i, n := range list {
		out[i] = describeNotice(n)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiNoticesSeen(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	if err := s.svc.MarkNoticesSeen(r.Context(), user.ID); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiPeople son las cuentas activas, para elegir a quién asignar. Sin teléfono:
// ese dato solo lo ven la persona y el admin.
func (s *Server) apiPeople(w http.ResponseWriter, r *http.Request) {
	users, err := s.activeUsers(r)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	type person struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
	}
	out := make([]person, len(users))
	for i, u := range users {
		out[i] = person{u.ID, u.Username, u.DisplayName, u.Role}
	}
	writeJSON(w, http.StatusOK, out)
}
