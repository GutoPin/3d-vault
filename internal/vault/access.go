package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"3d-vault/internal/rules"
)

// Access es lo que alguien puede hacer en un proyecto.
type Access string

const (
	AccessNone   Access = ""       // no lo ve
	AccessViewer Access = "visor"  // ve, descarga y sincroniza en solo lectura
	AccessEditor Access = "editor" // además sube, bloquea, mueve y borra
	AccessFull   Access = "full"   // proyecto del equipo, su dueño o un admin
)

// CanRead dice si lo ve.
func (a Access) CanRead() bool { return a != AccessNone }

// CanWrite dice si puede cambiar archivos.
func (a Access) CanWrite() bool { return a == AccessEditor || a == AccessFull }

// AccessLabel es el permiso para mostrar.
func AccessLabel(a Access) string {
	switch a {
	case AccessViewer:
		return "Visor"
	case AccessEditor:
		return "Editor"
	}
	return ""
}

var errReadOnly = &rules.Error{Code: rules.CodeForbidden, Message: "Solo lectura: te compartieron esta carpeta como visor."}

// ErrReadOnly es el error de un visor que intenta cambiar algo.
func ErrReadOnly() error { return errReadOnly }

// projectAccess es la única regla de acceso: los proyectos del equipo son de
// todos; una carpeta privada, de su dueño, de los admins y de quienes la tienen
// compartida, con su permiso. Un proyecto que no existe da AccessNone.
func projectAccess(ctx context.Context, tx *sql.Tx, actor rules.Actor, projectID int64) (Access, error) {
	var owner sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT owner_id FROM projects WHERE id = ?`, projectID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessNone, nil
	}
	if err != nil {
		return AccessNone, fmt.Errorf("leer el proyecto: %w", err)
	}
	if !owner.Valid || actor.IsAdmin || owner.Int64 == actor.UserID {
		return AccessFull, nil
	}
	var role string
	err = tx.QueryRowContext(ctx, `SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, actor.UserID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessNone, nil
	}
	if err != nil {
		return AccessNone, fmt.Errorf("leer el acceso: %w", err)
	}
	return Access(role), nil
}

// ProjectAccess devuelve lo que actor puede hacer en el proyecto.
func (s *Service) ProjectAccess(ctx context.Context, actor rules.Actor, projectID int64) (Access, error) {
	var a Access
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) (err error) {
		a, err = projectAccess(ctx, tx, actor, projectID)
		return err
	})
	return a, err
}

// AssetAccess es ProjectAccess del proyecto del archivo.
func (s *Service) AssetAccess(ctx context.Context, actor rules.Actor, assetID int64) (Access, error) {
	return s.accessVia(ctx, actor, `SELECT project_id FROM assets WHERE id = ?`, assetID)
}

// VersionAccess es ProjectAccess del proyecto de la versión.
func (s *Service) VersionAccess(ctx context.Context, actor rules.Actor, versionID int64) (Access, error) {
	return s.accessVia(ctx, actor, `SELECT a.project_id FROM versions v JOIN assets a ON a.id = v.asset_id WHERE v.id = ?`, versionID)
}

func (s *Service) accessVia(ctx context.Context, actor rules.Actor, query string, id int64) (Access, error) {
	var a Access
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var projectID int64
		err := tx.QueryRowContext(ctx, query, id).Scan(&projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		a, err = projectAccess(ctx, tx, actor, projectID)
		return err
	})
	return a, err
}

// userAccess es projectAccess de otra persona (para no avisarle de lo que no ve).
func userAccess(ctx context.Context, tx *sql.Tx, userID, projectID int64) (Access, error) {
	if projectID == 0 {
		return AccessFull, nil
	}
	var role string
	if err := tx.QueryRowContext(ctx, `SELECT role FROM users WHERE id = ?`, userID).Scan(&role); err != nil {
		return AccessNone, err
	}
	return projectAccess(ctx, tx, rules.Actor{UserID: userID, IsAdmin: role == RoleAdmin}, projectID)
}

// visibleSQL es la condición SQL «col es un proyecto que viewer ve» (o NULL).
// Sin viewer, o para un admin, no filtra nada.
func visibleSQL(col string, viewer *rules.Actor) (string, []any) {
	if viewer == nil || viewer.IsAdmin {
		return "", nil
	}
	return ` AND (` + col + ` IS NULL OR ` + col + ` IN (SELECT id FROM projects WHERE owner_id IS NULL OR owner_id = ?
		OR id IN (SELECT project_id FROM project_members WHERE user_id = ?)))`, []any{viewer.UserID, viewer.UserID}
}

