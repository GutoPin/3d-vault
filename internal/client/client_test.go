package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"3d-vault/internal/auth"
	"3d-vault/internal/db"
	"3d-vault/internal/drive/drivetest"
	"3d-vault/internal/events"
	"3d-vault/internal/rules"
	"3d-vault/internal/server"
	"3d-vault/internal/vault"
)

const (
	testPassword = "contraseña-larga"
	remotePath   = "modelos/camión.blend"
)

// counters cuenta el tráfico de datos de verdad: piezas subidas a Drive y
// descargas desde el servidor.
type counters struct {
	puts atomic.Int64
	gets atomic.Int64
}

func (c *counters) reset() {
	c.puts.Store(0)
	c.gets.Store(0)
}

// counting cuenta las peticiones de datos y deja pasar todo.
func (c *counters) counting(next http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case isDrivePiece(r):
			c.puts.Add(1)
		case isDownload(r):
			c.gets.Add(1)
		}
		return next.RoundTrip(r)
	})
}

func isDrivePiece(r *http.Request) bool {
	return r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/upload/session/")
}

func isDownload(r *http.Request) bool {
	return strings.HasSuffix(r.URL.Path, "/download")
}

type env struct {
	t       *testing.T
	ctx     context.Context
	url     string
	svc     *vault.Service
	drive   *drivetest.Server
	traffic *counters
	token   string
	project vault.Project
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()

	database, err := db.Open(ctx, filepath.Join(dir, "vault.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	fake := drivetest.New()
	t.Cleanup(fake.Close)

	svc := vault.New(vault.Config{
		DB: database, Drive: fake.Client(), Folder: "carpeta-3dvault", Hub: events.NewHub(),
		MaxFileSize: 1 << 30, Argon: auth.Params{Memory: 1024, Time: 1, Threads: 1},
	})
	handler, err := server.New(server.Config{
		Service:         svc,
		Sessions:        auth.NewSessions([]byte("secreto-de-prueba-suficientemente-largo"), time.Hour),
		Limiter:         auth.NewLimiter(),
		Logger:          slog.New(slog.DiscardHandler),
		InsecureCookies: true,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	user, err := svc.CreateUser(ctx, 0, vault.NewUserInput{Username: "juan", DisplayName: "Juan", Password: testPassword})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	_, token, err := svc.CreateToken(ctx, user.ID, "PC")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	project, err := svc.CreateProject(ctx, rules.Actor{UserID: user.ID}, "Mina", "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return &env{t: t, ctx: ctx, url: srv.URL, svc: svc, drive: fake, traffic: &counters{}, token: token, project: project}
}

// client crea un cliente cuyo tráfico pasa por transport (o la red normal) y se cuenta.
func (e *env) client(transport http.RoundTripper) *Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return New(Config{
		Server:     e.url,
		Token:      e.token,
		ClientID:   "pc-1",
		ClientName: "PC de Juan",
		HTTP:       &http.Client{Transport: e.traffic.counting(transport)},
		RetryDelay: time.Millisecond,
	})
}

func randomBytes(t *testing.T, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "camion.blend")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *env) push(c *Client, data []byte, comment string) PushResult {
	e.t.Helper()
	result, err := c.Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: writeFile(e.t, data), Comment: comment})
	if err != nil {
		e.t.Fatalf("Push: %v", err)
	}
	return result
}

func (e *env) pull(c *Client, dst string, overwrite bool) (PullResult, error) {
	return c.Pull(e.ctx, PullInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: dst, Overwrite: overwrite})
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestLogin(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)
	token, user, err := c.Login(e.ctx, "juan", testPassword, "PC de Juan")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if token == "" || user.Username != "juan" {
		t.Fatalf("Login = %q, %+v", token, user)
	}

	_, _, err = c.Login(e.ctx, "juan", "incorrecta", "PC")
	var serverErr *ServerError
	if !errors.As(err, &serverErr) || serverErr.Status != http.StatusUnauthorized {
		t.Fatalf("Login = %v", err)
	}
}

