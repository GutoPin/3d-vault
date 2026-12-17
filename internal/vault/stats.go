package vault

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Datos crudos para el panel y los reportes; el servidor los agrupa.

// UploadRow es una versión subida (las restauradas no cuentan: nadie subió nada).
type UploadRow struct {
	UserID    int64
	User      string
	ProjectID int64
	Project   string
	AssetID   int64
	Path      string
	Number    int64
	Size      int64
	At        time.Time
}

// Uploads devuelve las versiones subidas en [from, to), la más reciente primero.
func (s *Service) Uploads(ctx context.Context, from, to time.Time) ([]UploadRow, error) {
	var out []UploadRow
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT v.uploaded_by, u.display_name, a.project_id, p.name, a.id, a.path, v.number, v.size_bytes, v.created_at
			FROM versions v JOIN assets a ON a.id = v.asset_id JOIN projects p ON p.id = a.project_id JOIN users u ON u.id = v.uploaded_by
			WHERE v.created_at >= ? AND v.created_at < ? AND v.restored_from IS NULL
			ORDER BY v.created_at DESC, v.id DESC`, millis(from), millis(to))
		if err != nil {
			return fmt.Errorf("leer subidas: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var u UploadRow
			var at int64
			if err := rows.Scan(&u.UserID, &u.User, &u.ProjectID, &u.Project, &u.AssetID, &u.Path, &u.Number, &u.Size, &at); err != nil {
				return err
			}
			u.At = fromMillis(at)
			out = append(out, u)
		}
		return rows.Err()
	})
	return out, err
}

// ProgressMark es un avance que alguien marcó en una solicitud.
type ProgressMark struct {
	RequestID int64
	UserID    int64
	ProjectID int64
	Progress  int
	At        time.Time
}

// ProgressMarks devuelve los avances marcados antes de until, en orden.
func (s *Service) ProgressMarks(ctx context.Context, until time.Time) ([]ProgressMark, error) {
	var out []ProgressMark
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT user_id, coalesce(project_id, 0), detail, created_at FROM activity
			WHERE action = ? AND created_at < ? ORDER BY created_at, id`, actionRequestProgress, millis(until))
		if err != nil {
			return fmt.Errorf("leer avances: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var m ProgressMark
			var detail string
			var at int64
			if err := rows.Scan(&m.UserID, &m.ProjectID, &detail, &at); err != nil {
				return err
			}
			parts := strings.SplitN(detail, "|", 3)
			if len(parts) < 2 {
				continue
			}
			m.RequestID, _ = strconv.ParseInt(parts[0], 10, 64)
			m.Progress, _ = strconv.Atoi(parts[1])
			m.At = fromMillis(at)
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

// LastActivity devuelve cuándo hizo algo cada persona por última vez.
func (s *Service) LastActivity(ctx context.Context) (map[int64]time.Time, error) {
	out := map[int64]time.Time{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT user_id, max(created_at) FROM activity GROUP BY user_id`)
		if err != nil {
			return fmt.Errorf("leer actividad: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, at int64
			if err := rows.Scan(&id, &at); err != nil {
				return err
			}
			out[id] = fromMillis(at)
		}
		return rows.Err()
	})
	return out, err
}
