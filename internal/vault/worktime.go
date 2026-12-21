package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"3d-vault/internal/rules"
)

// Horas trabajadas. Se miden solas: una persona trabaja en un archivo mientras lo
// tiene bloqueado, y solo cuenta lo que cae dentro de la jornada (así un bloqueo
// olvidado de noche o el fin de semana no suma). Si tiene varios archivos
// bloqueados a la vez, cada minuto se reparte entre ellos: nunca se cuenta doble.
// La persona o el admin corrigen un día con un ajuste.
//
// shortcut: mide tiempo con el archivo bloqueado, no con Blender abierto; si hace
// falta más precisión, la app puede avisar cada vez que se guarda el .blend.

// Workday es la jornada: qué días se trabaja y de qué hora a qué hora.
type Workday struct {
	// Days[time.Weekday] dice si ese día se trabaja.
	Days [7]bool `json:"days"`
	// Start y End son minutos desde la medianoche.
	Start int `json:"start"`
	End   int `json:"end"`
}

// DefaultWorkday: de lunes a viernes, de 9:00 a 18:00.
var DefaultWorkday = Workday{Days: [7]bool{false, true, true, true, true, true, false}, Start: 9 * 60, End: 18 * 60}

const workdayKey = "jornada"

// Minutes es lo que dura la jornada en un día laborable.
func (w Workday) Minutes() int { return w.End - w.Start }

// clip devuelve los trozos de [from, to) que caen dentro de la jornada, en la
// zona horaria de from.
func (w Workday) clip(from, to time.Time) [][2]time.Time {
	var out [][2]time.Time
	loc := from.Location()
	for day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc); day.Before(to); day = day.AddDate(0, 0, 1) {
		if !w.Days[day.Weekday()] {
			continue
		}
		start := day.Add(time.Duration(w.Start) * time.Minute)
		end := day.Add(time.Duration(w.End) * time.Minute)
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if start.Before(end) {
			out = append(out, [2]time.Time{start, end})
		}
	}
	return out
}

// LockSpan es un rato en que una persona tuvo un archivo bloqueado.
type LockSpan struct {
	UserID    int64
	ProjectID int64
	AssetID   int64
	RequestID int64 // la solicitud a la que se carga, o 0
	From, To  time.Time
}

// WorkSlice son los minutos de una persona en un proyecto (y solicitud) un día.
type WorkSlice struct {
	UserID    int64
	ProjectID int64
	RequestID int64
	Day       string // AAAA-MM-DD en la zona del servidor
	Minutes   float64
	// Adjusted: viene de una corrección a mano, no de los bloqueos.
	Adjusted bool
}

type workKey struct {
	user, project, request int64
	day                    string
}

// splitWork reparte el tiempo de los bloqueos dentro de [from, to) y de la
// jornada. Es una función pura para poder probarla.
func splitWork(spans []LockSpan, w Workday, from, to time.Time) []WorkSlice {
	type label struct{ project, request int64 }
	type edge struct {
		at    time.Time
		label label
		delta int
	}
	byUser := map[int64][]edge{}
	for _, s := range spans {
		a, b := s.From, s.To
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		if !a.Before(b) {
			continue
		}
		l := label{s.ProjectID, s.RequestID}
		for _, piece := range w.clip(a.In(from.Location()), b.In(from.Location())) {
			byUser[s.UserID] = append(byUser[s.UserID], edge{piece[0], l, +1}, edge{piece[1], l, -1})
		}
	}
	sums := map[workKey]float64{}
	for user, edges := range byUser {
		sort.Slice(edges, func(i, j int) bool {
			if !edges[i].at.Equal(edges[j].at) {
				return edges[i].at.Before(edges[j].at)
			}
			return edges[i].delta < edges[j].delta // primero los que terminan
		})
		active := map[label]int{}
		for i, e := range edges {
			if i > 0 && len(active) > 0 {
				prev := edges[i-1].at
				if seg := e.at.Sub(prev).Minutes(); seg > 0 {
					day := prev.Format(time.DateOnly)
					share := seg / float64(len(active))
					for l := range active {
						sums[workKey{user, l.project, l.request, day}] += share
					}
				}
			}
			active[e.label] += e.delta
			if active[e.label] == 0 {
				delete(active, e.label)
			}
		}
	}
	out := make([]WorkSlice, 0, len(sums))
	for k, m := range sums {
		out = append(out, WorkSlice{UserID: k.user, ProjectID: k.project, RequestID: k.request, Day: k.day, Minutes: m})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.UserID != b.UserID {
			return a.UserID < b.UserID
		}
		if a.ProjectID != b.ProjectID {
			return a.ProjectID < b.ProjectID
		}
		return a.RequestID < b.RequestID
	})
	return out
}

// GetWorkday devuelve la jornada configurada, o la de siempre.
func (s *Service) GetWorkday(ctx context.Context) (Workday, error) {
	w := DefaultWorkday
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, workdayKey).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), &w)
	})
	return w, err
}

