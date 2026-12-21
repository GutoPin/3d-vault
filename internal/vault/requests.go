package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"3d-vault/internal/rules"
)

// Estados de una solicitud.
const (
	RequestOpen     = "abierta"     // nadie la tomó todavía
	RequestWorking  = "en_curso"    // un modelador la está haciendo
	RequestReview   = "por_revisar" // el modelador la dio por hecha; falta que la revise quien pidió
	RequestResolved = "resuelta"
)

// RequestStatusLabel es el nombre de un estado para mostrar.
func RequestStatusLabel(status string) string {
	switch status {
	case RequestOpen:
		return "Abierta"
	case RequestWorking:
		return "En curso"
	case RequestReview:
		return "Por revisar"
	case RequestResolved:
		return "Resuelta"
	}
	return status
}

const (
	maxRequestTitle = 140
	maxRequestBody  = 8000

	actionCreateRequest   = "crear_solicitud"
	actionRequestStatus   = "cambiar_solicitud"
	actionRequestProgress = "avance_solicitud" // detail: "id|porcentaje|título"

	// Una solicitud sin estimar pesa como una hora al calcular el avance.
	defaultEstimateMinutes = 60
	maxEstimateMinutes     = 10000 * 60
)

var errCannotAssign = &rules.Error{Code: rules.CodeForbidden, Message: "Solo un desarrollador o el administrador pueden crear y asignar solicitudes."}

var errNotRequester = &rules.Error{Code: rules.CodeForbidden, Message: "Solo quien la pidió o el administrador pueden darla por resuelta o devolverla."}

// Request es un pedido de trabajo a los modeladores.
type Request struct {
	ID          int64
	Title       string
	Body        string
	ProjectID   int64
	ProjectName string
	Folder      string
	AssigneeID  int64
	Assignee    string
	Status      string
	CreatedBy   int64
	Author      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// EstimateMinutes: 0 = sin estimar. DueAt: cero = sin fecha.
	EstimateMinutes int64
	DueAt           time.Time
	// Progress es el % que declara quien la hace; resuelta = 100.
	Progress int
	// ResolvedAt: cuándo se resolvió; cero si no está resuelta.
	ResolvedAt time.Time
	Comments   []RequestComment
}

// Open dice si todavía hay trabajo pendiente.
func (r Request) Open() bool { return r.Status != RequestResolved }

// Late dice si pasó la fecha sin resolverse.
func (r Request) Late(now time.Time) bool { return r.Open() && !r.DueAt.IsZero() && now.After(r.DueAt) }

// Weight es lo que pesa en el avance: su estimación, o una hora si no tiene.
func (r Request) Weight() int64 {
	if r.EstimateMinutes > 0 {
		return r.EstimateMinutes
	}
	return defaultEstimateMinutes
}

// Done es el avance que cuenta: una resuelta es 100 %.
func (r Request) Done() int {
	if r.Status == RequestResolved {
		return 100
	}
	return r.Progress
}

// StatusLabel es el estado para mostrar.
func (r Request) StatusLabel() string {
	// Asignada y sin avance: nadie la empezó todavía, aunque cuente como en curso.
	if r.Status == RequestWorking && r.Progress == 0 {
		return "Asignada"
	}
	return RequestStatusLabel(r.Status)
}

// RequestComment es un mensaje dentro de una solicitud. Los que empiezan con «· »
// los escribe 3D-Vault al cambiar el estado.
type RequestComment struct {
	ID        int64
	UserID    int64
	Author    string
	Body      string
	CreatedAt time.Time
}

const eventMark = "· "

// IsEvent dice si el mensaje lo escribió 3D-Vault al cambiar la solicitud.
func (c RequestComment) IsEvent() bool { return strings.HasPrefix(c.Body, eventMark) }

// EventText es el texto de un mensaje de 3D-Vault, sin la marca.
func (c RequestComment) EventText() string { return strings.TrimPrefix(c.Body, eventMark) }

// NewRequestInput es lo que se pide al crear una solicitud.
type NewRequestInput struct {
	Title      string
	Body       string
	ProjectID  int64 // 0: sin proyecto
	Folder     string
	AssigneeID int64 // 0: libre, la toma quien pueda
	// EstimateMinutes: 0 = sin estimar. DueAt: cero = sin fecha.
	EstimateMinutes int64
	DueAt           time.Time
}

func checkPlan(estimate int64) error {
	if estimate < 0 || estimate > maxEstimateMinutes {
		return invalidInput("La estimación debe estar entre 0 y 10 000 horas.")
	}
	return nil
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return millis(t)
}

