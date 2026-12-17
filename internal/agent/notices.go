package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"3d-vault/internal/client"
)

const (
	noticeEvery = 30 * time.Second
	// maxToasts: con más avisos nuevos a la vez se muestra uno solo que los resume.
	maxToasts = 3
	// pendingRefresh: el servidor olvida el aviso de una PC que calla 12 horas.
	pendingRefresh = time.Hour
)

func (e *Engine) wakeNotices() {
	select {
	case e.noticeWake <- struct{}{}:
	default:
	}
}

// noticeLoop trae los avisos cada 30 s y cuando llega algo del servidor, y muestra
// en Windows los que no se mostraron antes.
func (e *Engine) noticeLoop(ctx context.Context) {
	ticker := time.NewTicker(noticeEvery)
	defer ticker.Stop()
	for {
		e.checkNotices(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-e.noticeWake:
		}
	}
}

func (e *Engine) checkNotices(ctx context.Context) {
	cfg, err := e.store.LoadConfig(ctx)
	if err != nil || !cfg.Connected() {
		e.mu.Lock()
		e.notices = nil
		e.mu.Unlock()
		return
	}
	list, err := e.newClient(cfg).Notices(ctx)
	if err != nil {
		e.forgetSessionIf(ctx, err)
		return
	}
	e.mu.Lock()
	e.notices = list
	e.mu.Unlock()

	last, err := e.store.LastNotice(ctx, cfg.UserID)
	if err != nil {
		e.log.WarnContext(ctx, "no se pudo leer los avisos mostrados", slog.Any("error", err))
		return
	}
	newest := last
	var fresh []client.Notice
	for _, n := range list {
		newest = max(newest, n.ID)
		if n.ID > last && !n.Seen {
			fresh = append(fresh, n)
		}
	}
	if newest == last {
		return
	}
	// Se guarda antes de mostrar: tras reiniciar, ningún aviso sale dos veces.
	if err := e.store.SetLastNotice(ctx, cfg.UserID, newest); err != nil {
		e.log.WarnContext(ctx, "no se pudo guardar los avisos mostrados", slog.Any("error", err))
		return
	}
	if len(fresh) > maxToasts {
		e.notify(fmt.Sprintf("Tienes %d avisos nuevos", len(fresh)), "Míralos en 3D-Vault → Avisos.")
		return
	}
	for _, n := range fresh {
		title := "Aviso de 3D-Vault"
		switch {
		case n.Kind == "liberar":
			title = "Te piden que liberes un archivo"
		case n.RequestID != 0:
			title = "Solicitud"
		}
		e.notify(title, n.Message)
	}
}

// Notices devuelve los últimos avisos traídos del servidor.
func (e *Engine) Notices() []client.Notice {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.notices)
}

// MarkNoticesSeen marca los avisos como vistos en el servidor y aquí.
func (e *Engine) MarkNoticesSeen(ctx context.Context) error {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return err
	}
	if err := c.MarkNoticesSeen(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	for i := range e.notices {
		e.notices[i].Seen = true
	}
	e.mu.Unlock()
	return nil
}

// RequestUnlock pide a quien tiene bloqueado el archivo que lo libere.
func (e *Engine) RequestUnlock(ctx context.Context, assetID int64) error {
	_, c, err := e.clientFor(ctx)
	if err != nil {
		return err
	}
	return c.RequestUnlock(ctx, assetID)
}

type sentPending struct {
	body string
	at   time.Time
}

// reportPending cuenta al servidor lo que esta PC tiene sin subir en el proyecto,
// para que la web lo muestre en «PCs con cambios sin subir». Solo envía si cambió
// o cada hora, para que el aviso no caduque.
func (e *Engine) reportPending(ctx context.Context, c *client.Client, dir string, p Project) {
	records, err := e.store.Files(ctx, p.ID)
	if err != nil {
		return
	}
	conflicts, err := e.store.Conflicts(ctx)
	if err != nil {
		return
	}
	items := []client.PendingItem{}
	e.mu.Lock()
	moved := map[int64]bool{}
	for _, f := range e.newFiles[p.ID] {
		it := client.PendingItem{Path: f.Path, Status: "new"}
		switch {
		case f.Problem != "":
			it.Status, it.Detail = "error", f.Problem
		case f.RenamedFrom != nil:
			it.Status, it.Detail = "moved", "Antes: "+f.RenamedFrom.Path
			moved[f.RenamedFrom.AssetID] = true
		}
		items = append(items, it)
	}
	e.mu.Unlock()
	for _, rec := range records {
		if rec.Status == StatusChanged || (rec.Status == StatusMissing && !moved[rec.AssetID]) {
			items = append(items, client.PendingItem{Path: rec.Path, Status: rec.Status})
		}
	}
	for _, cf := range conflicts {
		if rel, err := filepath.Rel(dir, cf.CopyPath); err == nil && cf.ProjectID == p.ID {
			items = append(items, client.PendingItem{Path: filepath.ToSlash(rel), Status: "conflict", Detail: "Copia de " + cf.Path})
		}
	}
	raw, _ := json.Marshal(items)
	body := string(raw)

	e.mu.Lock()
	last, sent := e.reported[p.ID]
	if sent && last.body == body && e.now().Sub(last.at) < pendingRefresh {
		e.mu.Unlock()
		return
	}
	e.reported[p.ID] = sentPending{body: body, at: e.now()}
	e.mu.Unlock()
	if err := c.ReportPending(ctx, p.ID, items); err != nil {
		e.log.InfoContext(ctx, "no se pudo contar los cambios sin subir", slog.Any("error", err))
		e.mu.Lock()
		delete(e.reported, p.ID) // se reintenta en la próxima pasada
		e.mu.Unlock()
	}
}
