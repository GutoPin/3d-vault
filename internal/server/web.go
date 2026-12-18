package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
	"3d-vault/web"
)

const (
	webClientID   = "web"
	webClientName = "Navegador"

	maxFormBody = 1 << 20

	maxTreeDepth = 6

	stateLocked = "bloqueados"
	stateMine   = "mios"
	stateBroken = "enlaces-rotos"
)

type pageSet struct {
	templates map[string]*template.Template
}

func loadPages() (*pageSet, error) {
	funcs := template.FuncMap{
		"navItem": func(page any, p vault.Project) map[string]any { return map[string]any{"Page": page, "P": p} },
		"jobSort": func(order, key, label, class string) map[string]any {
			return map[string]any{"On": order == key, "Key": key, "Label": label, "Class": class}
		},
		"accessLabel":   vault.AccessLabel,
		"formatBytes":   formatBytes,
		"formatPercent": formatPercent,
		"when":          func(t time.Time) string { return formatWhen(t, time.Now()) },
		"linkKind":      linkKind,
		"plural":        plural,
		"icon":          icon,
		"mentions":      withMentions,
		"notesHref":     notesHref,
		"appVersion":    func() string { return appVersion },
		"sub":           func(a, b int) int { return a - b },
		"hours":         hours,
		"neg":           func(n int64) int64 { return -n },
		"minHours": func(m float64) string {
			if m > 0 && m < 0.5 {
				return "menos de 1 min"
			}
			return hours(int64(math.Round(m)))
		},
		"hoursInput": hoursInput,
		"dateInput":  dateInput,
		"shortDate":  shortDate,
		"late":       func(r vault.Request) bool { return r.Late(time.Now()) },
		// roleTone es el color del rol: admin violeta, desarrollador azul.
		"roleTone": func(role string) string {
			return map[string]string{vault.RoleAdmin: "wait", vault.RoleDeveloper: "info"}[role]
		},
		"dict": func(kv ...any) map[string]any {
			m := make(map[string]any, len(kv)/2)
			for i := 0; i+1 < len(kv); i += 2 {
				m[fmt.Sprint(kv[i])] = kv[i+1]
			}
			return m
		},
	}
	set := &pageSet{templates: make(map[string]*template.Template)}
	for _, name := range []string{"login", "projects", "project", "asset", "users", "storage", "message", "sync", "account", "activity", "search", "locks", "guide", "trash", "devices", "versions", "setup", "notes", "notices", "requests", "request-new", "request", "work", "panel", "reports"} {
		tmpl, err := template.New("layout.html").Funcs(funcs).ParseFS(web.Files,
			"server/templates/layout.html", "server/templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("cargar la plantilla %s: %w", name, err)
		}
		set.templates[name] = tmpl
	}
	return set, nil
}

// formatBytes usa unidades binarias con el nombre que muestra Windows.
func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	value := strconv.FormatFloat(float64(n)/float64(div), 'f', 1, 64)
	return strings.Replace(value, ".", ",", 1) + " " + string("KMGT"[exp]) + "B"
}

func formatPercent(p float64) string {
	return strings.Replace(strconv.FormatFloat(p, 'f', 1, 64), ".", ",", 1) + " %"
}

// formatWhen muestra la fecha en palabras cuando es reciente.
func formatWhen(t, now time.Time) string {
	t = t.Local()
	now = now.Local()
	day := func(x time.Time) time.Time { return time.Date(x.Year(), x.Month(), x.Day(), 0, 0, 0, 0, x.Location()) }
	switch day(now).Sub(day(t)) {
	case 0:
		return "hoy, " + t.Format("15:04")
	case 24 * time.Hour:
		return "ayer, " + t.Format("15:04")
	}
	return t.Format("02/01/2006 15:04")
}

func plural(n int, singular, many string) string {
	if n == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(n) + " " + many
}

type pageData struct {
	Title    string
	User     *vault.User
	Projects []vault.Project
	// Los grupos del menú: del equipo, mis carpetas privadas, las compartidas
	// conmigo y, para un admin, las privadas de otros.
	Team, Mine, Shared, Others []vault.Project
	Active                     string
	ActiveProject              int64
	Error                      string
	// Flash es el aviso de éxito de la acción anterior (ver flash.go).
	Flash string
	// DiskAlert avisa a los admins de que queda poco disco.
	DiskAlert *diskAlert
	// Setup: lo que le falta de la puesta al día, para el aviso de arriba.
	Setup *setupStatus
	// Notices son los avisos sin leer; Requests, las solicitudes que esperan a
	// quien mira. Van como número en el menú.
	Notices  int
	Requests int
	Data     any
}