// CreateRequest guarda una solicitud nueva y avisa a quien se asigna y a los
// mencionados.
func (s *Service) CreateRequest(ctx context.Context, actor rules.Actor, in NewRequestInput) (Request, error) {
	if !actor.CanAssign {
		return Request{}, errCannotAssign
	}
	if err := checkPlan(in.EstimateMinutes); err != nil {
		return Request{}, err
	}
	title, err := checkText(in.Title, "qué necesitas", maxRequestTitle)
	if err != nil {
		return Request{}, err
	}
	body, err := checkText(in.Body, "la descripción", maxRequestBody)
	if err != nil {
		return Request{}, err
	}
	folder := ""
	if in.ProjectID != 0 && in.Folder != "" {
		p, err := notePath(in.Folder)
		if err != nil {
			return Request{}, err
		}
		folder = p.Clean
	}
	var req Request
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if in.ProjectID != 0 {
			project, err := loadProject(ctx, tx, in.ProjectID)
			if err != nil {
				return err
			}
			if a, err := projectAccess(ctx, tx, actor, in.ProjectID); err != nil || !a.CanRead() {
				if err != nil {
					return err
				}
				return notFound("El proyecto")
			}
			if project.Archived {
				return invalidInput("Ese proyecto está borrado.")
			}
		}
		status := RequestOpen
		if in.AssigneeID != 0 {
			if err := checkActiveUser(ctx, tx, in.AssigneeID); err != nil {
				return err
			}
			if err := checkSees(ctx, tx, in.AssigneeID, in.ProjectID); err != nil {
				return err
			}
			status = RequestWorking
		}
		now := millis(s.now())
		res, err := tx.ExecContext(ctx, `
			INSERT INTO requests(title, body, project_id, folder, assignee_id, status, created_by, created_at, updated_at, estimate_minutes, due_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			title, body, nullableID(in.ProjectID), folder, nullableID(in.AssigneeID), status, actor.UserID, now, now, in.EstimateMinutes, nullableTime(in.DueAt))
		if err != nil {
			return fmt.Errorf("guardar la solicitud: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if in.AssigneeID != 0 {
			if err := s.addNotice(ctx, tx, in.AssigneeID, actor.UserID, noticeRequestAssigned, 0, id, "te asignó"); err != nil {
				return err
			}
		}
		if err := s.notifyMentions(ctx, tx, actor.UserID, body, noticeRequestMention, 0, id, "te mencionó en"); err != nil {
			return err
		}
		if err := s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionCreateRequest, projectID: in.ProjectID, detail: title}); err != nil {
			return err
		}
		req, err = loadRequest(ctx, tx, id)
		return err
	})
	return req, err
}

// checkSees exige que la persona vea el proyecto (las carpetas privadas no son de todos).
func checkSees(ctx context.Context, tx *sql.Tx, userID, projectID int64) error {
	a, err := userAccess(ctx, tx, userID, projectID)
	if err != nil {
		return err
	}
	if !a.CanRead() {
		return invalidInput("Esa persona no tiene acceso a esa carpeta privada. Compártesela primero.")
	}
	return nil
}

func checkActiveUser(ctx context.Context, tx *sql.Tx, id int64) error {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT is_active FROM users WHERE id = ?`, id).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !active) {
		return invalidInput("Esa persona no existe o su cuenta está desactivada.")
	}
	return err
}

const requestColumns = `r.id, r.title, r.body, coalesce(r.project_id, 0), coalesce(p.name, ''), r.folder,
	coalesce(r.assignee_id, 0), coalesce(a.display_name, ''), r.status, r.created_by, c.display_name, r.created_at, r.updated_at,
	r.estimate_minutes, coalesce(r.due_at, 0), r.progress, coalesce(r.resolved_at, 0)`

const requestFrom = ` FROM requests r JOIN users c ON c.id = r.created_by
	LEFT JOIN users a ON a.id = r.assignee_id LEFT JOIN projects p ON p.id = r.project_id `

func scanRequest(row scanner) (Request, error) {
	var (
		r                           Request
		created, upd, due, resolved int64
	)
	err := row.Scan(&r.ID, &r.Title, &r.Body, &r.ProjectID, &r.ProjectName, &r.Folder, &r.AssigneeID, &r.Assignee,
		&r.Status, &r.CreatedBy, &r.Author, &created, &upd, &r.EstimateMinutes, &due, &r.Progress, &resolved)
	if err != nil {
		return Request{}, err
	}
	r.CreatedAt, r.UpdatedAt = fromMillis(created), fromMillis(upd)
	if due != 0 {
		r.DueAt = fromMillis(due)
	}
	if resolved != 0 {
		r.ResolvedAt = fromMillis(resolved)
	}
	return r, nil
}

