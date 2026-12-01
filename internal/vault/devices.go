package vault

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"3d-vault/internal/rules"
)

// Download es una descarga completa de un archivo o de un .zip.
type Download struct {
	UserID     int64
	ClientID   string
	ClientName string
	What       string
	Bytes      int64
	IP         string
}

// Device es un equipo desde el que alguien bajó archivos.
type Device struct {
	ClientID  string
	Name      string
	Kind      string // "", "empresa" o "personal"
	People    string // quiénes bajaron desde él, separados por comas
	LastIP    string
	LastSeen  time.Time
	Downloads int
	Bytes     int64
}

// DownloadRow es una línea del registro de descargas.
type DownloadRow struct {
	DeviceName string
	Kind       string
	Person     string
	What       string
	Bytes      int64
	IP         string
	At         time.Time
}

// RecordDownload anota una descarga y el equipo que la hizo.
func (s *Service) RecordDownload(ctx context.Context, d Download) error {
	now := millis(s.now())
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO devices(client_id, name, last_ip, first_seen, last_seen) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(client_id) DO UPDATE SET name = excluded.name, last_ip = excluded.last_ip, last_seen = excluded.last_seen`,
			d.ClientID, d.ClientName, d.IP, now, now); err != nil {
			return fmt.Errorf("registrar el equipo: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO downloads(user_id, client_id, what, bytes, ip, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			d.UserID, d.ClientID, d.What, d.Bytes, d.IP, now); err != nil {
			return fmt.Errorf("registrar la descarga: %w", err)
		}
		return nil
	})
}

// ListDevices devuelve los equipos, del último usado al más antiguo.
func (s *Service) ListDevices(ctx context.Context) ([]Device, error) {
	var out []Device
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT d.client_id, d.name, d.kind, d.last_ip, d.last_seen,
			       COUNT(dl.id), COALESCE(SUM(dl.bytes), 0),
			       COALESCE((SELECT GROUP_CONCAT(display_name, ', ') FROM (
			           SELECT DISTINCT u.display_name FROM downloads x JOIN users u ON u.id = x.user_id
			           WHERE x.client_id = d.client_id ORDER BY u.display_name)), '')
			FROM devices d LEFT JOIN downloads dl ON dl.client_id = d.client_id
			GROUP BY d.client_id ORDER BY d.last_seen DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Device
			var seen int64
			if err := rows.Scan(&d.ClientID, &d.Name, &d.Kind, &d.LastIP, &seen, &d.Downloads, &d.Bytes, &d.People); err != nil {
				return err
			}
			d.LastSeen = fromMillis(seen)
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// ListDownloads devuelve las últimas descargas, de un equipo o de todos.
func (s *Service) ListDownloads(ctx context.Context, clientID string, limit int) ([]DownloadRow, error) {
	var out []DownloadRow
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT d.name, d.kind, u.display_name, dl.what, dl.bytes, dl.ip, dl.created_at
			FROM downloads dl JOIN devices d ON d.client_id = dl.client_id JOIN users u ON u.id = dl.user_id
			WHERE ? = '' OR dl.client_id = ?
			ORDER BY dl.id DESC LIMIT ?`, clientID, clientID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r DownloadRow
			var at int64
			if err := rows.Scan(&r.DeviceName, &r.Kind, &r.Person, &r.What, &r.Bytes, &r.IP, &at); err != nil {
				return err
			}
			r.At = fromMillis(at)
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// SetDeviceKind marca un equipo como de la empresa o personal. Solo admins.
func (s *Service) SetDeviceKind(ctx context.Context, actor rules.Actor, clientID, kind string) error {
	if !actor.IsAdmin {
		return &rules.Error{Code: rules.CodeForbidden, Message: "Solo un administrador puede marcar equipos."}
	}
	kind = strings.TrimSpace(kind)
	if kind != "" && kind != "empresa" && kind != "personal" {
		return &rules.Error{Code: rules.CodeInvalidInput, Message: "El tipo de equipo no es válido."}
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE devices SET kind = ? WHERE client_id = ?`, kind, clientID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return &rules.Error{Code: rules.CodeNotFound, Message: "Ese equipo no existe."}
		}
		return nil
	})
}
