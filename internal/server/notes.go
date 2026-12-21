package server

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// ---------- texto con menciones ----------

var mentionHTML = regexp.MustCompile(`(^|[^\w@.])@([a-zA-Z0-9][a-zA-Z0-9._-]{1,31})`)

// withMentions escapa el texto, conserva los saltos de línea y resalta cada
// @usuario; si es quien mira, lo marca más fuerte.
func withMentions(text, me string) template.HTML {
	escaped := template.HTMLEscapeString(text)
	out := mentionHTML.ReplaceAllStringFunc(escaped, func(m string) string {
		sub := mentionHTML.FindStringSubmatch(m)
		name := strings.TrimRight(sub[2], ".-_")
		rest := sub[2][len(name):]
		class := "mention"
		if strings.EqualFold(name, me) {
			class += " me"
		}
		return sub[1] + `<span class="` + class + `">@` + name + `</span>` + rest
	})
	return template.HTML(strings.ReplaceAll(out, "\n", "<br>"))
}

// webMentionUsers da los usuarios activos para sugerir al escribir @.
func (s *Server) webMentionUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.svc.ListUsers(r.Context())
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	type item struct {
		Username string `json:"username"`
		Name     string `json:"name"`
	}
	out := []item{}
	for _, u := range users {
		if u.IsActive {
			out = append(out, item{u.Username, u.DisplayName})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=60")
	_ = json.NewEncoder(w).Encode(out)
}

// ---------- notas ----------

type notesData struct {
	Project vault.Project
	Path    string // limpia; vacía es el proyecto entero
	IsFile  bool
	AssetID int64
	Crumbs  []crumb
	Notes   []vault.Note
	Draft   string
}

type crumb struct {
	Name string
	Href string
}

func notesHref(projectID int64, path string) string {
	href := "/projects/" + strconv.FormatInt(projectID, 10) + "/notas"
	if path != "" {
		href += "?ruta=" + url.QueryEscape(path)
	}
	return href
}

func (s *Server) webNotes(w http.ResponseWriter, r *http.Request) {
	s.renderNotes(w, r, http.StatusOK, "", "")
}

func (s *Server) renderNotes(w http.ResponseWriter, r *http.Request, status int, errMsg, draft string) {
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
	raw := r.URL.Query().Get("ruta")
	if r.Method == http.MethodPost {
		raw = r.PostForm.Get("ruta")
	}
	notes, err := s.svc.ListNotes(r.Context(), id, raw)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	data := notesData{Project: project, Notes: notes, Draft: draft}
	data.Path = strings.Trim(strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/")), "/")
	// ¿Es un archivo? Entonces enlaza a su ficha.
	if data.Path != "" {
		if snap, err := s.svc.GetSnapshot(r.Context(), id); err == nil {
			for _, a := range snap.Assets {
				if strings.EqualFold(a.Path, data.Path) {
					data.IsFile, data.AssetID, data.Path = true, a.ID, a.Path
					break
				}
			}
		}
		parts := strings.Split(data.Path, "/")
		for i := range parts {
			p := strings.Join(parts[:i+1], "/")
			data.Crumbs = append(data.Crumbs, crumb{Name: parts[i], Href: notesHref(id, p)})
		}
	}
	title := "Notas de " + project.Name
	if data.Path != "" {
		title = "Notas de " + data.Path
	}
	s.render(w, r, status, "notes", pageData{Title: title, ActiveProject: id, Error: errMsg, Data: data})
}

func (s *Server) webAddNote(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	note, err := s.svc.AddNote(r.Context(), webActor(r), id, r.PostForm.Get("ruta"), r.PostForm.Get("body"))
	if err != nil {
		var re *rules.Error
		if errors.As(err, &re) {
			s.renderNotes(w, r, statusForCode(re.Code), re.Message, r.PostForm.Get("body"))
			return
		}
		s.webFail(w, r, err)
		return
	}
	msg := "Nota guardada."
	if n := len(vault.Mentions(note.Body)); n > 0 {
		msg = "Nota guardada. Les llegó un aviso a los mencionados."
	}
	s.flash(w, msg)
	http.Redirect(w, r, notesHref(id, note.Path)+"#notas", http.StatusSeeOther)
}

func (s *Server) webDeleteNote(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	note, err := s.svc.DeleteNote(r.Context(), webActor(r), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	s.flash(w, "Nota borrada.")
	http.Redirect(w, r, notesHref(note.ProjectID, note.Path), http.StatusSeeOther)
}

// ---------- avisos ----------

type noticesData struct {
	Notices []vault.Notice
}

// webNotices muestra los avisos de quien entra y los da por leídos.
func (s *Server) webNotices(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	list, err := s.svc.ListNotices(r.Context(), user.ID, 200)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	if err := s.svc.MarkNoticesSeen(r.Context(), user.ID); err != nil {
		s.webFail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "notices", pageData{Title: "Avisos", Active: "notices", Data: noticesData{Notices: list}})
}

// ---------- solicitudes ----------

type requestsData struct {
	Requests []vault.Request
	Tabs     []tabData
	View     string
}

type requestFormData struct {
	Projects []vault.Project
	Users    []vault.User
	In       vault.NewRequestInput
}

type requestData struct {
	Request vault.Request
	Users   []vault.User
	IsMine  bool // la pidió quien mira
	IsTaker bool // la tiene quien mira
}

func (s *Server) webRequests(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	view := r.URL.Query().Get("ver")
	filters := []struct {
		key, label string
		f          vault.RequestFilter
	}{
		{"", "Abiertas", vault.RequestFilter{}},
		{"mias", "Asignadas a mí", vault.RequestFilter{AssigneeID: user.ID}},
		{"libres", "Libres", vault.RequestFilter{Free: true, Status: vault.RequestOpen}},
		{"pedidas", "Las que pedí", vault.RequestFilter{CreatedBy: user.ID, Status: "todas"}},
		{"revisar", "Por revisar", vault.RequestFilter{Status: vault.RequestReview}},
		{"resueltas", "Resueltas", vault.RequestFilter{Status: vault.RequestResolved}},
	}
	data := requestsData{View: view}
	found := false
	actor := user.Actor()
	for i := range filters {
		filters[i].f.Viewer = &actor
	}
	for _, f := range filters {
		list, err := s.svc.ListRequests(r.Context(), f.f)
		if err != nil {
			s.webFail(w, r, err)
			return
		}
		href := "/solicitudes"
		if f.key != "" {
			href += "?ver=" + f.key
		}
		selected := f.key == view
		data.Tabs = append(data.Tabs, tabData{Label: f.label, Href: href, Count: len(list), Selected: selected})
		if selected {
			data.Requests, found = list, true
		}
	}
	if !found {
		data.View, data.Tabs[0].Selected = "", true
		data.Requests, _ = s.svc.ListRequests(r.Context(), filters[0].f)
	}
	s.render(w, r, http.StatusOK, "requests", pageData{Title: "Solicitudes", Active: "requests", Data: data})
}

func (s *Server) activeUsers(r *http.Request) ([]vault.User, error) {
	users, err := s.svc.ListUsers(r.Context())
	if err != nil {
		return nil, err
	}
	out := users[:0]
	for _, u := range users {
		if u.IsActive {
			out = append(out, u)
		}
	}
	return out, nil
}

func (s *Server) webNewRequest(w http.ResponseWriter, r *http.Request) {
	if user, _ := currentUser(r); !user.CanAssign() {
		s.renderBare(w, http.StatusForbidden, "Solicitudes", "Solo un desarrollador o el administrador pueden crear solicitudes.")
		return
	}
	in := vault.NewRequestInput{Folder: r.URL.Query().Get("carpeta")}
	in.ProjectID, _ = strconv.ParseInt(r.URL.Query().Get("proyecto"), 10, 64)
	s.renderRequestForm(w, r, http.StatusOK, "", in)
}

func (s *Server) renderRequestForm(w http.ResponseWriter, r *http.Request, status int, errMsg string, in vault.NewRequestInput) {
	users, err := s.activeUsers(r)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)
	all, err := s.svc.VisibleProjects(r.Context(), user.Actor())
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	var projects []vault.Project
	for _, p := range all {
		if !p.Archived {
			projects = append(projects, p)
		}
	}
	s.render(w, r, status, "request-new", pageData{Title: "Nueva solicitud", Active: "requests", Error: errMsg,
		Data: requestFormData{Projects: projects, Users: users, In: in}})
}

func formID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PostForm.Get(name), 10, 64)
	return id
}