// Un contenido se sube a Drive una sola vez, aunque lo usen varios archivos o versiones.
func TestPushUploadsContentOnce(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)
	data := randomBytes(t, 8<<20)

	first := e.push(c, data, "Primera versión")
	if first.Commit.Version.Number != 1 || first.UploadedBytes != first.TotalBytes || first.TotalBytes != int64(len(data)) {
		t.Fatalf("primera = %+v", first)
	}
	if e.traffic.puts.Load() == 0 {
		t.Fatal("la primera subida debe ir a Drive")
	}

	// Sin cambios: nada viaja y no se crea versión.
	e.traffic.reset()
	same := e.push(c, data, "Sin cambios")
	if !same.Commit.NoChanges || same.UploadedBytes != 0 || e.traffic.puts.Load() != 0 {
		t.Fatalf("sin cambios = %+v, piezas = %d", same, e.traffic.puts.Load())
	}

	// Una edición crea versión; volver al contenido anterior no sube nada.
	edited := randomBytes(t, 8<<20)
	if second := e.push(c, edited, "Ajuste"); second.Commit.Version.Number != 2 || second.UploadedBytes != second.TotalBytes {
		t.Fatalf("segunda = %+v", second)
	}
	e.traffic.reset()
	back := e.push(c, data, "Vuelta atrás")
	if back.Commit.Version.Number != 3 || back.UploadedBytes != 0 || e.traffic.puts.Load() != 0 {
		t.Fatalf("vuelta atrás = %+v, piezas = %d", back, e.traffic.puts.Load())
	}
}

func TestPushRejectsBadInput(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)
	file := writeFile(t, []byte("datos"))

	var ruleErr *rules.Error
	_, err := c.Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: file, Comment: "ok"})
	if !errors.As(err, &ruleErr) || ruleErr.Code != rules.CodeInvalidComment {
		t.Fatalf("comentario corto = %v", err)
	}
	_, err = c.Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: "../x.blend", LocalPath: file, Comment: "Comentario"})
	if !errors.As(err, &ruleErr) || ruleErr.Code != rules.CodeInvalidPath {
		t.Fatalf("ruta = %v", err)
	}
	if _, err = c.Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: filepath.Join(t.TempDir(), "no-existe"), Comment: "Comentario"}); err == nil {
		t.Fatal("un archivo inexistente debería fallar")
	}
}

var errNetworkDown = errors.New("red caída")

// Una pieza que se corta a medias sigue desde lo que Google recibió.
func TestPushResumesCutPiece(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	data := randomBytes(t, 4<<20)
	e.drive.Mu.Lock()
	e.drive.FailPieces = 1
	e.drive.Mu.Unlock()

	result := e.push(e.client(nil), data, "Primera versión")
	if result.UploadedBytes != int64(len(data)) {
		t.Fatalf("subidos %d de %d", result.UploadedBytes, len(data))
	}
	dst := filepath.Join(t.TempDir(), "descarga.blend")
	if _, err := e.pull(e.client(nil), dst, false); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !bytes.Equal(mustRead(t, dst), data) {
		t.Fatal("el archivo descargado no coincide")
	}
}

// Una subida interrumpida (por ejemplo, al cerrar la app) no crea nada, y repetirla funciona.
func TestInterruptedPushCreatesNothing(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	data := randomBytes(t, 4<<20)
	file := writeFile(t, data)
	in := PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: file, Comment: "Primera versión"}

	ctx, cancel := context.WithCancel(e.ctx)
	broken := e.client(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if isDrivePiece(r) {
			cancel()
			return nil, errNetworkDown
		}
		return http.DefaultTransport.RoundTrip(r)
	}))
	if _, err := broken.Push(ctx, in); err == nil {
		t.Fatal("Push debería fallar")
	}
	snap, err := e.svc.GetSnapshot(e.ctx, e.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Assets) != 0 {
		t.Fatal("una subida incompleta no debe crear el archivo")
	}

	if resumed := e.push(e.client(nil), data, "Primera versión"); resumed.Commit.Version.Number != 1 {
		t.Fatalf("reintento = %+v", resumed)
	}
}

// flakyTransport falla una vez de cada pocas peticiones al servidor, y también
// corta respuestas ya procesadas. Drive tiene su propia reanudación, probada aparte.
type flakyTransport struct {
	next  http.RoundTripper
	count atomic.Int64
}

