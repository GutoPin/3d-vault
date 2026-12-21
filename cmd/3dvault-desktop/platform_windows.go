//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"3d-vault/internal/agent"
)

// createNoWindow evita que parpadee una consola al lanzar procesos auxiliares.
const createNoWindow = 0x08000000

// canSelfUpdate: en Windows la app se instala y se reemplaza a sí misma.
const canSelfUpdate = true

func installDir() string { return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "3D-Vault") }

// install copia el programa a %LOCALAPPDATA%\Programs\3D-Vault (sin permisos de
// administrador), crea los accesos directos y lo vuelve a abrir desde allí. Si ya
// corre desde allí no hace nada. done indica que este proceso debe terminar.
//
// Abrir un 3D-Vault.exe nuevo es también la forma de actualizar: cierra la copia
// en marcha y la reemplaza. Con background (la actualización automática), la copia
// instalada arranca también sin abrir la ventana.
func install(dataDir string, background bool) (done bool, err error) {
	if os.Getenv("LOCALAPPDATA") == "" {
		return false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("buscar el programa: %w", err)
	}
	target := filepath.Join(installDir(), "3D-Vault.exe")
	self, errSelf := os.Stat(exe)
	installed, errInstalled := os.Stat(target)
	if errSelf == nil && errInstalled == nil && os.SameFile(self, installed) {
		return false, nil
	}
	firstTime := errInstalled != nil

	// La copia en marcha tiene el .exe abierto y Windows no deja reemplazarlo.
	quitRunning(dataDir)
	if err := waitForExit(20 * time.Second); err != nil {
		return false, err
	}
	if err := os.MkdirAll(installDir(), 0o755); err != nil {
		return false, fmt.Errorf("crear la carpeta del programa: %w", err)
	}
	if err := copyFile(exe, target); err != nil {
		return false, fmt.Errorf("instalar 3D-Vault: %w", err)
	}
	icon := filepath.Join(installDir(), "3D-Vault.ico")
	if err := os.WriteFile(icon, agent.IconICO(agent.StateOK), 0o644); err != nil {
		icon = target
	}
	// Sin accesos directos la app funciona igual (arranca al iniciar sesión): no se
	// detiene la instalación por eso.
	shortcutErr := createShortcuts(target, icon)

	// Al actualizar no se toca el inicio automático: la persona pudo haberlo apagado.
	cmd := exec.Command(target)
	switch {
	case firstTime:
		cmd = exec.Command(target, "-recien-instalada")
	case background:
		cmd = exec.Command(target, agent.BackgroundFlag)
	}
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("abrir 3D-Vault instalado: %w", err)
	}
	if shortcutErr != nil {
		message(fmt.Sprintf("3D-Vault quedó instalado en %s, pero no se pudieron crear los accesos directos:\n%v", installDir(), shortcutErr), false)
	}
	return true, nil
}

func waitForExit(limit time.Duration) error {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		lock, ok, err := agent.AcquireInstance("")
		if err != nil {
			return err
		}
		if ok {
			return lock.Close()
		}
	}
	return errors.New("3D-Vault sigue abierto: ciérralo desde el icono junto al reloj y vuelve a intentarlo")
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := to + ".nuevo"
	dst, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, to)
}

// shortcutScript es fijo; las rutas llegan por variables de entorno, nunca como
// parte del script.
const shortcutScript = `
$ws = New-Object -ComObject WScript.Shell
foreach ($place in 'Desktop', 'Programs') {
  $s = $ws.CreateShortcut((Join-Path ([Environment]::GetFolderPath($place)) '3D-Vault.lnk'))
  $s.TargetPath = $env:VAULT3D_TARGET
  $s.WorkingDirectory = Split-Path $env:VAULT3D_TARGET
  $s.IconLocation = $env:VAULT3D_ICON
  $s.Description = 'Sincroniza los archivos de 3D-Vault'
  $s.Save()
}
`

// createShortcuts crea accesos directos normales en el Escritorio y en el menú Inicio.
func createShortcuts(target, icon string) error {
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", shortcutScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	cmd.Env = append(os.Environ(), "VAULT3D_TARGET="+target, "VAULT3D_ICON="+icon)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// openWindow abre la ventana como app de Edge (sin pestañas ni barra de
// direcciones), con su propio perfil: la cookie de la ventana no queda en el
// navegador de todos los días. Sin Edge, usa el navegador predeterminado.
func openWindow(url, dataDir string, noWindow bool) error {
	if noWindow {
		return nil
	}
	if edge := findEdge(); edge != "" {
		cmd := exec.Command(edge, "--app="+url, "--user-data-dir="+filepath.Join(dataDir, "ventana"),
			"--no-first-run", "--no-default-browser-check", "--window-size=1100,780")
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return agent.OpenURL(url)
}

func findEdge() string {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		path, _, err := key.GetStringValue("")
		key.Close()
		if err == nil && path != "" {
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		path := filepath.Join(os.Getenv(env), "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// runUI pone el icono junto al reloj, con el color del estado, y espera al cierre.
// Clic en el icono: abre la ventana.
func runUI(ctx context.Context, stop context.CancelFunc, engine *agent.Engine, open func()) {
	go func() {
		<-ctx.Done()
		systray.Quit()
	}()
	systray.Run(func() {
		systray.SetIcon(agent.IconICO(agent.StateOK))
		systray.SetTooltip("3D-Vault")
		systray.SetOnTapped(open)
		openItem := systray.AddMenuItem("Abrir 3D-Vault", "")
		folderItem := systray.AddMenuItem("Abrir la carpeta", "")
		systray.AddSeparator()
		quitItem := systray.AddMenuItem("Cerrar 3D-Vault", "Deja de sincronizar hasta que lo vuelvas a abrir")
		go func() {
			var last agent.State
			tick := time.NewTicker(2 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-openItem.ClickedCh:
					open()
				case <-folderItem.ClickedCh:
					if cfg, err := engine.Config(ctx); err == nil && cfg.Root != "" {
						_ = os.MkdirAll(cfg.Root, 0o750)
						_ = agent.OpenFolder(cfg.Root)
					}
				case <-quitItem.ClickedCh:
					stop()
				case <-tick.C:
					st := engine.CurrentStatus(ctx)
					if st.State != last {
						systray.SetIcon(agent.IconICO(st.State))
						last = st.State
					}
					tip := "3D-Vault: " + st.Message
					if r := []rune(tip); len(r) > 120 { // Windows corta en 127
						tip = string(r[:120]) + "…"
					}
					systray.SetTooltip(tip)
				}
			}
		}()
	}, nil)
}

func message(text string, isError bool) {
	flags := uint32(windows.MB_OK | windows.MB_ICONINFORMATION)
	if isError {
		flags = windows.MB_OK | windows.MB_ICONERROR
	}
	title, _ := windows.UTF16PtrFromString("3D-Vault")
	body, _ := windows.UTF16PtrFromString(text)
	_, _ = windows.MessageBox(0, body, title, flags)
}

// fatal muestra el error en una ventana: la app no tiene consola.
func fatal(err error) {
	message(err.Error(), true)
	os.Exit(1)
}
