package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"3d-vault/internal/agent"
)

const (
	// updateFirst da tiempo a la primera sincronización antes de buscar.
	updateFirst = 2 * time.Minute
	updateEvery = time.Hour
	// updateIdleRetry: si estaba sincronizando, se vuelve a intentar pronto.
	updateIdleRetry = time.Minute
)

func updateDir(dir string) string { return filepath.Join(dir, "actualizacion") }

// autoUpdate busca cada hora si el servidor tiene otra versión de la app. Si la
// hay, la baja y, cuando no hay nada sincronizándose, la abre: el programa nuevo
// cierra esta copia, se instala encima y vuelve a arrancar sin abrir la ventana.
func autoUpdate(ctx context.Context, dir, current string, engine *agent.Engine, logger *slog.Logger) {
	// Lo que quedó de la actualización anterior.
	_ = os.RemoveAll(updateDir(dir))
	timer := time.NewTimer(updateFirst)
	defer timer.Stop()
	ready := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		next := updateEvery
		if ready == "" {
			ready = fetchUpdate(ctx, dir, current, engine, logger)
		}
		if ready != "" {
			launched := engine.WhenIdle(func() {
				cmd := exec.Command(ready, agent.BackgroundFlag)
				if err := cmd.Start(); err != nil {
					logger.Warn("no se pudo abrir la actualización", slog.Any("error", err))
					ready = ""
					return
				}
				logger.Info("actualizando la app")
				go func() { _ = cmd.Wait() }()
			})
			if !launched {
				next = updateIdleRetry
			}
		}
		timer.Reset(next)
	}
}

func fetchUpdate(ctx context.Context, dir, current string, engine *agent.Engine, logger *slog.Logger) string {
	if err := os.MkdirAll(updateDir(dir), 0o700); err != nil {
		logger.Warn("no se pudo preparar la actualización", slog.Any("error", err))
		return ""
	}
	dest := filepath.Join(updateDir(dir), "3D-Vault.exe")
	ok, err := engine.FetchUpdate(ctx, current, dest)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("no se pudo buscar actualización", slog.Any("error", err))
		}
		return ""
	}
	if !ok {
		return ""
	}
	logger.Info("actualización bajada")
	return dest
}