func loadRequest(ctx context.Context, tx *sql.Tx, id int64) (Request, error) {
	r, err := scanRequest(tx.QueryRowContext(ctx, `SELECT `+requestColumns+requestFrom+`WHERE r.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, notFound("la solicitud")
	}
	return r, err
}

// GetRequest devuelve una solicitud con sus mensajes, el más antiguo primero.
func (s *Service) GetRequest(ctx context.Context, id int64) (Request, error) {
	var r Request
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		if r, err = loadRequest(ctx, tx, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT m.id, m.user_id, u.display_name, m.body, m.created_at
			FROM request_comments m JOIN users u ON u.id = m.user_id WHERE m.request_id = ? ORDER BY m.created_at, m.id`, id)
		if err != nil {
			return fmt.Errorf("leer los mensajes: %w", err)
		}
		defer rows.Close()
		r.Comments = []RequestComment{}
		for rows.Next() {
			var (
				c  RequestComment
				at int64
			)
			if err := rows.Scan(&c.ID, &c.UserID, &c.Author, &c.Body, &at); err != nil {
				return err
			}
			c.CreatedAt = fromMillis(at)
			r.Comments = append(r.Comments, c)
		}
		return rows.Err()
	})
	return r, err
}

// RequestFilter elige qué solicitudes listar.
type RequestFilter struct {
	Status     string // vacío: todas menos las resueltas
	AssigneeID int64
	CreatedBy  int64
	Free       bool // solo las que nadie tomó
	All        bool // sin el tope de 500: para sumar horas y avance
	// Viewer deja fuera las de carpetas privadas que no ve.
	Viewer *rules.Actor
}

