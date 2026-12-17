package agent

import (
	"bytes"
	"errors"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"3d-vault/internal/auth"
	"3d-vault/internal/client"
	"3d-vault/internal/db"
	"3d-vault/internal/drive/drivetest"
	"3d-vault/internal/events"
	"3d-vault/internal/rules"
	"3d-vault/internal/server"
	"3d-vault/internal/vault"
)

const password = "contraseña-larga"

type testServer struct {
	url     string
	svc     *vault.Service
	project vault.Project
	admin   vault.User
	ana     vault.User
}

func newServer(t *testing.T, options ...func(*server.Config)) *testServer {
	t.Helper()
	ctx := t.Context()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	fake := drivetest.New()
	t.Cleanup(fake.Close)
	svc := vault.New(vault.Config{
		DB: database, Drive: fake.Client(), Folder: "carpeta-3dvault", Hub: events.NewHub(),
		MaxFileSize: 1 << 30, Argon: auth.Params{Memory: 1024, Time: 1, Threads: 1},
	})
	cfg := server.Config{
		Service: svc, Sessions: auth.NewSessions([]byte("secreto-de-prueba-suficientemente-largo"), time.Hour),
		Limiter: auth.NewLimiter(), Logger: slog.New(slog.DiscardHandler), InsecureCookies: true,
	}
	for _, o := range options {
		o(&cfg)
	}
	handler, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	admin, err := svc.CreateUser(ctx, 0, vault.NewUserInput{Username: "juan", DisplayName: "Juan", Password: password, Role: vault.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	ana, err := svc.CreateUser(ctx, admin.ID, vault.NewUserInput{Username: "ana", DisplayName: "Ana", Password: password})
	if err != nil {
		t.Fatal(err)
	}
	project, err := svc.CreateProject(ctx, rules.Actor{UserID: admin.ID, IsAdmin: true}, "Mina", "")
	if err != nil {
		t.Fatal(err)
	}
	return &testServer{url: srv.URL, svc: svc, project: project, admin: admin, ana: ana}
}

// pc es una PC con su motor, conectada y con el proyecto elegido.
type pc struct {
	t    *testing.T
	e    *Engine
	root string
}

func newPC(t *testing.T, s *testServer, user string) *pc {
	t.Helper()
	ctx := t.Context()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "agente.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e := NewEngine(Options{Store: store, StableFor: time.Nanosecond, FreeSpace: func(string) (uint64, error) { return 1 << 40, nil }})
	if err := e.Connect(ctx, s.url, user, password); err != nil {
		t.Fatalf("Connect %s: %v", user, err)
	}
	root := filepath.Join(t.TempDir(), "3D-Vault")
	if err := e.SetRoot(ctx, root); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RefreshProjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.SetProjectSelection(ctx, []int64{s.project.ID}); err != nil {
		t.Fatal(err)
	}
	p := &pc{t: t, e: e, root: root}
	p.sync()
	return p
}

func (p *pc) path(rel string) string { return filepath.Join(p.root, "Mina", filepath.FromSlash(rel)) }

func (p *pc) sync() {
	p.t.Helper()
	if err := p.e.SyncNow(p.t.Context()); err != nil {
		p.t.Fatalf("SyncNow: %v", err)
	}
}

func (p *pc) write(rel string, data []byte) {
	p.t.Helper()
	target := p.path(rel)
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		p.t.Fatal(err)
	}
	_ = os.Chmod(target, 0o644) // los archivos sin bloquear quedan de solo lectura
	if err := os.WriteFile(target, data, 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pc) read(rel string) []byte {
	p.t.Helper()
	data, err := os.ReadFile(p.path(rel))
	if err != nil {
		p.t.Fatal(err)
	}
	return data
}

func (p *pc) file(rel string) FileView {
	p.t.Helper()
	files, err := p.e.Files(p.t.Context())
	if err != nil {
		p.t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == rel {
			return f
		}
	}
	p.t.Fatalf("%s no aparece en la lista de archivos", rel)
	return FileView{}
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// Dos PCs contra el servidor real con el Drive falso: lo que una sube le llega a la
// otra, y nada local se pierde ni se propaga sin que el usuario lo pida.
func TestTwoPCs(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	a := newPC(t, s, "juan")
	b := newPC(t, s, "ana")
	const model = "modelos/camion.blend"

	v1 := random(300_000)
	a.write(model, v1)
	a.sync()
	news := a.e.NewFiles()
	if len(news) != 1 || news[0].Path != model {
		t.Fatalf("archivos nuevos = %+v", news)
	}
	added, err := a.e.AddNew(ctx, s.project.ID, model, "Primera versión")
	if err != nil {
		t.Fatalf("AddNew: %v", err)
	}
	id := added.Asset.ID

	t.Run("la otra PC lo recibe", func(t *testing.T) {
		b.sync()
		if !bytes.Equal(b.read(model), v1) {
			t.Fatal("B no tiene el mismo contenido")
		}
	})

	t.Run("una carpeta vacía creada en la web aparece en las PCs", func(t *testing.T) {
		if _, _, err := s.svc.CreateFolder(ctx, rules.Actor{UserID: s.admin.ID, IsAdmin: true}, s.project.ID, "texturas"); err != nil {
			t.Fatal(err)
		}
		b.sync()
		if info, err := os.Stat(b.path("texturas")); err != nil || !info.IsDir() {
			t.Fatalf("falta la carpeta texturas en B: %v", err)
		}
	})

	v2 := random(310_000)
	t.Run("bloquear, cambiar y subir", func(t *testing.T) {
		if _, err := b.e.Lock(ctx, id, false); err != nil {
			t.Fatalf("Lock: %v", err)
		}
		b.write(model, v2)
		b.sync()
		if got := b.file(model).Status; got != StatusChanged {
			t.Fatalf("estado = %q, quiero %q", got, StatusChanged)
		}
		res, err := b.e.Upload(ctx, id, "Ruedas", true)
		if err != nil {
			t.Fatalf("Upload: %v", err)
		}
		if res.Version.Number != 2 {
			t.Fatalf("versión = %d", res.Version.Number)
		}
		a.sync()
		if !bytes.Equal(a.read(model), v2) {
			t.Fatal("A no recibió la v2")
		}
	})

	t.Run("un cambio sin subir no se pisa: queda como copia de conflicto", func(t *testing.T) {
		mine := random(1000)
		a.write(model, mine)
		v3 := random(320_000)
		if _, err := b.e.Lock(ctx, id, false); err != nil {
			t.Fatal(err)
		}
		b.write(model, v3)
		if _, err := b.e.Upload(ctx, id, "Chasis", true); err != nil {
			t.Fatal(err)
		}
		a.sync()
		if !bytes.Equal(a.read(model), v3) {
			t.Fatal("A no recibió la v3")
		}
		copies, _ := filepath.Glob(a.path("modelos/camion.conflicto-*.blend"))
		if len(copies) != 1 {
			t.Fatalf("copias de conflicto = %v", copies)
		}
		if data, _ := os.ReadFile(copies[0]); !bytes.Equal(data, mine) {
			t.Fatal("la copia de conflicto no tiene el trabajo de A")
		}
	})

	t.Run("un borrado local queda pendiente y no llega al servidor", func(t *testing.T) {
		if err := os.Remove(b.path(model)); err != nil {
			t.Fatal(err)
		}
		b.sync()
		if got := b.file(model).Status; got != StatusMissing {
			t.Fatalf("estado = %q, quiero %q", got, StatusMissing)
		}
		a.sync()
		if _, err := os.Stat(a.path(model)); err != nil {
			t.Fatal("el borrado de B llegó a A sin confirmarlo")
		}
		if err := b.e.RecoverMissing(ctx, id); err != nil {
			t.Fatal(err)
		}
		if b.file(model).Status != StatusSynced {
			t.Fatal("Recuperar no lo volvió a bajar")
		}
	})

	t.Run("cambiar a una carpeta nueva cuando la anterior ya no existe baja todo sin marcar borrados", func(t *testing.T) {
		if err := os.RemoveAll(a.root); err != nil {
			t.Fatal(err)
		}
		a.root = filepath.Join(t.TempDir(), "Otra")
		if err := a.e.SetRoot(ctx, a.root); err != nil {
			t.Fatal(err)
		}
		a.sync()
		if got := a.file(model).Status; got != StatusSynced {
			t.Fatalf("estado = %q, quiero %q", got, StatusSynced)
		}
		if len(a.read(model)) == 0 {
			t.Fatal("no se bajó el archivo")
		}
	})

	t.Run("cambiar a una carpeta nueva mueve lo que había", func(t *testing.T) {
		old := a.root
		a.root = filepath.Join(t.TempDir(), "Movida")
		if err := a.e.SetRoot(ctx, a.root); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(old); err == nil {
			t.Fatal("la carpeta anterior sigue ahí")
		}
		a.sync()
		if got := a.file(model).Status; got != StatusSynced {
			t.Fatalf("estado = %q", got)
		}
	})

	// La carpeta anterior de a ya no está: la borró el subtest que la creó.
	t.Run("usar una carpeta que ya tiene archivos: lo igual se adopta y lo distinto queda como copia", func(t *testing.T) {
		current := b.read(model)
		for _, tc := range []struct {
			name   string
			data   []byte
			copies int
		}{{"igual", current, 0}, {"distinto", random(1000), 1}} {
			a.root = filepath.Join(t.TempDir(), tc.name)
			a.write(model, tc.data)
			if err := a.e.SetRoot(ctx, a.root); err != nil {
				t.Fatal(err)
			}
			a.sync()
			if got := a.file(model).Status; got != StatusSynced {
				t.Fatalf("%s: estado = %q, quiero %q", tc.name, got, StatusSynced)
			}
			if !bytes.Equal(a.read(model), current) {
				t.Fatalf("%s: el contenido no es el del servidor", tc.name)
			}
			copies, err := filepath.Glob(filepath.Join(a.root, "Mina", "modelos", "camion.conflicto-*"))
			if err != nil || len(copies) != tc.copies {
				t.Fatalf("%s: copias = %v, %v", tc.name, copies, err)
			}
			if err := os.RemoveAll(a.root); err != nil {
				t.Fatal(err)
			}
		}
	})

	if st := b.e.CurrentStatus(ctx); strings.Contains(st.Message, "problema") {
		t.Fatalf("estado de B: %+v", st)
	}

	t.Run("el código de Blender lleva la identidad de la app y un token que funciona", func(t *testing.T) {
		code, err := a.e.BlenderCode(ctx)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "3DV1:"))
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ S, T, C, N string }
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		cfg, _ := a.e.Config(ctx)
		if got.S != cfg.Server || got.C != cfg.ClientID || got.N != cfg.ClientName || got.T == "" || got.T == cfg.Token {
			t.Fatalf("código = %+v", got)
		}
		blender := client.New(client.Config{Server: got.S, Token: got.T, ClientID: got.C, ClientName: got.N})
		if _, err := blender.Projects(ctx); err != nil {
			t.Fatalf("el token de Blender no funciona: %v", err)
		}
	})

	t.Run("una cuenta desactivada deja de sincronizar y se le pide entrar de nuevo", func(t *testing.T) {
		if err := s.svc.SetActive(ctx, s.admin.ID, s.ana.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := b.e.SyncNow(ctx); err == nil {
			t.Fatal("una cuenta desactivada sigue sincronizando")
		}
		cfg, err := b.e.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Connected() {
			t.Fatal("la app sigue con la sesión: no pedirá entrar de nuevo")
		}
		if _, err := os.Stat(b.path(model)); err != nil {
			t.Fatal("los archivos de la PC no deben tocarse")
		}
	})

	if st := a.e.CurrentStatus(ctx); st.State == StateError {
		t.Fatalf("estado de A: %+v", st)
	}
}

// Un proyecto borrado en la web desaparece de la app sin tocar su carpeta, y si se
// recupera vuelve sin elegir y adopta lo que ya estaba en el disco.
func TestDeletedProjectLeavesTheApp(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	a := newPC(t, s, "juan")
	const model = "camion.blend"
	data := random(50_000)
	a.write(model, data)
	a.sync()
	if _, err := a.e.AddNew(ctx, s.project.ID, model, "Primera versión"); err != nil {
		t.Fatal(err)
	}
	a.write("sin-subir.blend", data)
	a.sync()

	admin := rules.Actor{UserID: s.admin.ID, IsAdmin: true}
	if err := s.svc.DeleteProject(ctx, admin, s.project.ID); err != nil {
		t.Fatal(err)
	}
	a.sync()
	projects, err := a.e.Projects(ctx)
	if err != nil || len(projects) != 0 {
		t.Fatalf("proyectos = %+v, %v", projects, err)
	}
	if news := a.e.NewFiles(); len(news) != 0 {
		t.Fatalf("quedan archivos nuevos de un proyecto borrado: %+v", news)
	}
	if !bytes.Equal(a.read(model), data) || !bytes.Equal(a.read("sin-subir.blend"), data) {
		t.Fatal("la carpeta local no debe cambiar")
	}

	if err := s.svc.RestoreProject(ctx, admin, s.project.ID); err != nil {
		t.Fatal(err)
	}
	a.sync()
	if projects, _ = a.e.Projects(ctx); len(projects) != 1 || projects[0].Selected {
		t.Fatalf("proyectos tras recuperar = %+v", projects)
	}
	if err := a.e.SetProjectSelection(ctx, []int64{s.project.ID}); err != nil {
		t.Fatal(err)
	}
	a.sync()
	if f := a.file(model); f.Status != StatusSynced {
		t.Fatalf("archivo adoptado = %+v", f)
	}
	if conflicts, _ := a.e.Conflicts(ctx); len(conflicts) != 0 {
		t.Fatalf("conflictos = %+v", conflicts)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// El avance cuenta también lo que ya estaba en el disco, como al pasar de la web a
// la app: si no, el porcentaje nunca llegaría al final.
func TestProgressCountsWhatWasAlreadyThere(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	a := newPC(t, s, "juan")
	here, missing := random(40_000), random(60_000)
	for _, f := range []struct {
		path string
		data []byte
	}{{"a-ya-esta.blend", here}, {"b-falta.blend", missing}} {
		a.write(f.path, f.data)
		if _, err := a.e.AddNew(ctx, s.project.ID, f.path, "Primera versión"); err != nil {
			t.Fatal(err)
		}
	}

	b := newPC(t, s, "ana")
	if err := b.e.store.ForgetFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b.path("b-falta.blend")); err != nil {
		t.Fatal(err)
	}
	var seen Status
	b.e.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/download") {
			seen = b.e.CurrentStatus(ctx)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	b.sync()
	if seen.DoneBytes != 40_000 || seen.TotalBytes != 100_000 || seen.State != StateTransfer {
		t.Fatalf("al empezar a bajar = %+v", seen)
	}
	if !bytes.Equal(b.read("b-falta.blend"), missing) {
		t.Fatal("no se bajó lo que faltaba")
	}
	if end := b.e.CurrentStatus(ctx); end.TotalBytes != 0 || end.DoneBytes != 0 {
		t.Fatalf("al terminar = %+v", end)
	}
}

// Una carpeta sin marcar se queda en el servidor: lo que ya estaba se quita de la
// PC salvo el trabajo sin subir, sin conflictos ni avisos de borrado.
func TestExcludedFoldersStayOnServer(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	a := newPC(t, s, "juan")
	files := map[string][]byte{"Render/final.blend": random(30_000), "Render/sub/editado.blend": random(20_000), "Render/bloqueado.blend": random(15_000), "Escenas/e.blend": random(10_000)}
	for path, data := range files {
		a.write(path, data)
		if _, err := a.e.AddNew(ctx, s.project.ID, path, "Primera versión"); err != nil {
			t.Fatal(err)
		}
	}
	b := newPC(t, s, "ana")
	b.write("Render/sub/editado.blend", []byte("trabajo sin subir"))
	b.sync()
	if _, err := b.e.Lock(ctx, b.file("Render/bloqueado.blend").AssetID, false); err != nil {
		t.Fatal(err)
	}

	if err := b.e.SetExcluded(ctx, s.project.ID, []string{"render"}); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if _, err := os.Stat(b.path("Render/final.blend")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("final.blend sigue en la PC: %v", err)
	}
	if string(b.read("Render/sub/editado.blend")) != "trabajo sin subir" || b.file("Render/sub/editado.blend").Status != StatusChanged {
		t.Fatal("el trabajo sin subir no debe tocarse")
	}
	if !bytes.Equal(b.read("Render/bloqueado.blend"), files["Render/bloqueado.blend"]) || !b.file("Render/bloqueado.blend").LockedHere {
		t.Fatal("lo bloqueado aquí debe quedarse")
	}
	views, _ := b.e.Files(ctx)
	for _, f := range views {
		if f.Path == "Render/final.blend" || f.Status == StatusMissing {
			t.Fatalf("archivo que no debería verse: %+v", f)
		}
	}
	if news := b.e.NewFiles(); len(news) != 0 {
		t.Fatalf("archivos nuevos = %+v", news)
	}
	if conflicts, _ := b.e.Conflicts(ctx); len(conflicts) != 0 {
		t.Fatalf("conflictos = %+v", conflicts)
	}

	for path, n := range map[string]int{"Render/nuevo.blend": 5_000, "Escenas/otra.blend": 7_000} {
		a.write(path, random(n))
		if _, err := a.e.AddNew(ctx, s.project.ID, path, "Otra"); err != nil {
			t.Fatal(err)
		}
	}
	var seen Status
	b.e.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/download") {
			seen = b.e.CurrentStatus(ctx)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	b.sync()
	if seen.TotalBytes != 7_000 {
		t.Fatalf("el avance debe contar solo lo que se baja: %+v", seen)
	}
	if _, err := os.Stat(b.path("Render/nuevo.blend")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("se bajó un archivo de una carpeta sin marcar")
	}
	if p, _ := b.e.Projects(ctx); len(p) != 1 || len(p[0].Excluded) != 1 || p[0].Dir != filepath.Join(b.root, "Mina") {
		t.Fatalf("proyecto = %+v", p)
	}

	if err := b.e.SetExcluded(ctx, s.project.ID, nil); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if !bytes.Equal(b.read("Render/final.blend"), files["Render/final.blend"]) || len(b.read("Render/nuevo.blend")) != 5_000 {
		t.Fatal("al volver a marcar la carpeta no se bajó")
	}
}

// Mientras se sube, el panel sabe qué archivo es, cuánto lleva y su lugar en la
// tanda; al terminar no queda nada.
func TestUploadShowsFileAndProgress(t *testing.T) {
	ctx := t.Context()
	s := newServer(t)
	a := newPC(t, s, "juan")
	data := random(50_000)
	a.write("Escenas/camion.blend", data)
	var seen []Status
	a.e.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			seen = append(seen, a.e.CurrentStatus(ctx))
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	a.e.UploadBatch(2, 3)
	if _, err := a.e.AddNew(ctx, s.project.ID, "Escenas/camion.blend", "Primera versión"); err != nil {
		t.Fatal(err)
	}
	a.e.UploadBatch(0, 0)
	if len(seen) == 0 {
		t.Fatal("la subida no pasó por el transporte de la app")
	}
	if st := seen[0]; st.UploadFile != "Escenas/camion.blend" || st.UploadIndex != 2 || st.UploadCount != 3 || st.TotalBytes != 50_000 || st.State != StateTransfer {
		t.Fatalf("durante la subida = %+v", st)
	}
	if end := a.e.CurrentStatus(ctx); end.UploadFile != "" || end.UploadCount != 0 || end.TotalBytes != 0 {
		t.Fatalf("al terminar = %+v", end)
	}
}