// render ejecuta la plantilla en memoria para no enviar una página a medias.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, page pageData) {
	if user, ok := currentUser(r); ok {
		page.User = &user
		projects, err := s.svc.VisibleProjects(r.Context(), user.Actor())
		if err != nil {
			s.webFail(w, r, err)
			return
		}
		// Los borrados no van en el menú: están en Todos los proyectos.
		for _, p := range projects {
			if p.Archived {
				continue
			}
			page.Projects = append(page.Projects, p)
			switch {
			case !p.Private:
				page.Team = append(page.Team, p)
			case p.OwnerID == user.ID:
				page.Mine = append(page.Mine, p)
			case p.Access != vault.AccessFull:
				page.Shared = append(page.Shared, p)
			default:
				page.Others = append(page.Others, p)
			}
		}
		if user.IsAdmin {
			page.DiskAlert = s.diskAlert()
		}
		page.Flash = s.takeFlash(w, r)
		if n, err := s.svc.UnseenNotices(r.Context(), user.ID); err == nil {
			page.Notices = n
		}
		if n, err := s.svc.PendingRequests(r.Context(), user.ID); err == nil {
			page.Requests = n
		}
		if s.setupActive(user) && page.Active != "setup" {
			st, err := s.setupFor(r.Context(), user.ID)
			if err != nil {
				s.webFail(w, r, err)
				return
			}
			if !st.Done {
				page.Setup = &st
			}
		}
	}

	var buf bytes.Buffer
	if err := s.pages.templates[name].Execute(&buf, page); err != nil {
		s.log.ErrorContext(r.Context(), "error al generar una página", slog.String("plantilla", name), slog.Any("error", err))
		http.Error(w, "Error interno.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

type messageData struct {
	Message string
}

func (s *Server) renderMessage(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	s.render(w, r, status, "message", pageData{Title: title, Data: messageData{Message: message}})
}

// webFail muestra un error que no se puede corregir desde la página en curso.
func (s *Server) webFail(w http.ResponseWriter, r *http.Request, err error) {
	var ruleErr *rules.Error
	if errors.As(err, &ruleErr) {
		title := "No se pudo completar"
		if ruleErr.Code == rules.CodeNotFound {
			title = "No encontrado"
		}
		// Sin usuario no se puede pedir el menú: evita volver a fallar aquí.
		s.renderBare(w, statusForCode(ruleErr.Code), title, ruleErr.Message)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	s.log.ErrorContext(r.Context(), "error en una página", slog.String("ruta", r.URL.Path), slog.Any("error", err))
	s.renderBare(w, http.StatusInternalServerError, "Error interno", "Inténtalo de nuevo. Si continúa, avisa al administrador.")
}

func (s *Server) renderBare(w http.ResponseWriter, status int, title, message string) {
	var buf bytes.Buffer
	page := pageData{Title: title, Data: messageData{Message: message}}
	if err := s.pages.templates["message"].Execute(&buf, page); err != nil {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// appVersion cambia cuando cambia la web incluida en el binario. Va en la
// cabecera X-App-Version y en el ETag de los archivos estáticos.
var appVersion = func() string {
	h := sha256.New()
	_ = fs.WalkDir(web.Files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web.Files, p)
		h.Write([]byte(p))
		h.Write(b)
		return err
	})
	return hex.EncodeToString(h.Sum(nil))[:16]
}()

func (s *Server) webRoutes(r chi.Router) {
	static, err := fs.Sub(web.Files, "server/static")
	if err != nil {
		panic(err) // Los archivos van incluidos en el binario: no puede fallar.
	}
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	r.Get("/static/*", func(w http.ResponseWriter, r *http.Request) {
		// Se revalida siempre (304 si no cambió): tras actualizar el servidor, la
		// página que se recarga sola recibe el código nuevo y no el de la caché.
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", `"`+appVersion+`"`)
		files.ServeHTTP(w, r)
	})

	r.Get("/login", s.webLoginForm)
	r.Post("/login", s.webLogin)

	r.Group(func(r chi.Router) {
		r.Use(s.requireWebUser)

		r.Post("/logout", s.webLogout)
		r.Get("/", s.webProjects)
		r.Get("/sync", s.webSync)
		r.Get("/descargar", s.webDesktopApp)
		r.Get("/account", s.webAccount)
		r.Post("/account/password", s.webChangePassword)
		r.Post("/account/perfil", s.webUpdateProfile)
		r.Post("/account/whatsapp-prueba", s.webWhatsAppTest)
		r.Post("/account/tokens/{id}/revoke", s.webRevokeToken)
		r.Get("/activity", s.webActivity)
		r.Get("/avisos", s.webNotices)
		r.Get("/usuarios.json", s.webMentionUsers)
		r.Get("/solicitudes", s.webRequests)
		r.Get("/solicitudes/nueva", s.webNewRequest)
		r.Post("/solicitudes", s.webCreateRequest)
		r.With(s.guardSee(s.svc.RequestAccess)).Get("/solicitudes/{id}", s.webRequest)
		r.With(s.guardSee(s.svc.RequestAccess)).Post("/solicitudes/{id}/accion", s.webChangeRequest)
		r.With(s.guardSee(s.svc.RequestAccess)).Post("/solicitudes/{id}/mensajes", s.webCommentRequest)
		r.With(s.guardSee(s.svc.RequestAccess)).Post("/solicitudes/{id}/avance", s.webRequestProgress)
		r.With(s.guardSee(s.svc.RequestAccess)).Post("/solicitudes/{id}/plan", s.webPlanRequest)
		r.Get("/mi-trabajo", s.webWork)
		r.Get("/reportes", s.webReports)
		r.Post("/mi-trabajo/ajustes", s.webAddAdjustment)
		r.Post("/mi-trabajo/ajustes/{id}/borrar", s.webDeleteAdjustment)
		r.With(s.guardSee(s.svc.ProjectAccess)).Get("/projects/{id}/notas", s.webNotes)
		r.With(s.guardSee(s.svc.ProjectAccess)).Post("/projects/{id}/notas", s.webAddNote)
		r.Post("/notas/{id}/borrar", s.webDeleteNote)
		r.Get("/guia", s.webGuide)
		r.Get("/puesta-al-dia", s.webSetup)
		r.Get("/search", s.webSearch)
		r.Get("/blender/3dvault.zip", s.blenderAddon)
		r.Get("/blender/version", s.blenderVersion)
		r.Post("/projects", s.webCreateProject)
		r.With(s.guardProject()).Get("/projects/{id}", s.webProject)
		r.With(s.guardProject()).Get("/projects/{id}/download.zip", s.webProjectZip)
		r.With(s.guardProject()).Get("/projects/{id}/papelera", s.webTrash)
		r.With(s.guardProject()).Post("/projects/{id}/borrar", s.webDeleteProject)
		r.With(s.guardProject()).Post("/projects/{id}/plan", s.webPlanProject)
		r.With(s.guardProject()).Post("/projects/{id}/recuperar", s.webRestoreProject)
		r.With(s.guardProject()).Post("/projects/{id}/compartir", s.webShare)
		r.With(s.guardProject()).Post("/projects/{id}/compartir/{user}/quitar", s.webUnshare)
		r.With(s.guardProject()).Post("/projects/{id}/papelera/{asset}/recuperar", s.webUndelete)
		r.With(s.guardProject()).Post("/projects/{id}/archivos/borrar", s.webDeleteAssets)
		r.With(s.guardProject()).Post("/projects/{id}/papelera/recuperar", s.webUndeleteAssets)
		r.With(s.guardAsset()).Get("/assets/{id}/with-links.zip", s.webLinkedZip)
		r.With(s.guardAsset()).Get("/assets/{id}", s.webAsset)
		r.With(s.guardAsset()).Post("/assets/{id}/lock", s.webLock)
		r.With(s.guardAsset()).Post("/assets/{id}/unlock", s.webUnlock)
		r.With(s.guardSee(s.svc.AssetAccess)).Post("/assets/{id}/request-unlock", s.webRequestUnlock)
		r.With(s.guardAsset()).Post("/assets/{id}/restore/{n}", s.webRestore)
		r.With(s.guardVersion()).Get("/versions/{id}/download", s.streamVersion)
		r.With(s.guardVersion()).Get("/versions/{id}/thumb", s.webThumb)
		r.With(s.guardVersion()).Get("/versions/{id}/image", s.webImage)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAdmin)
			r.Get("/panel", s.webPanel)
			r.Post("/panel/jornada", s.webSetWorkday)
			r.Get("/admin/users", s.webUsers)
			r.Post("/admin/users", s.webCreateUser)
			r.Post("/admin/users/{id}/active", s.webSetActive)
			r.Post("/admin/users/{id}/super", s.webSetSuper)
			r.Post("/admin/users/{id}", s.webUpdateUser)
			r.Post("/admin/users/password", s.webSetPassword)
			r.Get("/admin/storage", s.webStorage)
			r.Get("/admin/locks", s.webLocks)
			r.Get("/admin/versiones", s.webVersions)
			r.Post("/admin/locks/{id}/unlock", s.webForceUnlock)
			r.Get("/admin/devices", s.webDevices)
			r.Post("/admin/devices", s.webSetDeviceKind)
		})
	})
}