func (f *flakyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return f.next.RoundTrip(r)
	}
	n := f.count.Add(1)
	if n%4 == 0 {
		return nil, errNetworkDown
	}
	resp, err := f.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if n%7 == 0 {
		// El servidor ya lo procesó, pero la respuesta no llega al cliente.
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return nil, errNetworkDown
	}
	return resp, nil
}

func TestPushAndPullSurviveAnUnreliableNetwork(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(&flakyTransport{next: http.DefaultTransport})
	data := randomBytes(t, 16<<20)
	file := writeFile(t, data)

	var result PushResult
	var err error
	// Solo el paso de leer el estado del proyecto no se reintenta: en un fallo ahí,
	// repetir el comando continúa la subida.
	for range 10 {
		result, err = c.Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: file, Comment: "Red inestable"})
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if result.Commit.Asset.HeadVersion != 1 {
		t.Fatalf("head = %d: los reintentos no deben crear versiones de más", result.Commit.Asset.HeadVersion)
	}

	dst := filepath.Join(t.TempDir(), "descarga.blend")
	for range 10 {
		if _, err = e.pull(c, dst, false); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !bytes.Equal(mustRead(t, dst), data) {
		t.Fatal("el archivo descargado no coincide")
	}
}

func TestPushDetectsFileChangedDuringUpload(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	data := randomBytes(t, 8<<20)
	file := writeFile(t, data)

	// Cambia el archivo después de calcular su hash, antes de subirlo.
	var once sync.Once
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if isDrivePiece(r) {
			once.Do(func() {
				if err := os.WriteFile(file, randomBytes(t, 8<<20), 0o600); err != nil {
					t.Error(err)
				}
			})
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	_, err := e.client(transport).Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: file, Comment: "Cambia a medias"})
	if !errors.Is(err, ErrFileChanged) {
		t.Fatalf("Push = %v, quiero ErrFileChanged", err)
	}
	snap, snapErr := e.svc.GetSnapshot(e.ctx, e.project.ID)
	if snapErr != nil {
		t.Fatal(snapErr)
	}
	if len(snap.Assets) != 0 {
		t.Fatal("no debe crear una versión con un archivo que cambió")
	}
}

func TestPullReplacesOnlyWhenAllowed(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)
	data := randomBytes(t, 8<<20)
	e.push(c, data, "Primera versión")

	dst := filepath.Join(t.TempDir(), "carpeta", "camion.blend")
	first, err := e.pull(c, dst, false)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if first.TotalBytes != int64(len(data)) || first.Version.Number != 1 || first.AlreadyUpToDate {
		t.Fatalf("primera = %+v", first)
	}

	// Al día: no descarga nada.
	e.traffic.reset()
	same, err := e.pull(c, dst, false)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !same.AlreadyUpToDate || e.traffic.gets.Load() != 0 {
		t.Fatalf("resultado = %+v, descargas = %d", same, e.traffic.gets.Load())
	}

	edited := randomBytes(t, 8<<20)
	e.push(c, edited, "Ajuste")

	// Sin permiso para sobrescribir, no se toca el archivo local.
	if _, err := e.pull(c, dst, false); !errors.Is(err, ErrLocalFileDiffers) {
		t.Fatalf("Pull = %v, quiero ErrLocalFileDiffers", err)
	}
	if !bytes.Equal(mustRead(t, dst), data) {
		t.Fatal("no debe tocar el archivo local")
	}

	if _, err := e.pull(c, dst, true); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !bytes.Equal(mustRead(t, dst), edited) {
		t.Fatal("el archivo descargado no coincide")
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("quedaron temporales: %v", entries)
	}
}

// Una descarga que se corta sigue desde donde quedó, sin volver a empezar.
func TestPullResumesCutDownload(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	data := randomBytes(t, 8<<20)
	e.push(e.client(nil), data, "Primera versión")

	var (
		mu     sync.Mutex
		ranges []string
	)
	cutting := e.client(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil || !isDownload(r) {
			return resp, err
		}
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		first := len(ranges) == 1
		mu.Unlock()
		if first {
			resp.Body = cutBody{io.LimitReader(resp.Body, 3<<20), resp.Body}
		}
		return resp, nil
	}))
	dst := filepath.Join(t.TempDir(), "camion.blend")
	if _, err := e.pull(cutting, dst, false); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !bytes.Equal(mustRead(t, dst), data) {
		t.Fatal("el archivo descargado no coincide")
	}
	if len(ranges) != 2 || ranges[0] != "" || ranges[1] != "bytes=3145728-" {
		t.Fatalf("peticiones con Range = %q", ranges)
	}
}

