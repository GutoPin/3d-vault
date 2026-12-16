// Command 3dvault-desktop es la app de escritorio de 3D-Vault: mantiene la carpeta
// de esta PC igual que el servidor y abre una ventana local para manejarla.
//
// En Windows, la primera vez se instala sola en %LOCALAPPDATA%\Programs\3D-Vault,
// crea accesos directos y se registra para abrirse al iniciar sesión.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"3d-vault/internal/agent"
	"3d-vault/internal/desktop"
)

// Se fijan al compilar con -ldflags "-X main.version=... -X main.defaultServer=...".
var (
	version       = "dev"
	defaultServer = "https://3drepositorio.codeadevelopment.com"
)

func main() {
	background := flag.Bool(agent.BackgroundFlag[1:], false, "arrancar sin abrir la ventana (al iniciar sesión)")
	installed := flag.Bool("recien-instalada", false, "primer arranque tras instalarse")
	noWindow := flag.Bool("sin-ventana", false, "no abrir la ventana: solo mostrar su dirección (desarrollo)")
	dataFlag := flag.String("datos", "", "carpeta de datos de la app (desarrollo: dos PCs en una)")
	flag.Parse()

	dir := *dataFlag
	if dir == "" {
		dir = dataDir()
	}
	if err := run(dir, *background, *installed, *noWindow); err != nil {
		fatal(err)
	}
}

func dataDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "3D-Vault")
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "3d-vault")
}

// windowFile guarda dónde escucha la app en marcha, para que el acceso directo
// abra su ventana en lugar de arrancar otra copia. Solo lo lee este usuario.
type windowFile struct {
	Origin string
	Secret string
}

func windowPath(dir string) string { return filepath.Join(dir, "ventana.json") }

func readWindow(dir string) (windowFile, error) {
	var w windowFile
	data, err := os.ReadFile(windowPath(dir))
	if err != nil {
		return w, err
	}
	return w, json.Unmarshal(data, &w)
}

func run(dir string, background, installed, noWindow bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("crear la carpeta de datos: %w", err)
	}
	if done, err := install(dir, background); err != nil || done {
		return err
	}

	lock, ok, err := agent.AcquireInstance(filepath.Join(dir, "instancia.lock"))
	if err != nil {
		return err
	}
	if !ok {
		// Ya está en marcha (normalmente desde el inicio de sesión): se abre su ventana.
		if background {
			return nil
		}
		w, err := readWindow(dir)
		if err != nil {
			return fmt.Errorf("3D-Vault ya está abierto, pero no se encontró su ventana: %w", err)
		}
		return openWindow(w.Origin+"/?k="+w.Secret, dir, noWindow)
	}
	defer lock.Close()

	logFile, err := os.OpenFile(filepath.Join(dir, "3d-vault.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("abrir el registro: %w", err)
	}
	defer logFile.Close()
	logger := slog.New(slog.NewTextHandler(logFile, nil))
	// La versión que compara el servidor es el SHA-256 del propio programa.
	self := ""
	if exe, err := os.Executable(); err == nil {
		self, _ = agent.FileVersion(exe)
	}
	if version == "dev" && self != "" {
		version = self[:7] // como la muestra la página Versiones
	}
	logger.Info("arranque", slog.String("version", version))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	store, err := agent.OpenStore(ctx, filepath.Join(dir, "agente.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	engine := agent.NewEngine(agent.Options{
		Store: store, Notifier: agent.SystemNotifier{}, Logger: logger, UserAgent: "3D-Vault Desktop/" + self,
	})

	if installed && agent.AutostartSupported() {
		// Recién instalada: ya corre desde su sitio definitivo, así que el registro
		// apunta al programa correcto.
		if err := agent.SetAutostart(true); err != nil {
			logger.Warn("no se pudo activar el inicio automático", slog.Any("error", err))
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("abrir la ventana local: %w", err)
	}
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		return err
	}
	w := windowFile{Origin: "http://" + ln.Addr().String(), Secret: hex.EncodeToString(secretBytes)}
	data, _ := json.Marshal(w)
	if err := os.WriteFile(windowPath(dir), data, 0o600); err != nil {
		return fmt.Errorf("guardar la dirección de la ventana: %w", err)
	}
	defer os.Remove(windowPath(dir))

	home, _ := os.UserHomeDir()
	srv := &http.Server{
		Handler: desktop.New(desktop.Options{
			Engine: engine, Origin: w.Origin, Secret: w.Secret, DefaultServer: defaultServer,
			DefaultRoot: filepath.Join(home, "3D-Vault"), Version: version, Quit: stop, Logger: logger,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		// Sin WriteTimeout: una acción puede durar lo que tarde en subir un archivo grande.
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("ventana local", slog.Any("error", err))
			stop()
		}
	}()
	go func() {
		if err := engine.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("motor", slog.Any("error", err))
		}
	}()

	if canSelfUpdate && self != "" {
		go autoUpdate(ctx, dir, self, engine, logger)
	}

	url := w.Origin + "/?k=" + w.Secret
	if !background {
		if err := openWindow(url, dir, noWindow); err != nil {
			logger.Warn("no se pudo abrir la ventana", slog.Any("error", err))
		}
	}
	runUI(ctx, stop, engine, func() { _ = openWindow(url, dir, noWindow) })

	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	logger.Info("cierre")
	return nil
}

// quitRunning pide a la copia en marcha que se cierre (al actualizar).
func quitRunning(dir string) {
	w, err := readWindow(dir)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, w.Origin+"/api/quit", strings.NewReader("{}"))
	if err != nil {
		return
	}
	req.Header.Set("X-Local-Key", w.Secret)
	client := &http.Client{Timeout: 5 * time.Second}
	if res, err := client.Do(req); err == nil {
		res.Body.Close()
	}
}