// ListRequests devuelve solicitudes, la que cambió más recientemente primero.
func (s *Service) ListRequests(ctx context.Context, f RequestFilter) ([]Request, error) {
	where, args := ` WHERE 1 = 1`, []any{}
	switch {
	case f.Status == "todas":
	case f.Status != "":
		where += ` AND r.status = ?`
		args = append(args, f.Status)
	default:
		where += ` AND r.status <> ?`
		args = append(args, RequestResolved)
	}
	if f.AssigneeID != 0 {
		where += ` AND r.assignee_id = ?`
		args = append(args, f.AssigneeID)
	}
	if f.CreatedBy != 0 {
		where += ` AND r.created_by = ?`
		args = append(args, f.CreatedBy)
	}
	if f.Free {
		where += ` AND r.assignee_id IS NULL`
	}
	cond, condArgs := visibleSQL("r.project_id", f.Viewer)
	where += cond
	args = append(args, condArgs...)
	limit := ` LIMIT 500`
	if f.All {
		limit = ""
	}
	out := []Request{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+requestColumns+requestFrom+where+` ORDER BY r.updated_at DESC, r.id DESC`+limit, args...)
		if err != nil {
			return fmt.Errorf("listar solicitudes: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRequest(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// PendingRequests cuenta lo que espera a una persona: las asignadas a ella sin
// terminar y las que pidió y están por revisar.
func (s *Service) PendingRequests(ctx context.Context, userID int64) (int, error) {
	n := 0
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			SELECT count(*) FROM requests
			WHERE (assignee_id = ? AND status IN (?, ?)) OR (created_by = ? AND status = ?)`,
			userID, RequestWorking, RequestOpen, userID, RequestReview).Scan(&n)
	})
	return n, err
}

// Acciones sobre una solicitud.
const (
	RequestTake    = "tomar"    // un modelador toma una libre
	RequestAssign  = "asignar"  // se la pasa a otra persona
	RequestDone    = "terminar" // por revisar
	RequestResolve = "resolver" // quien pidió la da por buena
	RequestReopen  = "reabrir"  // vuelve a en curso
)

// ChangeRequest cambia el estado o la persona asignada, deja un mensaje que lo
// cuenta y avisa a quien corresponda.
func (s *Service) ChangeRequest(ctx context.Context, actor rules.Actor, id int64, action string, assigneeID int64) (Request, error) {
	var req Request
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		r, err := loadRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := checkSeesRequest(ctx, tx, actor, r); err != nil {
			return err
		}
		me, err := loadUserName(ctx, tx, actor.UserID)
		if err != nil {
			return err
		}
		status, assignee := r.Status, r.AssigneeID
		var message string
		var notify []int64
		switch action {
		case RequestTake:
			if r.Status == RequestResolved {
				return invalidInput("La solicitud ya está resuelta.")
			}
			status, assignee = RequestWorking, actor.UserID
			message = me + " la tomó."
			notify = []int64{r.CreatedBy}
		case RequestAssign:
			if !actor.CanAssign {
				return errCannotAssign
			}
			if assigneeID == 0 {
				status, assignee = RequestOpen, 0
				message = me + " la dejó libre."
				break
			}
			if err := checkActiveUser(ctx, tx, assigneeID); err != nil {
				return err
			}
			if err := checkSees(ctx, tx, assigneeID, r.ProjectID); err != nil {
				return err
			}
			name, err := loadUserName(ctx, tx, assigneeID)
			if err != nil {
				return err
			}
			assignee = assigneeID
			if status == RequestOpen {
				status = RequestWorking
			}
			message = me + " se la asignó a " + name + "."
			notify = []int64{assigneeID}
		case RequestDone:
			if r.AssigneeID != actor.UserID && r.CreatedBy != actor.UserID && !actor.IsAdmin {
				return &rules.Error{Code: rules.CodeForbidden, Message: "Solo quien la hace puede marcarla por revisar."}
			}
			if r.Status == RequestResolved {
				return invalidInput("La solicitud ya está resuelta.")
			}
			status = RequestReview
			if assignee == 0 {
				assignee = actor.UserID
			}
			message = me + " la marcó como lista para revisar."
			notify = []int64{r.CreatedBy}
		case RequestResolve:
			if r.CreatedBy != actor.UserID && !actor.IsAdmin {
				return errNotRequester
			}
			status = RequestResolved
			message = me + " la marcó como resuelta."
			notify = []int64{r.CreatedBy, r.AssigneeID}
		case RequestReopen:
			if r.CreatedBy != actor.UserID && !actor.IsAdmin {
				return errNotRequester
			}
			status = RequestWorking
			if assignee == 0 {
				status = RequestOpen
			}
			message = me + " la volvió a abrir."
			notify = []int64{r.AssigneeID, r.CreatedBy}
		default:
			return invalidInput("Acción no válida.")
		}
		progress := r.Progress
		if status == RequestReview || status == RequestResolved {
			progress = 100
		}
		now := millis(s.now())
		var resolved any // NULL salvo al resolverla
		if status == RequestResolved {
			resolved = now
		}
		if _, err := tx.ExecContext(ctx, `UPDATE requests SET status = ?, assignee_id = ?, progress = ?, updated_at = ?, resolved_at = ? WHERE id = ?`,
			status, nullableID(assignee), progress, now, resolved, id); err != nil {
			return fmt.Errorf("cambiar la solicitud: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO request_comments(request_id, user_id, body, created_at) VALUES (?, ?, ?, ?)`,
			id, actor.UserID, eventMark+message, now); err != nil {
			return err
		}
		kind, text := noticeRequestChanged, message
		switch action {
		case RequestAssign:
			kind, text = noticeRequestAssigned, "te asignó"
		case RequestDone:
			kind = noticeRequestReview // con botones Aprobar y Devolver en WhatsApp
		}
		done := map[int64]bool{}
		for _, uid := range notify {
			if uid == 0 || done[uid] {
				continue
			}
			done[uid] = true
			if err := s.addNotice(ctx, tx, uid, actor.UserID, kind, 0, id, text); err != nil {
				return err
			}
		}
		if err := s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionRequestStatus, projectID: r.ProjectID, detail: r.Title + ": " + RequestStatusLabel(status)}); err != nil {
			return err
		}
		if progress != r.Progress {
			if err := s.logProgress(ctx, tx, actor.UserID, r, progress); err != nil {
				return err
			}
		}
		req, err = loadRequest(ctx, tx, id)
		return err
	})
	return req, err
}

func (s *Service) logProgress(ctx context.Context, tx *sql.Tx, userID int64, r Request, progress int) error {
	return s.addActivity(ctx, tx, activityEntry{userID: userID, action: actionRequestProgress, projectID: r.ProjectID,
		detail: fmt.Sprintf("%d|%d|%s", r.ID, progress, r.Title)})
}