func (s *Server) webCreateRequest(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	in := vault.NewRequestInput{
		Title: r.PostForm.Get("title"), Body: r.PostForm.Get("body"), Folder: r.PostForm.Get("folder"),
		ProjectID: formID(r, "project"), AssigneeID: formID(r, "assignee"),
	}
	var err error
	if in.EstimateMinutes, err = parseHours(r.PostForm.Get("estimate")); err == nil {
		in.DueAt, err = parseDay(r.PostForm.Get("due"))
	}
	var req vault.Request
	if err == nil {
		req, err = s.svc.CreateRequest(r.Context(), webActor(r), in)
	}
	if err != nil {
		var re *rules.Error
		if errors.As(err, &re) {
			s.renderRequestForm(w, r, statusForCode(re.Code), re.Message, in)
			return
		}
		s.webFail(w, r, err)
		return
	}
	msg := "Solicitud creada. Queda libre para que la tome un modelador."
	if req.Assignee != "" {
		msg = "Solicitud creada y asignada a " + req.Assignee + "."
	}
	s.flash(w, msg)
	http.Redirect(w, r, "/solicitudes/"+strconv.FormatInt(req.ID, 10), http.StatusSeeOther)
}

func (s *Server) webRequest(w http.ResponseWriter, r *http.Request) {
	s.renderRequest(w, r, http.StatusOK, "")
}