func (s *Server) requireWebUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := currentUser(r); !ok {
			target := "/login"
			if r.Method == http.MethodGet && r.URL.Path != "/" {
				target += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, _ := currentUser(r); !user.IsAdmin {
			s.renderMessage(w, r, http.StatusForbidden, "Sin permiso", "Esta página es solo para administradores.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func parseForm(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	if err := r.ParseForm(); err != nil {
		return &rules.Error{Code: rules.CodeInvalidInput, Message: "El formulario no es válido."}
	}
	return nil
}

func webActor(r *http.Request) rules.Actor {
	user, _ := currentUser(r)
	return rules.Actor{UserID: user.ID, IsAdmin: user.IsAdmin, CanAssign: user.CanAssign(), ClientID: webClientID, ClientName: webClientName}
}

// webSync es la página de la app de escritorio: bajarla, ver las PCs propias y
// las solicitudes pendientes. Antes sincronizaba desde el navegador.
func (s *Server) webSync(w http.ResponseWriter, r *http.Request) {
	f, _, app := s.desktopApp()
	if app {
		_ = f.Close()
	}
	user, _ := currentUser(r)
	versions, err := s.versionsData(r, user.ID)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	reqs, err := s.svc.ListRequests(r.Context(), vault.RequestFilter{AssigneeID: user.ID})
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "sync", pageData{Title: "App de escritorio", Active: "sync", Data: struct {
		App      bool
		Clients  []clientView
		Requests []vault.Request
	}{app, versions.Clients, reqs}})
}

type loginData struct {
	Username string
}

func (s *Server) webLoginForm(w http.ResponseWriter, r *http.Request) {
	if _, ok := currentUser(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "login", pageData{Title: "Entrar", Data: loginData{}})
}

func (s *Server) webLogin(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	username := r.PostForm.Get("username")
	user, err := s.login(r, username, r.PostForm.Get("password"))
	if err != nil {
		status := http.StatusUnauthorized
		switch {
		case errors.Is(err, errTooManyAttempts):
			status = http.StatusTooManyRequests
		case !errors.Is(err, errBadCredentials):
			s.webFail(w, r, err)
			return
		}
		s.render(w, r, status, "login", pageData{Title: "Entrar", Error: err.Error(), Data: loginData{Username: username}})
		return
	}
	s.setSessionCookie(w, user)
	http.Redirect(w, r, localPath(r.URL.Query().Get("next")), http.StatusSeeOther)
}

// localPath acepta solo rutas de este sitio, para que next no lleve a otro.
func localPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	return next
}