// El progreso llega mientras baja, no de golpe al final de cada archivo.
func TestDownloadReportsProgressWhileItArrives(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.push(e.client(nil), randomBytes(t, 8<<20), "Primera versión")
	c := e.client(nil)
	path, err := rules.NormalizePath(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	asset, found, err := c.findAsset(t.Context(), e.project.ID, path)
	if err != nil || !found {
		t.Fatalf("findAsset = %v, %v", found, err)
	}
	var calls int
	var total int64
	v := vault.Version{ID: asset.HeadVersionID, FileSHA256: asset.FileSHA256, SizeBytes: asset.SizeBytes}
	if _, err := c.Download(t.Context(), v, t.TempDir(), func(n int64) { calls++; total += n }); err != nil {
		t.Fatal(err)
	}
	if calls < 2 || total != asset.SizeBytes {
		t.Fatalf("%d avisos que suman %d de %d", calls, total, asset.SizeBytes)
	}
}

// cutBody entrega unos bytes y después falla, como una conexión que se cae.
type cutBody struct {
	r io.Reader
	c io.Closer
}

func (b cutBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if errors.Is(err, io.EOF) {
		return n, errNetworkDown
	}
	return n, err
}

func (b cutBody) Close() error { return b.c.Close() }

func TestPullFailureLeavesLocalFileAndNoTemp(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.push(e.client(nil), randomBytes(t, 8<<20), "Primera versión")

	dst := writeFile(t, []byte("trabajo local"))
	broken := e.client(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if isDownload(r) {
			return nil, errNetworkDown
		}
		return http.DefaultTransport.RoundTrip(r)
	}))
	if _, err := e.pull(broken, dst, true); !errors.Is(err, errNetworkDown) {
		t.Fatalf("Pull = %v", err)
	}
	if got := mustRead(t, dst); string(got) != "trabajo local" {
		t.Fatal("un fallo no debe dañar el archivo local")
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("quedaron temporales: %v", entries)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestDamagedDownloadIsRejected simula datos alterados en tránsito.
func TestDamagedDownloadIsRejected(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.push(e.client(nil), randomBytes(t, 8<<20), "Primera versión")

	corrupting := e.client(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil || !isDownload(r) {
			return resp, err
		}
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader([]byte("contenido alterado")))
		resp.ContentLength = -1
		return resp, nil
	}))
	dst := filepath.Join(t.TempDir(), "camion.blend")
	if _, err := e.pull(corrupting, dst, false); err == nil {
		t.Fatal("debería rechazar una descarga dañada")
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("no debe dejar un archivo dañado")
	}
}

func TestPullUnknownFile(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	var ruleErr *rules.Error
	_, err := e.client(nil).Pull(e.ctx, PullInput{ProjectID: e.project.ID, RemotePath: "no-existe.blend", LocalPath: filepath.Join(t.TempDir(), "x")})
	if !errors.As(err, &ruleErr) || ruleErr.Code != rules.CodeNotFound {
		t.Fatalf("Pull = %v", err)
	}
}