func (s *Server) renderRequest(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	req, err := s.svc.GetRequest(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	users, err := s.activeUsers(r)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)
	data := requestData{Request: req, Users: users, IsMine: req.CreatedBy == user.ID, IsTaker: req.AssigneeID == user.ID}
	s.render(w, r, status, "request", pageData{Title: req.Title, Active: "requests", Error: errMsg, Data: data})
}

func (s *Server) webChangeRequest(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	req, err := s.svc.ChangeRequest(r.Context(), webActor(r), id, r.PostForm.Get("accion"), formID(r, "assignee"))
	if err != nil {
		var re *rules.Error
		if errors.As(err, &re) {
			s.renderRequest(w, r, statusForCode(re.Code), re.Message)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, "Listo: la solicitud quedó «"+req.StatusLabel()+"».")
	http.Redirect(w, r, "/solicitudes/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// requestAction lee el formulario de una solicitud, ejecuta fn y vuelve a ella.
func (s *Server) requestAction(w http.ResponseWriter, r *http.Request, done string, fn func(id int64) error) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	if err := fn(id); err != nil {
		var re *rules.Error
		if errors.As(err, &re) {
			s.renderRequest(w, r, statusForCode(re.Code), re.Message)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, done)
	http.Redirect(w, r, "/solicitudes/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func (s *Server) webRequestProgress(w http.ResponseWriter, r *http.Request) {
	s.requestAction(w, r, "Avance guardado.", func(id int64) error {
		pct, err := strconv.Atoi(r.PostForm.Get("progress"))
		if err != nil {
			return &rules.Error{Code: rules.CodeInvalidInput, Message: "El avance va de 0 a 100 %."}
		}
		_, err = s.svc.SetRequestProgress(r.Context(), webActor(r), id, pct)
		return err
	})
}

func (s *Server) webPlanRequest(w http.ResponseWriter, r *http.Request) {
	s.requestAction(w, r, "Estimación guardada.", func(id int64) error {
		minutes, err := parseHours(r.PostForm.Get("estimate"))
		if err != nil {
			return err
		}
		due, err := parseDay(r.PostForm.Get("due"))
		if err != nil {
			return err
		}
		_, err = s.svc.PlanRequest(r.Context(), webActor(r), id, minutes, due)
		return err
	})
}

func (s *Server) webCommentRequest(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	if err := s.svc.CommentRequest(r.Context(), webActor(r), id, r.PostForm.Get("body")); err != nil {
		var re *rules.Error
		if errors.As(err, &re) {
			s.renderRequest(w, r, statusForCode(re.Code), re.Message)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, "Mensaje enviado.")
	http.Redirect(w, r, "/solicitudes/"+strconv.FormatInt(id, 10)+"#mensajes", http.StatusSeeOther)
}