func (s *Server) webLogout(w http.ResponseWriter, r *http.Request) {
	s.clearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

type projectsData struct {
	Summary         string
	Projects        []vault.ProjectSummary
	Deleted         []vault.Project
	FormName        string
	FormDescription string
	FormPrivate     bool
	// Lo que le toca a quien mira: las primeras solicitudes suyas sin resolver.
	MyRequests []vault.Request
	MoreMine   int
}

func (s *Server) webProjects(w http.ResponseWriter, r *http.Request) {
	s.renderProjects(w, r, http.StatusOK, "", projectsData{FormPrivate: r.URL.Query().Get("privada") == "1"})
}

func (s *Server) renderProjects(w http.ResponseWriter, r *http.Request, status int, errorMessage string, data projectsData) {
	summaries, err := s.svc.ProjectSummaries(r.Context())
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	hidden, err := s.hiddenProjects(r)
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
	actor := user.Actor()
	mine, err := s.svc.ListRequests(r.Context(), vault.RequestFilter{AssigneeID: user.ID, Viewer: &actor})
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	if len(mine) > 3 {
		data.MoreMine, mine = len(mine)-3, mine[:3]
	}
	data.MyRequests = mine
	byID := map[int64]vault.Project{}
	for _, p := range all {
		byID[p.ID] = p
		if p.Archived {
			data.Deleted = append(data.Deleted, p)
		}
	}
	data.Projects = nil
	for _, p := range summaries {
		if !p.Archived && !hidden[p.ID] {
			// Para la etiqueta de las privadas: el resumen no trae dueño ni permiso.
			full := byID[p.ID]
			p.Private, p.OwnerID, p.Owner, p.Access = full.Private, full.OwnerID, full.Owner, full.Access
			data.Projects = append(data.Projects, p)
		}
	}
	summaries = data.Projects

	var files, locked int
	var total int64
	for _, p := range summaries {
		files += p.Assets
		locked += p.Locked
		total += p.TotalBytes
	}
	data.Summary = fmt.Sprintf("%s con %s, %s en sus últimas versiones. %s.",
		plural(len(summaries), "proyecto", "proyectos"),
		plural(files, "archivo", "archivos"),
		formatBytes(total),
		lockSentence(locked))

	s.render(w, r, status, "projects", pageData{Title: "Proyectos", Active: "projects", Error: errorMessage, Data: data})
}

func (s *Server) webCreateProject(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	name, description := r.PostForm.Get("name"), r.PostForm.Get("description")
	create, done := s.svc.CreateProject, "Proyecto creado."
	if r.PostForm.Get("privada") == "1" {
		create, done = s.svc.CreatePrivateProject, "Carpeta privada creada: solo tú y los administradores la ven. Compártela con el botón Compartir."
	}
	project, err := create(r.Context(), webActor(r), name, description)
	if err != nil {
		var ruleErr *rules.Error
		if errors.As(err, &ruleErr) {
			s.renderProjects(w, r, statusForCode(ruleErr.Code), ruleErr.Message, projectsData{FormName: name, FormDescription: description, FormPrivate: r.PostForm.Get("privada") == "1"})
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, done)
	http.Redirect(w, r, "/projects/"+strconv.FormatInt(project.ID, 10), http.StatusSeeOther)
}

type tabData struct {
	Label    string
	Href     string
	Count    int
	Selected bool
}

type treeRow struct {
	Folder bool
	Name   string
	Depth  int
	Asset  vault.Asset
	// Prefix es la ruta de una carpeta, para descargarla.
	Prefix string
	// Links resume los enlaces del archivo: lo que usa y quién lo usa.
	Links vault.LinkSummary
	// Empty marca una carpeta sin archivos, que se puede borrar.
	Empty bool
	// Pending son los cambios sin subir de este archivo en las PCs.
	Pending []pendingMark
	// Updated y UpdatedBy: la última subida dentro de una carpeta (en un archivo
	// está en Asset). Notes: cuántas notas tiene ese lugar.
	Updated   time.Time
	UpdatedBy string
	Notes     int
}

type projectData struct {
	Project vault.Project
	// Notes son las notas del proyecto entero.
	Notes        int
	Summary      string
	Tabs         []tabData
	State        string
	Query        string
	Rows         []treeRow
	EmptyMessage string
	HasFiles     bool
	HasFolders   bool
	// PendingPCs son las PCs con cambios sin subir en este proyecto.
	PendingPCs []pendingPC
	// MinePending dice si alguna PC tuya tiene cambios sin subir aquí.
	MinePending bool
	// Access es lo que puede hacer quien mira; CanShare, si puede compartirla
	// (su dueño o un admin, en una carpeta privada), con Members y People.
	Access   vault.Access
	CanShare bool
	Members  []vault.Member
	People   []vault.User
}

func (s *Server) webProject(w http.ResponseWriter, r *http.Request) {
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

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	state := r.URL.Query().Get("estado")
	if state != stateLocked && state != stateMine && state != stateBroken {
		state = ""
	}
	hidden, err := s.hiddenProjects(r)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	links, err := s.svc.ProjectLinks(r.Context(), id, hidden)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)

	// Los contadores siguen a la búsqueda: dicen cuántos verás al cambiar de pestaña.
	var matching, locked, mine, broken []vault.Asset
	var totalBytes int64
	totalLocked := 0
	needle := strings.ToLower(query)
	for _, asset := range snap.Assets {
		totalBytes += asset.SizeBytes
		if asset.Lock != nil {
			totalLocked++
		}
		if needle != "" && !strings.Contains(strings.ToLower(asset.Path), needle) {
			continue
		}
		matching = append(matching, asset)
		if links[asset.ID].Broken > 0 {
			broken = append(broken, asset)
		}
		if asset.Lock != nil {
			locked = append(locked, asset)
			if asset.Lock.UserID == user.ID {
				mine = append(mine, asset)
			}
		}
	}

	shown := matching
	switch state {
	case stateLocked:
		shown = locked
	case stateMine:
		shown = mine
	case stateBroken:
		shown = broken
	}

	tabHref := func(tabState string) string {
		values := url.Values{}
		if tabState != "" {
			values.Set("estado", tabState)
		}
		if query != "" {
			values.Set("q", query)
		}
		href := "/projects/" + strconv.FormatInt(id, 10)
		if encoded := values.Encode(); encoded != "" {
			href += "?" + encoded
		}
		return href
	}

	data := projectData{
		Project: project,
		Summary: fmt.Sprintf("%s, %s. %s.", plural(len(snap.Assets), "archivo", "archivos"), formatBytes(totalBytes),
			lockSentence(totalLocked)),
		Tabs: []tabData{
			{Label: "Todos", Href: tabHref(""), Count: len(matching), Selected: state == ""},
			{Label: "Bloqueados", Href: tabHref(stateLocked), Count: len(locked), Selected: state == stateLocked},
			{Label: "Bloqueados por mí", Href: tabHref(stateMine), Count: len(mine), Selected: state == stateMine},
		},
		State: state,
		Query: query,
		Rows:  buildTree(shown, nil, links),
	}
	if err := s.shareData(r, &data); err != nil {
		s.webFail(w, r, err)
		return
	}
	// Las carpetas vacías solo se ven sin filtros: no coinciden con nada.
	if state == "" && query == "" {
		data.Rows = buildTree(shown, snap.Folders, links)
	}
	data.HasFolders = len(snap.Folders) > 0

	// Lo que cada PC cambió y aún no subió, con colores como en git.
	assetPaths := make(map[string]bool, len(snap.Assets))
	for _, asset := range snap.Assets {
		assetPaths[strings.ToLower(asset.Path)] = true
	}
	pcs, byPath := s.pendingView(id, assetPaths, user.ID)
	data.PendingPCs = pcs
	for _, pc := range pcs {
		data.MinePending = data.MinePending || pc.Mine
	}
	// La última subida dentro de cada carpeta, como la «fecha de modificación»
	// de una carpeta en el Explorador.
	type latest struct {
		at time.Time
		by string
	}
	newest := map[string]latest{}
	for _, asset := range snap.Assets {
		dir := asset.Path
		for {
			cut := strings.LastIndex(dir, "/")
			if cut < 0 {
				break
			}
			dir = dir[:cut]
			key := rules.FoldKey(dir)
			if asset.UpdatedAt.After(newest[key].at) {
				newest[key] = latest{asset.UpdatedAt, asset.UploadedBy}
			}
		}
	}
	notes, err := s.svc.NoteCounts(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	data.Notes = notes[""]
	for i := range data.Rows {
		row := &data.Rows[i]
		if row.Folder {
			key := rules.FoldKey(strings.TrimSuffix(row.Prefix, "/"))
			row.Updated, row.UpdatedBy = newest[key].at, newest[key].by
			row.Notes = notes[key]
			continue
		}
		row.Pending = byPath[strings.ToLower(row.Asset.Path)]
		row.Notes = notes[rules.FoldKey(row.Asset.Path)]
	}
	// La pestaña de enlaces rotos solo aparece si hay alguno, o si está elegida.
	if len(broken) > 0 || state == stateBroken {
		data.Tabs = append(data.Tabs, tabData{Label: "Con enlaces rotos", Href: tabHref(stateBroken), Count: len(broken), Selected: state == stateBroken})
	}
	data.HasFiles = len(snap.Assets) > 0
	switch {
	case len(snap.Assets) == 0:
		data.EmptyMessage = "Este proyecto aún no tiene archivos. Agrégalos abajo, en «Agregar archivos o carpetas», o desde la app de escritorio."
		switch {
		case !data.Access.CanWrite():
			data.EmptyMessage = "Esta carpeta aún no tiene archivos."
		case project.Private:
			data.EmptyMessage = "Aún no tiene archivos. Agrégalos abajo, o cópialos a su carpeta en tu PC y súbelos desde la app."
		}
	case query != "":
		data.EmptyMessage = "Ningún archivo coincide con esa búsqueda."
	case state == stateMine:
		data.EmptyMessage = "No tienes archivos bloqueados en este proyecto."
	case state == stateBroken:
		data.EmptyMessage = "Ningún .blend tiene enlaces rotos: todos los archivos que usan están en 3D-Vault."
	default:
		data.EmptyMessage = "No hay archivos bloqueados en este proyecto."
	}

	s.render(w, r, http.StatusOK, "project", pageData{Title: project.Name, ActiveProject: id, Data: data})
}

func lockSentence(locked int) string {
	switch locked {
	case 0:
		return "Ninguno bloqueado"
	case 1:
		return "1 bloqueado"
	}
	return strconv.Itoa(locked) + " bloqueados"
}

// buildTree convierte rutas ordenadas en filas con sus carpetas. Una carpeta solo
// aparece cuando cambia respecto al archivo anterior.
func buildTree(assets []vault.Asset, folders []vault.Folder, links map[int64]vault.LinkSummary) []treeRow {
	// Las carpetas vacías se intercalan por ruta, como si fueran un archivo más.
	type entry struct {
		path  string
		asset *vault.Asset
	}
	entries := make([]entry, 0, len(assets)+len(folders))
	full := map[string]bool{} // carpetas con algún archivo dentro
	for i := range assets {
		entries = append(entries, entry{path: assets[i].Path, asset: &assets[i]})
		dir := assets[i].Path
		for {
			cut := strings.LastIndex(dir, "/")
			if cut < 0 {
				break
			}
			dir = dir[:cut]
			full[rules.FoldKey(dir)] = true
		}
	}
	for _, f := range folders {
		entries = append(entries, entry{path: f.Path})
	}
	if len(folders) > 0 {
		slices.SortStableFunc(entries, func(a, b entry) int { return strings.Compare(rules.FoldKey(a.path), rules.FoldKey(b.path)) })
	}

	rows := make([]treeRow, 0, len(entries))
	var current []string
	for _, e := range entries {
		parts := strings.Split(e.path, "/")
		dirs, name := parts[:len(parts)-1], parts[len(parts)-1]
		if e.asset == nil {
			dirs, name = parts, ""
		}

		common := 0
		for common < len(dirs) && common < len(current) && rules.FoldKey(dirs[common]) == rules.FoldKey(current[common]) {
			common++
		}
		for i := common; i < len(dirs); i++ {
			prefix := strings.Join(dirs[:i+1], "/")
			rows = append(rows, treeRow{Folder: true, Name: dirs[i], Depth: min(i, maxTreeDepth), Prefix: prefix + "/", Empty: !full[rules.FoldKey(prefix)]})
		}
		current = dirs
		if e.asset != nil {
			rows = append(rows, treeRow{Name: name, Depth: min(len(dirs), maxTreeDepth), Asset: *e.asset, Links: links[e.asset.ID]})
		}
	}
	return rows
}

type assetData struct {
	Project     vault.Project
	Asset       vault.Asset
	FileName    string
	Versions    []vault.Version
	HistoryNote string
	CanRelease  bool
	CanForce    bool
	Preview     *preview
	// Thumbs es la miniatura de cada versión del historial, por id de versión.
	Thumbs map[int64]string
	// Links son los archivos que usa este .blend y los .blend que usan este archivo.
	Links vault.AssetLinks
	// CanRender muestra «Enviar a render»: es un .blend y la página está configurada.
	CanRender bool
	// Notes son las notas de este archivo.
	Notes int
	// ReadOnly: es de una carpeta que te compartieron como visor.
	ReadOnly bool
}

func (s *Server) webAsset(w http.ResponseWriter, r *http.Request) {
	s.renderAsset(w, r, http.StatusOK, "")
}

func (s *Server) renderAsset(w http.ResponseWriter, r *http.Request, status int, errorMessage string) {
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	asset, err := s.svc.GetAsset(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	project, err := s.svc.GetProject(r.Context(), asset.ProjectID)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	versions, err := s.svc.ListVersions(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}

	links, err := s.visibleLinks(r, id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}

	user, _ := currentUser(r)
	data := assetData{
		Links:       links,
		CanRender:   s.renderCfg.URL != "" && strings.EqualFold(path.Ext(asset.Path), ".blend"),
		Project:     project,
		Asset:       asset,
		FileName:    path.Base(asset.Path),
		Versions:    versions,
		HistoryNote: historyNote(asset.HeadVersion),
		CanRelease:  asset.Lock != nil && asset.Lock.UserID == user.ID,
		CanForce:    asset.Lock != nil && asset.Lock.UserID != user.ID && user.IsAdmin,
		Preview:     s.assetPreview(r.Context(), asset),
		Thumbs:      s.historyThumbs(r.Context(), asset, versions),
	}
	if a, err := s.svc.ProjectAccess(r.Context(), user.Actor(), asset.ProjectID); err == nil {
		data.Project.Access = a
		data.ReadOnly = !a.CanWrite()
	}
	if counts, err := s.svc.NoteCounts(r.Context(), asset.ProjectID); err == nil {
		data.Notes = counts[rules.FoldKey(asset.Path)]
	}
	s.render(w, r, status, "asset", pageData{Title: data.FileName, ActiveProject: asset.ProjectID, Error: errorMessage, Data: data})
}

// historyNote resume el historial.
func historyNote(head int64) string {
	return plural(int(head), "versión", "versiones") + "."
}

// assetAction ejecuta una acción de la ficha y vuelve a mostrarla. Si una regla la
// rechaza, muestra el motivo en la misma ficha.
func (s *Server) assetAction(w http.ResponseWriter, r *http.Request, done string, action func(id int64) error) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	if err := action(id); err != nil {
		var ruleErr *rules.Error
		if errors.As(err, &ruleErr) && ruleErr.Code != rules.CodeNotFound {
			s.renderAsset(w, r, statusForCode(ruleErr.Code), ruleErr.Message)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, done)
	target := "/assets/" + strconv.FormatInt(id, 10)
	// Mi cuenta libera bloqueos con este mismo formulario y pide volver allí.
	if next := r.PostForm.Get("next"); next != "" {
		target = localPath(next)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) webLock(w http.ResponseWriter, r *http.Request) {
	s.assetAction(w, r, "Bloqueado: solo tú puedes subir este archivo.", func(id int64) error {
		_, err := s.svc.Lock(r.Context(), webActor(r), id, false)
		return err
	})
}

func (s *Server) webUnlock(w http.ResponseWriter, r *http.Request) {
	s.assetAction(w, r, "Bloqueo liberado: otros ya pueden editarlo.", func(id int64) error {
		return s.svc.Unlock(r.Context(), webActor(r), id, r.PostForm.Get("force") == "1")
	})
}

func (s *Server) webRestore(w http.ResponseWriter, r *http.Request) {
	s.assetAction(w, r, "Versión "+chi.URLParam(r, "n")+" restaurada: ahora es la última.", func(id int64) error {
		number, err := pathID(r, "n")
		if err != nil {
			return err
		}
		base, err := parseSince(r.PostForm.Get("base_version"))
		if err != nil {
			return err
		}
		_, err = s.svc.Restore(r.Context(), webActor(r), id, number, base)
		return err
	})
}

type usersData struct {
	Summary         string
	Users           []vault.User
	FormUsername    string
	FormDisplayName string
	FormRole        string
	Roles           []roleOption
	// WhatsApp: el último mensaje a cada persona; nil si WhatsApp está apagado.
	WhatsApp map[int64]vault.WhatsAppState
	// HasSuper: ya hay un super admin (desde entonces, solo él nombra a otro).
	HasSuper bool
}

type roleOption struct{ Value, Label string }

var roleOptions = []roleOption{
	{vault.RoleModeler, vault.RoleLabel(vault.RoleModeler)},
	{vault.RoleDeveloper, vault.RoleLabel(vault.RoleDeveloper)},
	{vault.RoleAdmin, vault.RoleLabel(vault.RoleAdmin)},
}

func (s *Server) webUsers(w http.ResponseWriter, r *http.Request) {
	s.renderUsers(w, r, http.StatusOK, "", usersData{})
}

func (s *Server) renderUsers(w http.ResponseWriter, r *http.Request, status int, errorMessage string, data usersData) {
	users, err := s.svc.ListUsers(r.Context())
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	data.Users = users
	for _, u := range users {
		data.HasSuper = data.HasSuper || (u.IsSuper && u.IsActive)
	}
	data.Roles = roleOptions
	if s.svc.WhatsAppEnabled() {
		if data.WhatsApp, err = s.svc.WhatsAppLast(r.Context()); err != nil {
			s.webFail(w, r, err)
			return
		}
	}
	active, admins := 0, 0
	for _, u := range users {
		if u.IsActive {
			active++
			if u.IsAdmin {
				admins++
			}
		}
	}
	data.Summary = fmt.Sprintf("%s, %s.", plural(active, "cuenta activa", "cuentas activas"), plural(admins, "administrador", "administradores"))
	s.render(w, r, status, "users", pageData{Title: "Usuarios", Active: "users", Error: errorMessage, Data: data})
}

// userAction ejecuta una acción de administración y vuelve a la lista.
func (s *Server) userAction(w http.ResponseWriter, r *http.Request, keep usersData, done string, action func() error) {
	if err := action(); err != nil {
		var ruleErr *rules.Error
		if errors.As(err, &ruleErr) {
			s.renderUsers(w, r, statusForCode(ruleErr.Code), ruleErr.Message, keep)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, done)
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *Server) webCreateUser(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)
	in := vault.NewUserInput{
		Username:    r.PostForm.Get("username"),
		DisplayName: r.PostForm.Get("display_name"),
		Password:    r.PostForm.Get("password"),
		Role:        r.PostForm.Get("role"),
	}
	// La contraseña no se devuelve al formulario.
	keep := usersData{FormUsername: in.Username, FormDisplayName: in.DisplayName, FormRole: in.Role}
	s.userAction(w, r, keep, "Usuario creado.", func() error {
		_, err := s.svc.CreateUser(r.Context(), user.ID, in)
		return err
	})
}

func (s *Server) webSetActive(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)
	s.userAction(w, r, usersData{}, "Cuenta actualizada.", func() error {
		return s.svc.SetActive(r.Context(), user.ID, id, r.PostForm.Get("active") == "1")
	})
}

// webSetSuper nombra o quita a un super admin.
func (s *Server) webSetSuper(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)
	s.userAction(w, r, usersData{}, "Cuenta actualizada.", func() error {
		return s.svc.SetSuper(r.Context(), user.ID, id, r.PostForm.Get("on") == "1")
	})
}

func (s *Server) webUpdateUser(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	user, _ := currentUser(r)
	s.userAction(w, r, usersData{}, "Cuenta actualizada.", func() error {
		return s.svc.UpdateUser(r.Context(), user.ID, id, r.PostForm.Get("display_name"), r.PostForm.Get("role"), r.PostForm.Get("phone"))
	})
}

func (s *Server) webSetPassword(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PostForm.Get("user_id"), 10, 64)
	if err != nil {
		s.webFail(w, r, &rules.Error{Code: rules.CodeNotFound, Message: "El usuario no existe."})
		return
	}
	user, _ := currentUser(r)
	s.userAction(w, r, usersData{}, "Contraseña cambiada.", func() error {
		return s.svc.SetPassword(r.Context(), user.ID, id, r.PostForm.Get("password"))
	})
}