// HiddenProjects devuelve las carpetas privadas que actor no ve. Todas las
// listas que mezclan proyectos se filtran con esto.
func (s *Service) HiddenProjects(ctx context.Context, actor rules.Actor) (map[int64]bool, error) {
	hidden := map[int64]bool{}
	if actor.IsAdmin {
		return hidden, nil
	}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT p.id FROM projects p WHERE p.owner_id IS NOT NULL AND p.owner_id <> ?
			AND NOT EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = p.id AND m.user_id = ?)`, actor.UserID, actor.UserID)
		if err != nil {
			return fmt.Errorf("leer carpetas privadas: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			hidden[id] = true
		}
		return rows.Err()
	})
	return hidden, err
}

// VisibleProjects es ListProjects sin las carpetas privadas que actor no ve, y
// con su permiso en cada una.
func (s *Service) VisibleProjects(ctx context.Context, actor rules.Actor) ([]Project, error) {
	all, err := s.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	shared := map[int64]Access{}
	err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT project_id, role FROM project_members WHERE user_id = ?`, actor.UserID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id   int64
				role string
			)
			if err := rows.Scan(&id, &role); err != nil {
				return err
			}
			shared[id] = Access(role)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, p := range all {
		switch {
		case p.OwnerID == 0 || p.OwnerID == actor.UserID || actor.IsAdmin:
			p.Access = AccessFull
		case shared[p.ID] != AccessNone:
			p.Access = shared[p.ID]
		default:
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// Member es una persona con quien se compartió una carpeta.
type Member struct {
	UserID   int64
	Name     string
	Username string
	Role     Access
}

// ProjectMembers devuelve con quiénes está compartida una carpeta.
func (s *Service) ProjectMembers(ctx context.Context, projectID int64) ([]Member, error) {
	out := []Member{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT u.id, u.display_name, u.username, m.role FROM project_members m JOIN users u ON u.id = m.user_id
			WHERE m.project_id = ? ORDER BY u.display_name`, projectID)
		if err != nil {
			return fmt.Errorf("leer con quién se comparte: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var m Member
			if err := rows.Scan(&m.UserID, &m.Name, &m.Username, &m.Role); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

var errNotOwner = &rules.Error{Code: rules.CodeForbidden, Message: "Solo quien creó la carpeta privada, o un administrador, puede hacer esto."}

// checkOwner exige que actor sea el dueño de la carpeta privada, o admin. En un
// proyecto del equipo no se comparte.
func checkOwner(ctx context.Context, tx *sql.Tx, actor rules.Actor, p Project) error {
	if p.OwnerID == 0 {
		return invalidInput("Los proyectos del equipo los ven todos: no hace falta compartirlos.")
	}
	if p.OwnerID != actor.UserID && !actor.IsAdmin {
		return errNotOwner
	}
	return nil
}

// ShareProject comparte una carpeta privada con alguien, o le cambia el permiso.
func (s *Service) ShareProject(ctx context.Context, actor rules.Actor, projectID, userID int64, role Access) error {
	if role != AccessViewer && role != AccessEditor {
		return invalidInput("El permiso es visor o editor.")
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		p, err := loadProject(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if err := checkOwner(ctx, tx, actor, p); err != nil {
			return err
		}
		if userID == p.OwnerID {
			return invalidInput("Es la dueña o el dueño de la carpeta: ya la ve.")
		}
		if err := checkActiveUser(ctx, tx, userID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO project_members(project_id, user_id, role, added_by, created_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role WHERE role <> excluded.role`,
			projectID, userID, string(role), actor.UserID, millis(s.now()))
		if err != nil {
			return fmt.Errorf("compartir: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil // ya tenía ese permiso
		}
		name, err := loadUserName(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionShareProject, projectID: projectID,
			detail: name + ": " + AccessLabel(role)}); err != nil {
			return err
		}
		text := fmt.Sprintf("compartió contigo la carpeta «%s» como %s", p.Name, string(role))
		return s.addNotice(ctx, tx, userID, actor.UserID, noticeShared, 0, 0, text)
	})
}

// UnshareProject deja de compartir una carpeta privada con alguien.
func (s *Service) UnshareProject(ctx context.Context, actor rules.Actor, projectID, userID int64) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		p, err := loadProject(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if err := checkOwner(ctx, tx, actor, p); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID)
		if err != nil {
			return fmt.Errorf("dejar de compartir: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		// Sus solicitudes abiertas ahí quedan libres: ya no las puede hacer.
		if _, err := tx.ExecContext(ctx, `UPDATE requests SET assignee_id = NULL, status = CASE WHEN status = ? THEN ? ELSE status END, updated_at = ?
			WHERE project_id = ? AND assignee_id = ? AND status <> ?`, RequestWorking, RequestOpen, millis(s.now()), projectID, userID, RequestResolved); err != nil {
			return fmt.Errorf("soltar sus solicitudes: %w", err)
		}
		// Sus bloqueos ahí se sueltan: ya no puede tocar esos archivos.
		rows, err := tx.QueryContext(ctx, `SELECT l.asset_id FROM locks l JOIN assets a ON a.id = l.asset_id WHERE a.project_id = ? AND l.user_id = ?`, projectID, userID)
		if err != nil {
			return err
		}
		var locked []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			locked = append(locked, id)
		}
		rows.Close()
		for _, id := range locked {
			asset, err := loadAsset(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := s.releaseLock(ctx, tx, rules.Actor{UserID: actor.UserID, IsAdmin: true}, asset, true); err != nil {
				return err
			}
		}
		name, err := loadUserName(ctx, tx, userID)
		if err != nil {
			return err
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionUnshareProject, projectID: projectID, detail: name})
	})
}

// Los nombres son únicos en todo 3D-Vault: son carpetas en las PCs, y una
// compartida contigo no puede chocar con una tuya.

// CreatePrivateProject crea una carpeta privada de actor.
func (s *Service) CreatePrivateProject(ctx context.Context, actor rules.Actor, name, description string) (Project, error) {
	return s.createProject(ctx, actor, name, description, actor.UserID)
}

// RequestAccess es ProjectAccess del proyecto de una solicitud (sin proyecto, la ven todos).
func (s *Service) RequestAccess(ctx context.Context, actor rules.Actor, requestID int64) (Access, error) {
	var a Access
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var projectID sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT project_id FROM requests WHERE id = ?`, requestID).Scan(&projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !projectID.Valid {
			a = AccessFull
			return nil
		}
		a, err = projectAccess(ctx, tx, actor, projectID.Int64)
		return err
	})
	return a, err
}