// SetRequestProgress guarda el % que declara quien hace la solicitud (o el admin).
func (s *Service) SetRequestProgress(ctx context.Context, actor rules.Actor, id int64, progress int) (Request, error) {
	if progress < 0 || progress > 100 {
		return Request{}, invalidInput("El avance va de 0 a 100 %.")
	}
	var req Request
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		r, err := loadRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.AssigneeID != actor.UserID && !actor.IsAdmin {
			return &rules.Error{Code: rules.CodeForbidden, Message: "El avance lo marca quien hace la solicitud."}
		}
		if r.Status != RequestWorking {
			return invalidInput("Solo se marca el avance de una solicitud en curso.")
		}
		if progress == r.Progress {
			req = r
			return nil
		}
		me, err := loadUserName(ctx, tx, actor.UserID)
		if err != nil {
			return err
		}
		now := millis(s.now())
		if _, err := tx.ExecContext(ctx, `UPDATE requests SET progress = ?, updated_at = ? WHERE id = ?`, progress, now, id); err != nil {
			return fmt.Errorf("guardar el avance: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO request_comments(request_id, user_id, body, created_at) VALUES (?, ?, ?, ?)`,
			id, actor.UserID, fmt.Sprintf("%s%s marcó un avance de %d %%.", eventMark, me, progress), now); err != nil {
			return err
		}
		if err := s.logProgress(ctx, tx, actor.UserID, r, progress); err != nil {
			return err
		}
		req, err = loadRequest(ctx, tx, id)
		return err
	})
	return req, err
}

// PlanRequest cambia la estimación y la fecha. Lo hace quien la pidió, un
// desarrollador o el admin.
func (s *Service) PlanRequest(ctx context.Context, actor rules.Actor, id, estimateMinutes int64, due time.Time) (Request, error) {
	if err := checkPlan(estimateMinutes); err != nil {
		return Request{}, err
	}
	var req Request
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		r, err := loadRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if !actor.CanAssign && r.CreatedBy != actor.UserID {
			return errCannotAssign
		}
		if _, err := tx.ExecContext(ctx, `UPDATE requests SET estimate_minutes = ?, due_at = ?, updated_at = ? WHERE id = ?`,
			estimateMinutes, nullableTime(due), millis(s.now()), id); err != nil {
			return fmt.Errorf("guardar la estimación: %w", err)
		}
		req, err = loadRequest(ctx, tx, id)
		return err
	})
	return req, err
}

// CommentRequest agrega un mensaje a una solicitud y avisa a quien la pidió, a
// quien la tiene y a los mencionados.
func (s *Service) CommentRequest(ctx context.Context, actor rules.Actor, id int64, body string) error {
	body, err := checkText(body, "el mensaje", maxNoteRunes)
	if err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		r, err := loadRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := checkSeesRequest(ctx, tx, actor, r); err != nil {
			return err
		}
		now := millis(s.now())
		if _, err := tx.ExecContext(ctx, `INSERT INTO request_comments(request_id, user_id, body, created_at) VALUES (?, ?, ?, ?)`,
			id, actor.UserID, body, now); err != nil {
			return fmt.Errorf("guardar el mensaje: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE requests SET updated_at = ? WHERE id = ?`, now, id); err != nil {
			return err
		}
		mentioned := map[int64]bool{}
		for _, name := range Mentions(body) {
			var uid int64
			if tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ? AND is_active = 1`, name).Scan(&uid) == nil {
				mentioned[uid] = true
			}
		}
		if err := s.notifyMentions(ctx, tx, actor.UserID, body, noticeRequestMention, 0, id, "te mencionó en"); err != nil {
			return err
		}
		for _, uid := range []int64{r.CreatedBy, r.AssigneeID} {
			if uid != 0 && !mentioned[uid] {
				if err := s.addNotice(ctx, tx, uid, actor.UserID, noticeRequestComment, 0, id, "escribió en"); err != nil {
					return err
				}
				mentioned[uid] = true
			}
		}
		return nil
	})
}

func loadUserName(ctx context.Context, tx *sql.Tx, id int64) (string, error) {
	var name string
	err := tx.QueryRowContext(ctx, `SELECT display_name FROM users WHERE id = ?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound("el usuario")
	}
	return name, err
}

// checkSeesRequest: una solicitud de una carpeta privada que no ve es como si no
// existiera. Cubre las vías sin guarda de ruta, como responder por WhatsApp.
func checkSeesRequest(ctx context.Context, tx *sql.Tx, actor rules.Actor, r Request) error {
	a, err := projectAccess(ctx, tx, actor, r.ProjectID)
	if err != nil {
		return err
	}
	if !a.CanRead() {
		return notFound("La solicitud")
	}
	return nil
}