// SetWorkday cambia la jornada. Solo el admin.
func (s *Service) SetWorkday(ctx context.Context, actor rules.Actor, w Workday) error {
	if !actor.IsAdmin {
		return &rules.Error{Code: rules.CodeForbidden, Message: "Solo el administrador cambia la jornada."}
	}
	if w.Start < 0 || w.End > 24*60 || w.Start >= w.End {
		return invalidInput("La hora de salida tiene que ser después de la de entrada.")
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, workdayKey, string(raw))
		return err
	})
}

// lockSpans arma los bloqueos desde la actividad: cada archivo tiene a lo sumo un
// dueño a la vez; bloquear o tomar el bloqueo empieza un rato, y liberar, forzar
// el desbloqueo, borrar o que otro lo tome lo termina. Un bloqueo abierto llega
// hasta now.
func lockSpans(ctx context.Context, tx *sql.Tx, until, now time.Time) ([]LockSpan, map[int64]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT ac.asset_id, ac.user_id, ac.project_id, ac.action, ac.created_at, coalesce(a.path, '')
		FROM activity ac LEFT JOIN assets a ON a.id = ac.asset_id
		WHERE ac.asset_id IS NOT NULL AND ac.action IN (?, ?, ?, ?, ?) AND ac.created_at < ?
		ORDER BY ac.asset_id, ac.created_at, ac.id`,
		actionLock, actionTakeover, actionUnlock, actionForceUnlock, actionDelete, millis(until))
	if err != nil {
		return nil, nil, fmt.Errorf("leer bloqueos: %w", err)
	}
	defer rows.Close()
	var (
		spans   []LockSpan
		open    *LockSpan
		current int64
	)
	paths := map[int64]string{}
	closeOpen := func(at time.Time) {
		if open != nil {
			open.To = at
			spans = append(spans, *open)
			open = nil
		}
	}
	for rows.Next() {
		var (
			assetID, userID, projectID, at int64
			action, path                   string
		)
		if err := rows.Scan(&assetID, &userID, &projectID, &action, &at, &path); err != nil {
			return nil, nil, err
		}
		if assetID != current {
			closeOpen(now)
			current = assetID
		}
		paths[assetID] = path
		t := fromMillis(at)
		switch action {
		case actionLock, actionTakeover:
			closeOpen(t)
			open = &LockSpan{UserID: userID, ProjectID: projectID, AssetID: assetID, From: t}
		default:
			closeOpen(t)
		}
	}
	closeOpen(now)
	return spans, paths, rows.Err()
}

// requestFor elige la solicitud a la que se carga un rato en un archivo: la de
// esa persona, en ese proyecto, cuya carpeta contiene el archivo y que estaba
// abierta en ese momento. Si hay varias, la de la carpeta más concreta.
func requestFor(reqs []Request, userID, projectID int64, path string, at time.Time) int64 {
	var best Request
	for _, r := range reqs {
		if r.AssigneeID != userID || r.ProjectID != projectID || r.CreatedAt.After(at) {
			continue
		}
		if r.Status == RequestResolved && r.ResolvedAt.Before(at) {
			continue
		}
		if r.Folder != "" && !strings.HasPrefix(strings.ToLower(path), strings.ToLower(r.Folder)+"/") {
			continue
		}
		if best.ID == 0 || len(r.Folder) > len(best.Folder) {
			best = r
		}
	}
	return best.ID
}

// WorkLog devuelve las horas de todos en [from, to): las medidas y los ajustes.
func (s *Service) WorkLog(ctx context.Context, from, to time.Time) ([]WorkSlice, error) {
	w, err := s.GetWorkday(ctx)
	if err != nil {
		return nil, err
	}
	reqs, err := s.ListRequests(ctx, RequestFilter{Status: "todas", All: true})
	if err != nil {
		return nil, err
	}
	now := s.now()
	var (
		spans []LockSpan
		paths map[int64]string
		adj   []WorkSlice
	)
	err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		if spans, paths, err = lockSpans(ctx, tx, to, now); err != nil {
			return err
		}
		adj, err = adjustmentsIn(ctx, tx, from, to)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i, sp := range spans {
		spans[i].RequestID = requestFor(reqs, sp.UserID, sp.ProjectID, paths[sp.AssetID], sp.From)
	}
	return append(splitWork(spans, w, from.In(time.Local), to.In(time.Local)), adj...), nil
}

// Adjustment es una corrección a mano de las horas de un día.
type Adjustment struct {
	ID          int64
	UserID      int64
	UserName    string
	ProjectID   int64
	ProjectName string
	Day         string
	Minutes     int64
	Note        string
	CreatedBy   string
	CreatedAt   time.Time
}

func adjustmentsIn(ctx context.Context, tx *sql.Tx, from, to time.Time) ([]WorkSlice, error) {
	rows, err := tx.QueryContext(ctx, `SELECT user_id, project_id, day, sum(minutes) FROM time_adjustments
		WHERE day >= ? AND day < ? GROUP BY user_id, project_id, day`,
		from.In(time.Local).Format(time.DateOnly), to.In(time.Local).Format(time.DateOnly))
	if err != nil {
		return nil, fmt.Errorf("leer ajustes: %w", err)
	}
	defer rows.Close()
	var out []WorkSlice
	for rows.Next() {
		var a WorkSlice
		var m int64
		if err := rows.Scan(&a.UserID, &a.ProjectID, &a.Day, &m); err != nil {
			return nil, err
		}
		a.Minutes, a.Adjusted = float64(m), true
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddAdjustment corrige las horas de una persona un día. Cada uno corrige las
// suyas; el admin, las de cualquiera.
func (s *Service) AddAdjustment(ctx context.Context, actor rules.Actor, userID, projectID int64, day string, minutes int64, note string) error {
	if userID != actor.UserID && !actor.IsAdmin {
		return &rules.Error{Code: rules.CodeForbidden, Message: "Solo puedes corregir tus propias horas."}
	}
	d, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil {
		return invalidInput("La fecha no es válida.")
	}
	if d.After(s.now()) {
		return invalidInput("No se pueden corregir días que aún no llegan.")
	}
	if minutes == 0 || minutes < -24*60 || minutes > 24*60 {
		return invalidInput("La corrección va de -24 a 24 horas, sin ser cero.")
	}
	note, err = checkText(note, "el motivo", 300)
	if err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := loadProject(ctx, tx, projectID); err != nil {
			return err
		}
		// Una carpeta privada que esa persona no ve es como si no existiera.
		if a, err := userAccess(ctx, tx, userID, projectID); err != nil || !a.CanRead() {
			if err != nil {
				return err
			}
			return notFound("El proyecto")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO time_adjustments(user_id, project_id, day, minutes, note, created_by, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, userID, projectID, day, minutes, note, actor.UserID, millis(s.now()))
		return err
	})
}

// DeleteAdjustment quita una corrección: quien la hizo o el admin.
func (s *Service) DeleteAdjustment(ctx context.Context, actor rules.Actor, id int64) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var by int64
		err := tx.QueryRowContext(ctx, `SELECT created_by FROM time_adjustments WHERE id = ?`, id).Scan(&by)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("La corrección")
		}
		if err != nil {
			return err
		}
		if by != actor.UserID && !actor.IsAdmin {
			return &rules.Error{Code: rules.CodeForbidden, Message: "Solo quien hizo la corrección o el administrador pueden quitarla."}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM time_adjustments WHERE id = ?`, id)
		return err
	})
}