func TestRuleRejectionsAreNotRetried(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)
	result := e.push(c, randomBytes(t, 1<<20), "Primera versión")

	// Otro usuario lo bloquea: el rechazo llega como *rules.Error y sin reintentos.
	other, err := e.svc.CreateUser(e.ctx, 0, vault.NewUserInput{Username: "ana", DisplayName: "Ana", Password: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Lock(e.ctx, rules.Actor{UserID: other.ID, ClientID: "pc-2", ClientName: "PC de Ana"}, result.Commit.Asset.ID, false); err != nil {
		t.Fatal(err)
	}

	var commits atomic.Int64
	counting := e.client(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/versions") {
			commits.Add(1)
		}
		return http.DefaultTransport.RoundTrip(r)
	}))
	_, err = counting.Push(e.ctx, PushInput{ProjectID: e.project.ID, RemotePath: remotePath, LocalPath: writeFile(t, randomBytes(t, 1<<20)), Comment: "Bloqueado"})
	var ruleErr *rules.Error
	if !errors.As(err, &ruleErr) || ruleErr.Code != rules.CodeLocked {
		t.Fatalf("Push = %v", err)
	}
	if !strings.Contains(ruleErr.Message, "Bloqueado por Ana") || ruleErr.Lock == nil {
		t.Fatalf("rechazo = %+v", ruleErr)
	}
	if commits.Load() != 1 {
		t.Fatalf("intentos = %d, quiero 1", commits.Load())
	}
}

func TestClientNameWithAccentsSurvivesHeaders(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := New(Config{Server: e.url, Token: e.token, ClientID: "pc-1", ClientName: "Portátil de José", RetryDelay: time.Millisecond})
	result := e.push(c, randomBytes(t, 1<<20), "Primera versión")

	lock, err := c.Lock(e.ctx, result.Commit.Asset.ID, false)
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if lock.Lock.ClientName != "Portátil de José" {
		t.Fatalf("nombre = %q", lock.Lock.ClientName)
	}
	if err := c.Unlock(e.ctx, result.Commit.Asset.ID); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
}

func TestProjectsSnapshotEventsVersions(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)

	projects, err := c.Projects(e.ctx)
	if err != nil || len(projects) != 1 {
		t.Fatalf("Projects = %+v, %v", projects, err)
	}
	created, err := c.CreateProject(e.ctx, "Otro", "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if created.Name != "Otro" {
		t.Fatalf("proyecto = %+v", created)
	}

	result := e.push(c, randomBytes(t, 1<<20), "Primera versión")
	snap, err := c.Snapshot(e.ctx, e.project.ID)
	if err != nil || len(snap.Assets) != 1 {
		t.Fatalf("Snapshot = %+v, %v", snap, err)
	}

	page, err := c.Events(e.ctx, e.project.ID, 0)
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("Events = %+v, %v", page, err)
	}

	versions, err := c.Versions(e.ctx, result.Commit.Asset.ID)
	if err != nil || len(versions) != 1 {
		t.Fatalf("Versions = %+v, %v", versions, err)
	}
	if versions[0].FileSHA256 != result.Commit.Version.FileSHA256 {
		t.Fatalf("Versions = %+v", versions)
	}
}

func TestRetryStopsWhenCanceled(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	var attempts atomic.Int64
	c := New(Config{
		Server:     e.url,
		Token:      e.token,
		RetryDelay: time.Hour,
		HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			attempts.Add(1)
			cancel()
			return nil, errNetworkDown
		})},
	})
	if _, err := c.StartUpload(ctx, vault.Content{SHA256: strings.Repeat("a", 64), Size: 1}, "a.blend"); err == nil {
		t.Fatal("debería fallar")
	}
	if attempts.Load() != 1 {
		t.Fatalf("intentos = %d", attempts.Load())
	}
}

func TestRequestUnlock(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	c := e.client(nil)
	asset := e.push(c, randomBytes(t, 1024), "Primera versión").Commit.Asset

	if err := c.RequestUnlock(e.ctx, asset.ID); err == nil {
		t.Fatal("pedir un archivo sin bloquear debería fallar")
	}
	ana, err := e.svc.CreateUser(e.ctx, 0, vault.NewUserInput{Username: "ana", DisplayName: "Ana", Password: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Lock(e.ctx, rules.Actor{UserID: ana.ID, ClientID: "pc-ana"}, asset.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := c.RequestUnlock(e.ctx, asset.ID); err != nil {
		t.Fatalf("RequestUnlock: %v", err)
	}
	// Repetirlo enseguida lo frena el servidor, con un mensaje para mostrar.
	var ruleErr *rules.Error
	if err := c.RequestUnlock(e.ctx, asset.ID); !errors.As(err, &ruleErr) || ruleErr.Message == "" {
		t.Fatalf("segunda petición = %v", err)
	}
}
