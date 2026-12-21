// Package desktop es la ventana de la app de escritorio: una página local, en
// 127.0.0.1, que maneja el motor de sincronización. Solo la abre quien conoce el
// secreto de este arranque, que la app pasa al abrir la ventana.
package desktop

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"3d-vault/internal/agent"
	"3d-vault/internal/client"
	"3d-vault/internal/rules"
	"3d-vault/web"
)

const keyCookie = "3dv_local"

// Options configura la página local.
type Options struct {
	Engine *agent.Engine
	// Origin es http://127.0.0.1:puerto: lo único que se acepta en Host y Origin.
	Origin string
	// Secret identifica esta ventana. Sin él, ninguna página de internet ni otro
	// programa puede usar la API, aunque sepa el puerto.
	Secret string
	// DefaultServer se propone en la pantalla de entrada.
	DefaultServer string
	// DefaultRoot es la carpeta que se usa si el usuario no elige otra.
	DefaultRoot string
	Version     string
	// Quit cierra la app (menú y actualización).
	Quit   func()
	Logger *slog.Logger
}

type handler struct {
	Options
	mux *http.ServeMux
}

// New devuelve el handler de la página local.
func New(o Options) http.Handler {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	h := &handler{Options: o, mux: http.NewServeMux()}
	static, _ := fs.Sub(web.Files, "server/static")
	ui, _ := fs.Sub(uiFiles, "ui")
	h.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	h.mux.Handle("GET /ui/", http.StripPrefix("/ui/", http.FileServerFS(ui)))
	h.mux.HandleFunc("GET /{$}", h.index)
	h.mux.HandleFunc("GET /api/state", h.state)
	for name, fn := range map[string]func(context.Context, request) (any, error){
		"connect": h.connect, "root": h.root, "projects": h.projects, "refresh": h.refresh,
		"sync": h.sync, "pause": h.pause, "lock": h.lock, "unlock": h.unlock, "upload": h.upload,
		"recover": h.recover, "delete": h.delete, "move": h.move, "open": h.open, "dismiss": h.dismiss,
		"versions": h.versions, "savecopy": h.savecopy, "restore": h.restore, "askunlock": h.askunlock,
		"autostart": h.autostart, "quit": h.quit, "blender": h.blender, "seen": h.seen, "server": h.server,
		"folders": h.folders, "exclude": h.exclude, "create": h.create, "relocate": h.relocate,
	} {
		h.mux.HandleFunc("POST /api/"+name, h.action(fn))
	}
	return h
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Host fijo: una web que apunte su dominio a 127.0.0.1 no llega a la API.
	if "http://"+r.Host != h.Origin {
		http.Error(w, "host no válido", http.StatusMisdirectedRequest)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if strings.HasPrefix(r.URL.Path, "/api/") && !h.allowed(r) {
		http.Error(w, "sin permiso", http.StatusForbidden)
		return
	}
	h.mux.ServeHTTP(w, r)
}

func (h *handler) allowed(r *http.Request) bool {
	key := r.Header.Get("X-Local-Key")
	if c, err := r.Cookie(keyCookie); err == nil {
		key = c.Value
	}
	if subtle.ConstantTimeCompare([]byte(key), []byte(h.Secret)) != 1 {
		return false
	}
	if r.Method == http.MethodPost {
		// Un navegador siempre manda Origin en un POST; otro programa con el secreto
		// (la versión nueva que pide cerrar esta) no lo manda.
		if o := r.Header.Get("Origin"); o != "" && o != h.Origin {
			return false
		}
	}
	return true
}

// index entra con el secreto de la URL, lo deja en una cookie y lo quita de la
// barra de direcciones.
func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	if k := r.URL.Query().Get("k"); k != "" {
		if subtle.ConstantTimeCompare([]byte(k), []byte(h.Secret)) != 1 {
			http.Error(w, "enlace caducado: abre 3D-Vault desde su acceso directo", http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: keyCookie, Value: k, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if c, err := r.Cookie(keyCookie); err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(h.Secret)) != 1 {
		http.Error(w, "abre 3D-Vault desde su acceso directo", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFileFS(w, r, uiFiles, "ui/index.html")
}

// stateView es todo lo que muestra la ventana. Se pide cada segundo y medio.
type stateView struct {
	Connected     bool
	DisplayName   string
	Server        string
	DefaultServer string
	Root          string
	Paused        bool
	Version       string
	Autostart     *bool
	Status        agent.Status
	Projects      []agent.Project
	Files         []agent.FileView
	NewFiles      []agent.NewFile
	Conflicts     []agent.Conflict
	Notices       []client.Notice
}

func (h *handler) state(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := h.Engine.Config(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	v := stateView{
		Connected: cfg.Connected(), DisplayName: cfg.DisplayName, Server: cfg.Server, DefaultServer: h.DefaultServer,
		Root: cfg.Root, Paused: cfg.Paused, Version: h.Version, Status: h.Engine.CurrentStatus(ctx), NewFiles: h.Engine.NewFiles(),
	}
	if agent.AutostartSupported() {
		on, _ := agent.AutostartEnabled()
		v.Autostart = &on
	}
	v.Projects, _ = h.Engine.Projects(ctx)
	v.Files, _ = h.Engine.Files(ctx)
	v.Conflicts, _ = h.Engine.Conflicts(ctx)
	v.Notices = h.Engine.Notices()
	writeJSON(w, http.StatusOK, v)
}

// request es el cuerpo de cualquier acción; cada una usa sus campos.
type request struct {
	Server, Username, Password, Root, Comment, Path, NewPath, Name, Method string
	AssetID, ProjectID, ConflictID, Number, ToProjectID                    int64
	Body                                                                   json.RawMessage
	Selected                                                               []int64
	Folders                                                                []string
	Items                                                                  []uploadItem
	Paused, Takeover, Release, Enabled                                     bool
}

type uploadItem struct {
	AssetID   int64
	ProjectID int64
	Path      string
}

func (h *handler) action(fn func(context.Context, request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "petición no válida"})
			return
		}
		// Cerrar la ventana a mitad de una subida no debe cortarla.
		out, err := fn(context.WithoutCancel(r.Context()), req)
		if err != nil {
			h.Logger.WarnContext(r.Context(), "acción fallida", slog.String("ruta", r.URL.Path), slog.Any("error", err))
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": message(err)})
			return
		}
		if out == nil {
			out = map[string]bool{"ok": true}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// message traduce un error a algo que un modelador entienda.
func message(err error) string {
	var re *rules.Error
	switch {
	case errors.As(err, &re):
		return re.Message
	case client.IsUnauthorized(err):
		return "Usuario o contraseña incorrectos, o la cuenta está desactivada."
	}
	return err.Error()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *handler) connect(ctx context.Context, req request) (any, error) {
	server := req.Server
	if strings.TrimSpace(server) == "" {
		server = h.DefaultServer
	}
	if err := h.Engine.Connect(ctx, server, strings.TrimSpace(req.Username), req.Password); err != nil {
		return nil, err
	}
	if cfg, err := h.Engine.Config(ctx); err == nil && cfg.Root == "" {
		if err := h.Engine.SetRoot(ctx, h.DefaultRoot); err != nil {
			return nil, err
		}
	}
	_, err := h.Engine.RefreshProjects(ctx)
	return nil, err
}

func (h *handler) root(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.SetRoot(ctx, req.Root)
}

func (h *handler) refresh(ctx context.Context, _ request) (any, error) {
	_, err := h.Engine.RefreshProjects(ctx)
	return nil, err
}

func (h *handler) projects(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.SetProjectSelection(ctx, req.Selected)
}

func (h *handler) sync(ctx context.Context, _ request) (any, error) {
	if _, err := h.Engine.RefreshProjects(ctx); err != nil {
		return nil, err
	}
	return nil, h.Engine.SyncNow(ctx)
}

func (h *handler) pause(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.SetPaused(ctx, req.Paused)
}

func (h *handler) lock(ctx context.Context, req request) (any, error) {
	return h.Engine.Lock(ctx, req.AssetID, req.Takeover)
}

func (h *handler) unlock(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.Unlock(ctx, req.AssetID)
}

func (h *handler) recover(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.RecoverMissing(ctx, req.AssetID)
}

func (h *handler) delete(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.DeleteOnServer(ctx, req.AssetID)
}

func (h *handler) move(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.MoveOnServer(ctx, req.AssetID, req.NewPath)
}

func (h *handler) relocate(ctx context.Context, req request) (any, error) {
	name, err := h.Engine.MoveNewFile(ctx, req.ProjectID, req.Path, req.ToProjectID)
	return map[string]string{"name": name}, err
}

func (h *handler) dismiss(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.DismissConflict(ctx, req.ConflictID)
}

// serverPaths es lo de la API del servidor que la ventana pide tal cual: las
// solicitudes, quién soy y a quién se le puede asignar. Los permisos los pone el servidor.
var serverPaths = regexp.MustCompile(`^/api/(requests(/[0-9]+)?|requests\?ver=(mias|libres|pedidas)|people|me)$`)

// server pasa una petición de la ventana al servidor con la sesión de esta PC.
func (h *handler) server(ctx context.Context, req request) (any, error) {
	if (req.Method != http.MethodGet && req.Method != http.MethodPost) || !serverPaths.MatchString(req.Path) {
		return nil, errors.New("petición no válida")
	}
	c, err := h.Engine.Client(ctx)
	if err != nil {
		return nil, err
	}
	var in any
	if len(req.Body) > 0 {
		in = req.Body
	}
	var out json.RawMessage
	if err := c.Call(ctx, req.Method, req.Path, in, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *handler) seen(ctx context.Context, _ request) (any, error) {
	return nil, h.Engine.MarkNoticesSeen(ctx)
}

func (h *handler) askunlock(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.RequestUnlock(ctx, req.AssetID)
}

func (h *handler) versions(ctx context.Context, req request) (any, error) {
	return h.Engine.Versions(ctx, req.AssetID)
}

func (h *handler) savecopy(ctx context.Context, req request) (any, error) {
	name, err := h.Engine.SaveVersion(ctx, req.AssetID, req.Number)
	return map[string]string{"name": name}, err
}

func (h *handler) restore(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.Restore(ctx, req.AssetID, req.Number)
}

// folders devuelve lo que hay en el servidor de un proyecto y las carpetas que esta
// PC no sincroniza, para elegirlas.
func (h *handler) folders(ctx context.Context, req request) (any, error) {
	snap, err := h.Engine.ProjectSnapshot(ctx, req.ProjectID)
	if err != nil {
		return nil, err
	}
	projects, err := h.Engine.Projects(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(projects, func(p agent.Project) bool { return p.ID == req.ProjectID })
	if i < 0 {
		return nil, errors.New("ese proyecto ya no está en la lista")
	}
	return map[string]any{"snapshot": snap, "excluded": projects[i].Excluded}, nil
}

func (h *handler) exclude(ctx context.Context, req request) (any, error) {
	return nil, h.Engine.SetExcluded(ctx, req.ProjectID, req.Folders)
}

func (h *handler) create(ctx context.Context, req request) (any, error) {
	return h.Engine.CreateProject(ctx, req.Name)
}

func (h *handler) autostart(_ context.Context, req request) (any, error) {
	return nil, agent.SetAutostart(req.Enabled)
}

func (h *handler) blender(ctx context.Context, _ request) (any, error) {
	code, err := h.Engine.BlenderCode(ctx)
	return map[string]string{"code": code}, err
}

func (h *handler) quit(context.Context, request) (any, error) {
	if h.Quit != nil {
		time.AfterFunc(200*time.Millisecond, h.Quit)
	}
	return nil, nil
}

// open abre en el Explorador la carpeta raíz, la de un proyecto o la de un archivo.
// Solo dentro de la carpeta de 3D-Vault.
func (h *handler) open(ctx context.Context, req request) (any, error) {
	cfg, err := h.Engine.Config(ctx)
	if err != nil {
		return nil, err
	}
	target := cfg.Root
	if req.Path == "" {
		// Aún sin proyectos la carpeta no existe: se crea al pedir abrirla.
		if err := os.MkdirAll(target, 0o750); err != nil {
			return nil, err
		}
	}
	if req.Path != "" {
		rel := filepath.FromSlash(req.Path)
		if !filepath.IsLocal(rel) {
			return nil, errors.New("ruta no válida")
		}
		target = filepath.Join(cfg.Root, rel)
		if info, err := os.Stat(target); err != nil || !info.IsDir() {
			target = filepath.Dir(target)
		}
	}
	return nil, agent.OpenFolder(target)
}

// upload sube varios archivos con un mismo comentario, como un commit. Un archivo
// cambiado se bloquea antes si hace falta; uno nuevo se agrega. Cada archivo da su
// propio resultado: un fallo no frena a los demás.
func (h *handler) upload(ctx context.Context, req request) (any, error) {
	if _, err := rules.CheckComment(req.Comment); err != nil {
		return nil, err
	}
	files, err := h.Engine.Files(ctx)
	if err != nil {
		return nil, err
	}
	type result struct {
		Path    string
		Version int64
		Error   string
	}
	out := make([]result, 0, len(req.Items))
	defer h.Engine.UploadBatch(0, 0)
	for n, it := range req.Items {
		h.Engine.UploadBatch(n+1, len(req.Items))
		res := result{Path: it.Path}
		var err error
		if it.AssetID == 0 {
			cr, e := h.Engine.AddNew(ctx, it.ProjectID, it.Path, req.Comment)
			res.Version, err = cr.Version.Number, e
		} else {
			i := slices.IndexFunc(files, func(f agent.FileView) bool { return f.AssetID == it.AssetID })
			if i < 0 {
				err = errors.New("este archivo ya no está en la lista")
			} else {
				f := files[i]
				res.Path = f.Path
				release := req.Release
				if !f.LockedHere {
					if _, err = h.Engine.Lock(ctx, f.AssetID, false); err == nil {
						release = true // lo bloqueó la subida: lo libera ella
					}
				}
				if err == nil {
					cr, e := h.Engine.Upload(ctx, f.AssetID, req.Comment, release)
					res.Version, err = cr.Version.Number, e
				}
			}
		}
		if err != nil {
			res.Error = message(err)
		}
		out = append(out, res)
	}
	return out, nil
}