// ListAdjustments devuelve las correcciones de [from, to) (de una persona si
// userID no es 0), la más reciente primero.
func (s *Service) ListAdjustments(ctx context.Context, userID int64, from, to time.Time) ([]Adjustment, error) {
	out := []Adjustment{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT t.id, t.user_id, u.display_name, t.project_id, p.name, t.day, t.minutes, t.note, c.display_name, t.created_at
			FROM time_adjustments t JOIN users u ON u.id = t.user_id JOIN users c ON c.id = t.created_by JOIN projects p ON p.id = t.project_id
			WHERE t.day >= ? AND t.day < ? AND (? = 0 OR t.user_id = ?) ORDER BY t.day DESC, t.id DESC`,
			from.In(time.Local).Format(time.DateOnly), to.In(time.Local).Format(time.DateOnly), userID, userID)
		if err != nil {
			return fmt.Errorf("leer ajustes: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var a Adjustment
			var at int64
			if err := rows.Scan(&a.ID, &a.UserID, &a.UserName, &a.ProjectID, &a.ProjectName, &a.Day, &a.Minutes, &a.Note, &a.CreatedBy, &at); err != nil {
				return err
			}
			a.CreatedAt = fromMillis(at)
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// PlanProject cambia la descripción, las horas estimadas y la fecha de entrega
// de un proyecto. Lo hacen el admin y los desarrolladores.
func (s *Service) PlanProject(ctx context.Context, actor rules.Actor, id int64, description string, estimate int64, due time.Time) (Project, error) {
	if !actor.CanAssign {
		return Project{}, &rules.Error{Code: rules.CodeForbidden, Message: "Solo un desarrollador o el administrador planifican proyectos."}
	}
	if err := checkPlan(estimate); err != nil {
		return Project{}, err
	}
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > 2000 {
		return Project{}, invalidInput("La descripción es demasiado larga (máximo 2000 caracteres).")
	}
	var p Project
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		if p, err = loadProject(ctx, tx, id); err != nil {
			return err
		}
		if p.Archived {
			return invalidInput("El proyecto está borrado: recupéralo antes de cambiarlo.")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET description = ?, estimate_minutes = ?, due_at = ? WHERE id = ?`,
			description, estimate, nullableTime(due), id); err != nil {
			return err
		}
		p, err = loadProject(ctx, tx, id)
		return err
	})
	return p, err
}
