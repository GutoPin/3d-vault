// Comando 3dvault-server: la API y la web de 3D-Vault, y sus comandos de
// administración.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // La imagen no incluye zonas horarias y la variable TZ las necesita.

	"3d-vault/internal/auth"
	"3d-vault/internal/db"
	"3d-vault/internal/events"
	"3d-vault/internal/maintenance"
	"3d-vault/internal/server"
	"3d-vault/internal/store"
	"3d-vault/internal/thumbs"
	"3d-vault/internal/vault"
	"3d-vault/internal/whatsapp"
)

const usage = `Uso: 3dvault-server [comando]

Comandos:
  serve                       inicia el servidor (por defecto). Con BACKUP_DIR, hace
                              además una copia cada día a la hora BACKUP_HOUR (3)
  create-admin                crea una cuenta de administrador
  backup --to RUTA            copia la base, con el servidor en marcha. El
                              contenido de los archivos está en Google Drive
  restore --from RUTA         restaura una copia, con el servidor detenido
  check                       comprueba que el contenido de todas las versiones
                              está en Drive, con su tamaño y su SHA-256
  purge [--keep-last N] [--older-than EDAD] [--apply]
                              borra versiones viejas y archivos borrados hace tiempo,
                              con el servidor detenido. Conserva la versión actual,
                              las N últimas (10) y las más nuevas que EDAD (180d).
                              Lo que queda sin uso va a la papelera de Drive.
                              Sin --apply solo muestra lo que haría
  purge --project NOMBRE|ID [--project …] [--apply]
                              vacía proyectos BORRADOS: quita todas sus versiones y
                              manda a la papelera de Drive lo que no comparte con
                              otro proyecto. No toca los activos. Ya no se podrán
                              recuperar. Nombre exacto o id; sin --apply simula
  migrate-drive               sube a Drive los archivos guardados en trozos, con el
                              servidor detenido. Si se corta, se vuelve a lanzar
  healthcheck                 comprueba que el servidor responde
  drive-connect               conecta la cuenta de Google Drive e imprime las
                              líneas del .env
  drive-check [--origin URL]  prueba la cuenta de Drive: espacio, subida sin token,
                              SHA-256 y si un navegador de URL puede subir
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch command {
	case "serve":
		return serve(ctx)
	case "create-admin":
		return createAdmin(ctx, args)
	case "backup":
		return backup(ctx, args)
	case "restore":
		return restore(ctx, args)
	case "check":
		return check(ctx)
	case "purge":
		return purge(ctx, args)
	case "migrate-drive":
		return migrateDrive(ctx)
	case "healthcheck":
		return healthcheck(ctx)
	case "drive-connect":
		return driveConnect(ctx)
	case "drive-check":
		fs := flag.NewFlagSet("drive-check", flag.ContinueOnError)
		redirect, _ := url.Parse(os.Getenv("GOOGLE_DRIVE_OAUTH_REDIRECT_URI"))
		origin := fs.String("origin", redirect.Scheme+"://"+redirect.Host, "origin de la web que subirá desde el navegador")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return driveCheck(ctx, *origin)
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	default:
		return fmt.Errorf("comando desconocido %q\n\n%s", command, usage)
	}
}

// config es la configuración del .env (sección 11 de PLAN.md).
type config struct {
	secretKey       string
	render          server.RenderConfig
	dataDir         string
	listenAddr      string
	maxFileSize     int64
	sessionTTL      time.Duration
	allowedIPs      []netip.Prefix
	trustedProxies  []netip.Prefix
	insecureCookies bool
	desktopApp      string
	// backupDir activa la copia diaria a la hora backupHour. Vacío la desactiva.
	backupDir  string
	backupHour int
	// whatsApp es nil si falta el token o el número: los avisos quedan solo en la campana.
	whatsApp                 *whatsapp.Client
	publicURL                string
	whatsAppSecret, waVerify string
	waForward                string
}

const minSecretKey = 32

func dataDir() string {
	if dir := os.Getenv("DATA_DIR"); dir != "" {
		return dir
	}
	return "/data"
}

func listenAddr() string {
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		return addr
	}
	return ":8080"
}

func loadConfig() (config, error) {
	cfg := config{dataDir: dataDir(), listenAddr: listenAddr(), secretKey: os.Getenv("SECRET_KEY")}
	if len(cfg.secretKey) < minSecretKey {
		return config{}, fmt.Errorf("SECRET_KEY debe tener al menos %d caracteres", minSecretKey)
	}

	gigabytes, err := envInt("MAX_FILE_SIZE_GB", 20)
	if err != nil {
		return config{}, err
	}
	cfg.maxFileSize = gigabytes << 30

	hours, err := envInt("SESSION_HOURS", 12)
	if err != nil {
		return config{}, err
	}
	cfg.sessionTTL = time.Duration(hours) * time.Hour

	if cfg.allowedIPs, err = parsePrefixes(os.Getenv("ALLOWED_IPS")); err != nil {
		return config{}, fmt.Errorf("ALLOWED_IPS: %w", err)
	}
	if cfg.trustedProxies, err = parsePrefixes(os.Getenv("TRUSTED_PROXIES")); err != nil {
		return config{}, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	cfg.insecureCookies = os.Getenv("INSECURE_COOKIES") == "true"
	cfg.desktopApp = os.Getenv("DESKTOP_APP")
	cfg.render = server.RenderConfig{URL: os.Getenv("RENDER_URL"), Key: os.Getenv("RENDER_KEY")}

	cfg.backupDir, cfg.backupHour = os.Getenv("BACKUP_DIR"), 3
	if raw := os.Getenv("BACKUP_HOUR"); raw != "" {
		hour, err := strconv.Atoi(raw)
		if err != nil || hour < 0 || hour > 23 {
			return config{}, errors.New("BACKUP_HOUR debe ser una hora entre 0 y 23")
		}
		cfg.backupHour = hour
	}

	cfg.publicURL = os.Getenv("PUBLIC_URL")
	if token, phone := os.Getenv("WHATSAPP_CLOUD_API_TOKEN"), os.Getenv("WHATSAPP_PHONE_NUMBER_ID"); token != "" && phone != "" {
		if cfg.publicURL == "" {
			return config{}, errors.New("PUBLIC_URL hace falta para los enlaces de WhatsApp, por ejemplo https://3drepositorio.ejemplo.com")
		}
		version := os.Getenv("WHATSAPP_API_VERSION")
		if version == "" {
			version = "v21.0"
		}
		cfg.whatsApp = &whatsapp.Client{Token: token, PhoneID: phone, Version: version, BaseURL: os.Getenv("WHATSAPP_API_BASE")}
		cfg.whatsAppSecret, cfg.waVerify = os.Getenv("FB_APP_SECRET"), os.Getenv("WHATSAPP_VERIFY_TOKEN")
		cfg.waForward = os.Getenv("WHATSAPP_FORWARD_URL")
		if os.Getenv("WHATSAPP_FORWARD") == "off" {
			cfg.waForward = "" // interruptor: el número queda solo para 3D-Vault
		}
	}
	return cfg, nil
}

func envInt(name string, fallback int64) (int64, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s debe ser un número positivo", name)
	}
	return value, nil
}

// parsePrefixes acepta IP sueltas y rangos separados por comas.
func parsePrefixes(raw string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for item := range strings.SplitSeq(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(item); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("%q no es una IP ni un rango", item)
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

// openData abre la base de dir.
func openData(ctx context.Context, dir string) (*db.DB, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("crear la carpeta de datos: %w", err)
	}
	return db.Open(ctx, filepath.Join(dir, maintenance.DatabaseFile))
}

const shutdownTimeout = 30 * time.Second

// thumbsDir guarda las miniaturas dentro de DATA_DIR. Es una caché: no va en los
// backups y se regenera al pedirlas.
const thumbsDir = "thumbs"

func serve(ctx context.Context) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	// Mientras dure, restore y las purgas se niegan a tocar los datos.
	lock, err := maintenance.LockDataDir(cfg.dataDir)
	if err != nil {
		return err
	}
	defer lock.Close()

	drv, folder, err := driveFromEnv()
	if err != nil {
		return err
	}
	database, err := openData(ctx, cfg.dataDir)
	if err != nil {
		return err
	}
	defer database.Close()

	thumbCache, err := thumbs.NewCache(filepath.Join(cfg.dataDir, thumbsDir))
	if err != nil {
		return err
	}
	svc := vault.New(vault.Config{
		DB:          database,
		Drive:       drv,
		Folder:      folder,
		Hub:         events.NewHub(),
		MaxFileSize: cfg.maxFileSize,
		Argon:       auth.DefaultParams,
		Thumbs:      thumbCache,
		WhatsApp:    cfg.whatsApp,
		PublicURL:   cfg.publicURL,
	})
	// Antes de cerrar la base: las miniaturas en curso la usan.
	defer svc.WaitBackground()
	// Los .blend subidos antes de que se leyeran sus enlaces.
	svc.ScanMissingRefs(ctx)

	hasAdmin, err := svc.HasAdmin(ctx)
	if err != nil {
		return err
	}
	switch {
	case cfg.whatsApp == nil:
		logger.InfoContext(ctx, "WhatsApp apagado: falta WHATSAPP_CLOUD_API_TOKEN o WHATSAPP_PHONE_NUMBER_ID")
	case cfg.whatsAppSecret == "" || cfg.waVerify == "":
		logger.WarnContext(ctx, "WhatsApp envía, pero no recibe respuestas: falta FB_APP_SECRET o WHATSAPP_VERIFY_TOKEN")
	default:
		logger.InfoContext(ctx, "WhatsApp activo", slog.String("número", cfg.whatsApp.PhoneID))
	}
	if !hasAdmin {
		logger.WarnContext(ctx, "no hay ningún administrador: créalo con create-admin")
	}

	handler, err := server.New(server.Config{
		Service:             svc,
		Sessions:            auth.NewSessions([]byte(cfg.secretKey), cfg.sessionTTL),
		Limiter:             auth.NewLimiter(),
		Logger:              logger,
		AllowedIPs:          cfg.allowedIPs,
		TrustedProxies:      cfg.trustedProxies,
		InsecureCookies:     cfg.insecureCookies,
		DesktopApp:          cfg.desktopApp,
		WhatsAppSecret:      cfg.whatsAppSecret,
		WhatsAppVerifyToken: cfg.waVerify,
		WhatsAppForward:     cfg.waForward,
		Render:              cfg.render,
		Backups: server.BackupConfig{
			Dir:        cfg.backupDir,
			Hour:       cfg.backupHour,
			StatusFile: filepath.Join(cfg.dataDir, maintenance.StatusFile),
		},
	})
	if err != nil {
		return err
	}

	if cfg.backupDir != "" {
		var backups sync.WaitGroup
		// Antes de cerrar la base, que la copia en curso usa.
		defer backups.Wait()
		backups.Go(func() { autoBackup(ctx, logger, database, cfg) })
	}

	// Cancelar este contexto corta las conexiones SSE, que nunca terminan solas.
	baseCtx, cancelBase := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelBase()

	// Sin plazos globales de lectura o escritura: SSE, las descargas y la
	// verificación de un archivo grande duran mucho. Cada ruta fija los suyos.
	srv := &http.Server{
		Addr:              cfg.listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
		BaseContext:       func(_ net.Listener) context.Context { return baseCtx },
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.InfoContext(ctx, "servidor iniciado", slog.String("dirección", cfg.listenAddr))
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("el servidor se detuvo: %w", err)
	case <-ctx.Done():
	}

	logger.InfoContext(baseCtx, "deteniendo el servidor")
	cancelBase()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("detener el servidor: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("el servidor se detuvo: %w", err)
	}
	return nil
}

// autoBackup hace una copia cada día a la hora configurada, hasta que se detenga
// el servidor. Es la misma que el comando backup.
// ponytail: si el servidor estaba apagado a esa hora, espera al día siguiente.
func autoBackup(ctx context.Context, logger *slog.Logger, database *db.DB, cfg config) {
	statusFile := filepath.Join(cfg.dataDir, maintenance.StatusFile)
	for {
		next := maintenance.NextBackup(time.Now(), cfg.backupHour)
		logger.InfoContext(ctx, "próxima copia de seguridad", slog.Time("hora", next), slog.String("carpeta", cfg.backupDir))
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		took, err := maintenance.RecordedBackup(ctx, database, cfg.backupDir, statusFile)
		if err != nil {
			logger.ErrorContext(ctx, "la copia de seguridad falló", slog.Duration("duración", took), slog.Any("error", err))
			continue
		}
		logger.InfoContext(ctx, "copia de seguridad terminada", slog.Duration("duración", took))
	}
}

func createAdmin(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("create-admin", flag.ContinueOnError)
	username := flags.String("username", "", "nombre de usuario")
	display := flags.String("name", "", "nombre visible")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *username == "" {
		return errors.New("falta --username")
	}
	password, err := readPassword("Contraseña: ")
	if err != nil {
		return err
	}

	database, err := openData(ctx, dataDir())
	if err != nil {
		return err
	}
	defer database.Close()

	svc := vault.New(vault.Config{DB: database, Hub: events.NewHub(), Argon: auth.DefaultParams})
	user, err := svc.CreateUser(ctx, 0, vault.NewUserInput{Username: *username, DisplayName: *display, Password: password, Role: vault.RoleAdmin})
	if err != nil {
		return err
	}
	fmt.Printf("Administrador «%s» creado.\n", user.Username)
	return nil
}

func backup(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	to := flags.String("to", "", "carpeta de destino")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *to == "" {
		return errors.New("falta --to")
	}
	database, err := openData(ctx, dataDir())
	if err != nil {
		return err
	}
	defer database.Close()

	took, err := maintenance.RecordedBackup(ctx, database, *to, filepath.Join(dataDir(), maintenance.StatusFile))
	if err != nil {
		return err
	}
	fmt.Printf("Copia de la base terminada en %s en %s.\n", *to, took.Round(time.Second))
	return nil
}

func restore(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	from := flags.String("from", "", "carpeta de la copia")
	force := flags.Bool("force", false, "aparta la base existente y restaura")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *from == "" {
		return errors.New("falta --from")
	}
	dir := dataDir()
	lock, err := maintenance.LockDataDir(dir)
	if err != nil {
		return err
	}
	defer lock.Close()

	if err := maintenance.Restore(ctx, *from, dir, *force, time.Now()); err != nil {
		return err
	}
	fmt.Println("Copia restaurada. Comprueba con check que Drive tiene todo su contenido.")
	return nil
}

func check(ctx context.Context) error {
	drv, folder, err := driveFromEnv()
	if err != nil {
		return err
	}
	database, err := openData(ctx, dataDir())
	if err != nil {
		return err
	}
	defer database.Close()

	report, err := maintenance.Check(ctx, database, drv, folder)
	if err != nil {
		return err
	}
	fmt.Printf("Contenidos comprobados: %d\nDistintos en Drive: %d\nFaltan en Drive: %d\nArchivos de Drive sin usar (inofensivos): %d\n",
		report.Checked, len(report.Corrupt), len(report.Missing), report.Orphans)
	for _, hash := range report.Corrupt {
		fmt.Println("distinto:", hash)
	}
	for _, hash := range report.Missing {
		fmt.Println("falta:", hash)
	}
	if !report.OK() {
		return errors.New("falta contenido en Drive: si aún hay trozos, ejecuta migrate-drive")
	}
	return nil
}

// openLocked abre la base con el servidor detenido, como piden purge y
// migrate-drive.
func openLocked(ctx context.Context) (*db.DB, func(), error) {
	dir := dataDir()
	lock, err := maintenance.LockDataDir(dir)
	if err != nil {
		return nil, nil, err
	}
	database, err := openData(ctx, dir)
	if err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	return database, func() {
		_ = database.Close()
		_ = lock.Close()
	}, nil
}

func purge(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("purge", flag.ContinueOnError)
	keepLast := flags.Int("keep-last", 10, "versiones más nuevas que se conservan siempre")
	olderThan := flags.String("older-than", "180d", "solo borra lo más viejo que esto, en días (180d) u horas (12h)")
	apply := flags.Bool("apply", false, "borra de verdad; sin esto solo simula")
	var projects []string
	flags.Func("project", "vacía este proyecto borrado (nombre exacto o id); se puede repetir", func(v string) error {
		projects = append(projects, v)
		return nil
	})
	ignoreLinks := flags.Bool("ignore-links", false, "con --project: vacía aunque escenas de proyectos activos enlacen sus archivos")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("sobra «%s»: un nombre con espacios va entre comillas, y cada proyecto con su --project", flags.Arg(0))
	}
	if len(projects) > 0 {
		var mixed []string
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "keep-last" || f.Name == "older-than" {
				mixed = append(mixed, "--"+f.Name)
			}
		})
		if len(mixed) > 0 {
			return fmt.Errorf("--project no se combina con %s: vacía el proyecto entero y no toca a los demás", strings.Join(mixed, " ni "))
		}
		return purgeProjects(ctx, projects, *apply, *ignoreLinks)
	}
	if *ignoreLinks {
		return errors.New("--ignore-links solo sirve con --project")
	}
	if *keepLast < 0 {
		return errors.New("--keep-last no puede ser negativo")
	}
	age, err := parseAge(*olderThan)
	if err != nil {
		return err
	}

	drv, _, err := driveFromEnv()
	if err != nil {
		return err
	}
	database, closeAll, err := openLocked(ctx)
	if err != nil {
		return err
	}
	defer closeAll()

	report, err := maintenance.Purge(ctx, database, drv, *keepLast, time.Now().Add(-age), *apply)
	verb := "Se quitarían"
	if *apply {
		verb = "Quitadas"
	}
	fmt.Printf("%s: %d versiones y %d archivos borrados.\n", verb, report.Versions, report.Files)
	fmt.Printf("A la papelera de Drive: %d archivos, unos %s.\n", report.Blobs, gib(report.Bytes))
	if err != nil {
		return err
	}
	if !*apply {
		fmt.Println("Es una simulación: no se ha cambiado nada. Repite con --apply para purgar.")
	}
	return nil
}

// purgeProjects vacía proyectos borrados (purge --project).
func purgeProjects(ctx context.Context, wanted []string, apply, ignoreLinks bool) error {
	drv, _, err := driveFromEnv()
	if err != nil {
		return err
	}
	database, closeAll, err := openLocked(ctx)
	if err != nil {
		return err
	}
	defer closeAll()

	ids, err := maintenance.FindDeletedProjects(ctx, database, wanted)
	if err != nil {
		return err
	}
	// Escenas de proyectos activos que enlazan archivos de los que se vacían.
	links, pending, err := vault.New(vault.Config{DB: database}).LinksInto(ctx, ids)
	if err != nil {
		return fmt.Errorf("revisar enlaces: %w", err)
	}
	if len(links) > 0 {
		fmt.Printf("¡Ojo! %d enlaces de escenas de proyectos activos apuntan a estos proyectos:\n", len(links))
		for _, l := range links {
			estado := "el archivo ya no está"
			if l.Found {
				estado = "se perdería"
			}
			fmt.Printf("  %s / %s → %s (%s; %s)\n", l.FromProject, l.FromPath, l.To, l.Raw, estado)
		}
	} else {
		fmt.Println("Ninguna escena de un proyecto activo enlaza archivos de estos proyectos.")
	}
	if pending > 0 {
		fmt.Printf("Sin revisar: %d .blend de proyectos activos aún no se analizaron. Arranca el servidor un rato y repite la simulación.\n", pending)
	}
	if apply && (len(links) > 0 || pending > 0) && !ignoreLinks {
		return errors.New("no se vació nada: revisa esos enlaces, o repite con --ignore-links si de verdad sobran")
	}

	report, err := maintenance.PurgeProjects(ctx, database, drv, ids, apply, time.Now())
	verb := "Se liberarían"
	if apply {
		verb = "Liberado"
	}
	fmt.Println()
	for _, p := range report.Projects {
		if p.AlreadyPurged {
			fmt.Printf("«%s» (id %d): ya estaba vaciado, no se toca.\n", p.Name, p.ID)
			continue
		}
		fmt.Printf("«%s» (id %d): %d archivos, %d versiones. %s %s en %d contenidos que no usa otro proyecto.\n",
			p.Name, p.ID, p.Files, p.Versions, verb, gib(p.Bytes), p.Blobs)
	}
	fmt.Printf("Total a la papelera de Drive: %d archivos, unos %s.\n", report.Blobs, gib(report.Bytes))
	if err != nil {
		return err
	}
	if !apply {
		fmt.Println("Es una simulación: no se ha cambiado nada. Repite con --apply para vaciarlos.")
	} else {
		fmt.Println("Hecho. Esos proyectos ya no se pueden recuperar. Ejecuta check y vuelve a arrancar el servidor.")
	}
	return nil
}

// migrateDrive sube a Drive el contenido guardado en trozos en DATA_DIR/chunks.
func migrateDrive(ctx context.Context) error {
	drv, folder, err := driveFromEnv()
	if err != nil {
		return err
	}
	database, closeAll, err := openLocked(ctx)
	if err != nil {
		return err
	}
	defer closeAll()
	chunks, err := store.New(filepath.Join(dataDir(), maintenance.ChunksDir))
	if err != nil {
		return err
	}
	defer chunks.Close()

	start := time.Now()
	report, err := maintenance.MigrateToDrive(ctx, database, chunks, drv, folder, func(done, total int, name string) {
		fmt.Printf("[%d/%d] %s\n", done, total, name)
	})
	fmt.Printf("Subidos %d, ya estaban %d (%s) en %s.\n", report.Uploaded, report.Found, gib(report.Bytes), time.Since(start).Round(time.Second))
	if err != nil {
		return fmt.Errorf("%w\nVuelve a lanzar migrate-drive: sigue donde quedó", err)
	}
	fmt.Println("Listo. Comprueba con check; cuando dé todo bien, la carpeta chunks ya no hace falta.")
	return nil
}

// parseAge acepta días ("180d") además de las duraciones de Go ("12h").
func parseAge(text string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(text, "d"); ok {
		n, err := strconv.Atoi(days)
		if err == nil && n >= 0 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	} else if d, err := time.ParseDuration(text); err == nil && d >= 0 {
		return d, nil
	}
	return 0, fmt.Errorf("--older-than %q no es válido: usa días, como 180d", text)
}

func gib(n int64) string {
	return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
}

func healthcheck(ctx context.Context) error {
	_, port, err := net.SplitHostPort(listenAddr())
	if err != nil {
		return fmt.Errorf("LISTEN_ADDR no es válida: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("respuesta inesperada: %d", resp.StatusCode)
	}
	return nil
}
