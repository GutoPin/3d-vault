// Package vault implementa las operaciones de 3D-Vault sobre la base de datos y
// el contenido en Google Drive, aplicando las reglas de negocio de internal/rules. No
// sabe nada de HTTP.
package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"3d-vault/internal/auth"
	"3d-vault/internal/db"
	"3d-vault/internal/drive"
	"3d-vault/internal/events"
	"3d-vault/internal/rules"
	"3d-vault/internal/thumbs"
	"3d-vault/internal/whatsapp"
)

// Config configura un Service.
type Config struct {
	DB *db.DB
	// Drive guarda el contenido de los archivos, en la carpeta Folder.
	Drive       *drive.Client
	Folder      string
	Hub         *events.Hub
	MaxFileSize int64
	Argon       auth.Params
	// Thumbs guarda las miniaturas de los .blend. Sin él, no se generan.
	Thumbs *thumbs.Cache
	// Now permite fijar el reloj en tests. Por defecto, time.Now.
	Now func() time.Time
	// WhatsApp envía los avisos por WhatsApp; sin él, solo quedan en la campana.
	WhatsApp *whatsapp.Client
	// PublicURL es la dirección del sitio, para los enlaces de los mensajes.
	PublicURL string
}

// Service es seguro para uso concurrente.
type Service struct {
	db          *db.DB
	drive       *drive.Client
	folder      string
	hub         *events.Hub
	maxFileSize int64
	argon       auth.Params
	now         func() time.Time
	thumbs      *thumbs.Cache
	wa          *whatsapp.Client
	publicURL   string
	// thumbSem limita a una las miniaturas que se generan a la vez.
	thumbSem chan struct{}
	// refsSem limita a uno los .blend que se analizan a la vez: se leen enteros.
	refsSem chan struct{}
	// bg se cancela al detener el servidor: corta los análisis largos, que se
	// repiten al volver a arrancar.
	bg         context.Context
	stopBg     context.CancelFunc
	background sync.WaitGroup
	// afterVerify se llama tras comprobar el contenido en Drive, antes de la
	// transacción final. Solo lo usan los tests, para simular cambios durante la verificación.
	afterVerify func()
}

// New devuelve un Service.
func New(cfg Config) *Service {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	bg, stopBg := context.WithCancel(context.Background())
	s := &Service{
		db:          cfg.DB,
		drive:       cfg.Drive,
		folder:      cfg.Folder,
		hub:         cfg.Hub,
		maxFileSize: cfg.MaxFileSize,
		argon:       cfg.Argon,
		now:         now,
		thumbs:      cfg.Thumbs,
		thumbSem:    make(chan struct{}, 1),
		refsSem:     make(chan struct{}, 1),
		bg:          bg,
		stopBg:      stopBg,
		wa:          cfg.WhatsApp,
		publicURL:   strings.TrimSuffix(cfg.PublicURL, "/"),
	}
	if s.wa != nil {
		s.background.Go(func() { s.runWhatsApp(bg) })
	}
	return s
}

// Hub devuelve el avisador de eventos.
func (s *Service) Hub() *events.Hub {
	return s.hub
}

// Project agrupa los archivos de un trabajo.
type Project struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedBy   int64     `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	Archived    bool      `json:"archived"`
	// DeletedAt y DeletedBy dicen cuándo y quién borró el proyecto, si está
	// borrado (Archived).
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	DeletedBy string     `json:"deleted_by,omitempty"`
	// PurgedAt dice cuándo el administrador vació el proyecto borrado (purge
	// --project): ya no tiene versiones y no se puede recuperar.
	PurgedAt *time.Time `json:"purged_at,omitempty"`
	// EstimateMinutes: horas estimadas del proyecto (0 = la suma de sus
	// solicitudes). DueAt: fecha de entrega (cero = sin fecha).
	EstimateMinutes int64     `json:"estimate_minutes"`
	DueAt           time.Time `json:"due_at"`
	// OwnerID: dueño de una carpeta privada (0 = proyecto del equipo).
	OwnerID int64  `json:"owner_id,omitempty"`
	Owner   string `json:"owner,omitempty"`
	Private bool   `json:"private"`
	// Access: lo que puede hacer quien pidió la lista (VisibleProjects).
	Access Access `json:"access,omitempty"`
}

// Asset es un archivo con su última versión y su bloqueo.
type Asset struct {
	ID            int64       `json:"id"`
	ProjectID     int64       `json:"project_id"`
	Path          string      `json:"path"`
	Ext           string      `json:"ext"`
	HeadVersion   int64       `json:"head_version"`
	HeadVersionID int64       `json:"head_version_id"`
	FileSHA256    string      `json:"file_sha256"`
	SizeBytes     int64       `json:"size_bytes"`
	UploadedBy    string      `json:"uploaded_by"`
	UpdatedAt     time.Time   `json:"updated_at"`
	Lock          *rules.Lock `json:"lock,omitempty"`

	pathKey string
}

// Version es una copia inmutable de un archivo.
type Version struct {
	ID           int64     `json:"id"`
	AssetID      int64     `json:"asset_id"`
	Number       int64     `json:"number"`
	FileSHA256   string    `json:"file_sha256"`
	SizeBytes    int64     `json:"size_bytes"`
	Comment      string    `json:"comment"`
	UploadedByID int64     `json:"uploaded_by_id"`
	UploadedBy   string    `json:"uploaded_by"`
	CreatedAt    time.Time `json:"created_at"`
	RestoredFrom *int64    `json:"restored_from,omitempty"`
}

// Event es un cambio en un proyecto, usado para sincronizar.
type Event struct {
	Seq       int64           `json:"seq"`
	ProjectID int64           `json:"project_id"`
	Kind      string          `json:"kind"`
	AssetID   int64           `json:"asset_id"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// Tipos de evento.
const (
	EventAssetCreated = "asset_created"
	EventVersion      = "version_created"
	EventLocked       = "locked"
	EventUnlocked     = "unlocked"
	EventMoved        = "moved"
	EventDeleted      = "deleted"
)

// eventPayload describe un cambio. Lleva lo que un agente necesita sin consultar
// nada más, salvo el manifiesto.
type eventPayload struct {
	Path       string      `json:"path,omitempty"`
	OldPath    string      `json:"old_path,omitempty"`
	Version    int64       `json:"version,omitempty"`
	VersionID  int64       `json:"version_id,omitempty"`
	FileSHA256 string      `json:"file_sha256,omitempty"`
	SizeBytes  int64       `json:"size_bytes,omitempty"`
	Comment    string      `json:"comment,omitempty"`
	ActorName  string      `json:"actor_name,omitempty"`
	Lock       *rules.Lock `json:"lock,omitempty"`
	Forced     bool        `json:"forced,omitempty"`
}

// Acciones del registro de actividad (regla 10).
const (
	actionCreateProject  = "crear_proyecto"
	actionShareProject   = "compartir_carpeta"
	actionUnshareProject = "dejar_de_compartir"
	actionCreateAsset    = "crear_archivo"
	actionUpload         = "subir_version"
	actionRestore        = "restaurar_version"
	actionMove           = "mover_archivo"
	actionDelete         = "borrar_archivo"
	actionLock           = "bloquear"
	actionTakeover       = "tomar_bloqueo"
	actionUnlock         = "liberar"
	actionForceUnlock    = "forzar_desbloqueo"
	actionCreateUser     = "crear_usuario"
	actionUpdateUser     = "modificar_usuario"
	actionSetPassword    = "cambiar_contrasena"
	actionCreateToken    = "crear_token"
	actionRevokeToken    = "revocar_token"
)

func notFound(what string) error {
	return &rules.Error{Code: rules.CodeNotFound, Message: what + " no existe."}
}

func invalidInput(message string) error {
	return &rules.Error{Code: rules.CodeInvalidInput, Message: message}
}

func millis(t time.Time) int64 {
	return t.UnixMilli()
}

func fromMillis(ms int64) time.Time {
	return time.UnixMilli(ms)
}

// activityEntry es una fila del registro de actividad.
type activityEntry struct {
	userID    int64
	action    string
	projectID int64
	assetID   int64
	versionID int64
	detail    string
}

func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (s *Service) addActivity(ctx context.Context, tx *sql.Tx, e activityEntry) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO activity(user_id, action, project_id, asset_id, version_id, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.userID, e.action, nullableID(e.projectID), nullableID(e.assetID), nullableID(e.versionID), e.detail, millis(s.now()))
	if err != nil {
		return fmt.Errorf("registrar actividad: %w", err)
	}
	return nil
}

func (s *Service) addEvent(ctx context.Context, tx *sql.Tx, projectID int64, kind string, assetID int64, payload eventPayload) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("codificar evento: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO events(project_id, kind, asset_id, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		projectID, kind, nullableID(assetID), string(raw), millis(s.now()))
	if err != nil {
		return fmt.Errorf("registrar evento: %w", err)
	}
	return nil
}

// projectName valida el nombre de un proyecto, que será una carpeta local, y
// devuelve también su clave sin distinguir mayúsculas.
func projectName(name string) (clean, key string, err error) {
	parsed, err := rules.NormalizePath(strings.TrimSpace(name))
	if err != nil {
		var ruleErr *rules.Error
		if errors.As(err, &ruleErr) {
			return "", "", invalidInput("Nombre de proyecto no válido: " + ruleErr.Message)
		}
		return "", "", err
	}
	if strings.Contains(parsed.Clean, "/") {
		return "", "", invalidInput("El nombre del proyecto no puede contener «/».")
	}
	return parsed.Clean, parsed.Key, nil
}

// CreateProject crea un proyecto del equipo.
func (s *Service) CreateProject(ctx context.Context, actor rules.Actor, name, description string) (Project, error) {
	return s.createProject(ctx, actor, name, description, 0)
}

// createProject crea un proyecto; con ownerID, una carpeta privada de esa persona.
func (s *Service) createProject(ctx context.Context, actor rules.Actor, name, description string, ownerID int64) (Project, error) {
	clean, key, err := projectName(name)
	if err != nil {
		return Project{}, err
	}
	now := s.now()
	project := Project{Name: clean, Description: strings.TrimSpace(description), CreatedBy: actor.UserID, CreatedAt: fromMillis(millis(now)),
		OwnerID: ownerID, Private: ownerID != 0, Access: AccessFull}

	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var archived bool
		var owner sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT archived, owner_id FROM projects WHERE name_key = ?`, key).Scan(&archived, &owner)
		if err == nil && owner.Valid && owner.Int64 != actor.UserID && !actor.IsAdmin {
			// Es la carpeta privada de otra persona: el mismo texto que un proyecto, sin decir de quién.
			return &rules.Error{Code: rules.CodeNameExists, Message: fmt.Sprintf("Ya existe un proyecto llamado «%s».", clean)}
		}
		if err == nil && archived {
			return &rules.Error{Code: rules.CodeNameExists, Message: fmt.Sprintf("Ya hay un proyecto borrado llamado «%s». Recupéralo en Proyectos borrados, o usa otro nombre.", clean)}
		}
		if err == nil {
			return &rules.Error{Code: rules.CodeNameExists, Message: fmt.Sprintf("Ya existe un proyecto llamado «%s».", clean)}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("consultar proyecto: %w", err)
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO projects(name, name_key, description, created_by, created_at, owner_id) VALUES (?, ?, ?, ?, ?, ?)`,
			clean, key, project.Description, actor.UserID, millis(now), nullableID(ownerID))
		if err != nil {
			return fmt.Errorf("crear proyecto: %w", err)
		}
		project.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("leer id del proyecto: %w", err)
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionCreateProject, projectID: project.ID, detail: clean})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// ListProjects devuelve los proyectos por nombre.
func (s *Service) ListProjects(ctx context.Context) ([]Project, error) {
	projects := []Project{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT `+projectColumns+` FROM projects ORDER BY name_key`)
		if err != nil {
			return fmt.Errorf("listar proyectos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanProject(rows)
			if err != nil {
				return err
			}
			projects = append(projects, p)
		}
		return rows.Err()
	})
	return projects, err
}

// GetProject devuelve un proyecto.
func (s *Service) GetProject(ctx context.Context, id int64) (Project, error) {
	var p Project
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		p, err = loadProject(ctx, tx, id)
		return err
	})
	return p, err
}

type scanner interface {
	Scan(dest ...any) error
}

// projectColumns son las columnas que lee scanProject.
const projectColumns = `id, name, description, created_by, created_at, archived, deleted_at,
	COALESCE((SELECT display_name FROM users WHERE id = deleted_by), ''), purged_at, estimate_minutes, COALESCE(due_at, 0),
	COALESCE(owner_id, 0), COALESCE((SELECT display_name FROM users WHERE id = owner_id), '')`

func scanProject(row scanner) (Project, error) {
	var (
		p         Project
		createdAt int64
		deletedAt sql.NullInt64
		purgedAt  sql.NullInt64
		due       int64
	)
	if err := row.Scan(&p.ID, &p.Name, &p.Description, &p.CreatedBy, &createdAt, &p.Archived, &deletedAt, &p.DeletedBy, &purgedAt, &p.EstimateMinutes, &due, &p.OwnerID, &p.Owner); err != nil {
		return Project{}, err
	}
	p.Private = p.OwnerID != 0
	p.CreatedAt = fromMillis(createdAt)
	if due != 0 {
		p.DueAt = fromMillis(due)
	}
	if deletedAt.Valid {
		t := fromMillis(deletedAt.Int64)
		p.DeletedAt = &t
	}
	if purgedAt.Valid {
		t := fromMillis(purgedAt.Int64)
		p.PurgedAt = &t
	}
	return p, nil
}

func loadProject(ctx context.Context, tx *sql.Tx, id int64) (Project, error) {
	p, err := scanProject(tx.QueryRowContext(ctx, `
		SELECT `+projectColumns+` FROM projects WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, notFound("El proyecto")
	}
	if err != nil {
		return Project{}, fmt.Errorf("leer proyecto: %w", err)
	}
	return p, nil
}

const assetColumns = `
	a.id, a.project_id, a.path, a.path_key, a.ext, a.head_version,
	v.id, v.file_sha256, v.size_bytes, v.created_at, vu.display_name,
	l.user_id, lu.username, lu.display_name, l.client_id, l.client_name, l.locked_at`

// assetFrom une cada archivo con su última versión y su bloqueo. Omite los
// borrados, de modo que para el resto del paquete un archivo borrado no existe.
const assetFrom = `
	FROM assets a
	JOIN versions v ON v.asset_id = a.id AND v.number = a.head_version
	JOIN users vu ON vu.id = v.uploaded_by
	LEFT JOIN locks l ON l.asset_id = a.id
	LEFT JOIN users lu ON lu.id = l.user_id
	WHERE a.deleted_at IS NULL`

func scanAsset(row scanner) (Asset, error) {
	var (
		a         Asset
		updatedAt int64
		lockUser  sql.NullInt64
		username  sql.NullString
		lockName  sql.NullString
		clientID  sql.NullString
		client    sql.NullString
		lockedAt  sql.NullInt64
	)
	err := row.Scan(
		&a.ID, &a.ProjectID, &a.Path, &a.pathKey, &a.Ext, &a.HeadVersion,
		&a.HeadVersionID, &a.FileSHA256, &a.SizeBytes, &updatedAt, &a.UploadedBy,
		&lockUser, &username, &lockName, &clientID, &client, &lockedAt,
	)
	if err != nil {
		return Asset{}, err
	}
	a.UpdatedAt = fromMillis(updatedAt)
	if lockUser.Valid {
		a.Lock = &rules.Lock{
			UserID:      lockUser.Int64,
			Username:    username.String,
			DisplayName: lockName.String,
			ClientID:    clientID.String,
			ClientName:  client.String,
			LockedAt:    fromMillis(lockedAt.Int64),
		}
	}
	return a, nil
}

func loadAsset(ctx context.Context, tx *sql.Tx, id int64) (Asset, error) {
	a, err := scanAsset(tx.QueryRowContext(ctx, `SELECT `+assetColumns+assetFrom+` AND a.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		// El de un proyecto vaciado sigue en la base sin versiones: se explica por qué.
		var projectID int64
		if tx.QueryRowContext(ctx, `SELECT project_id FROM assets WHERE id = ?`, id).Scan(&projectID) == nil {
			if p, err := loadProject(ctx, tx, projectID); err == nil && p.PurgedAt != nil {
				return Asset{}, purgedError(p)
			}
		}
		return Asset{}, notFound("El archivo")
	}
	if err != nil {
		return Asset{}, fmt.Errorf("leer archivo: %w", err)
	}
	return a, nil
}

// GetAsset devuelve un archivo.
func (s *Service) GetAsset(ctx context.Context, id int64) (Asset, error) {
	var a Asset
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		a, err = loadAsset(ctx, tx, id)
		return err
	})
	return a, err
}

// Snapshot es el estado completo de un proyecto en un instante.
type Snapshot struct {
	ProjectID   int64   `json:"project_id"`
	Seq         int64   `json:"seq"`
	ServerEpoch string  `json:"server_epoch"`
	Assets      []Asset `json:"assets"`
	// Folders son las carpetas creadas a propósito, aunque estén vacías. Las que
	// tienen archivos se deducen de las rutas de Assets.
	Folders []Folder `json:"folders"`
}

// GetSnapshot devuelve el estado de un proyecto. seq y los archivos salen de la
// misma transacción: un agente que luego pida eventos desde seq no pierde ni
// repite ningún cambio.
func (s *Service) GetSnapshot(ctx context.Context, projectID int64) (Snapshot, error) {
	snap := Snapshot{ProjectID: projectID, Assets: []Asset{}, Folders: []Folder{}}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		if _, err := loadProject(ctx, tx, projectID); err != nil {
			return err
		}
		var err error
		if snap.Seq, err = latestSeq(ctx, tx); err != nil {
			return err
		}
		if snap.ServerEpoch, err = readMeta(ctx, tx, db.MetaServerEpoch); err != nil {
			return err
		}

		if snap.Folders, err = listFolders(ctx, tx, projectID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+assetColumns+assetFrom+` AND a.project_id = ? ORDER BY a.path_key`, projectID)
		if err != nil {
			return fmt.Errorf("listar archivos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAsset(rows)
			if err != nil {
				return fmt.Errorf("leer archivo: %w", err)
			}
			snap.Assets = append(snap.Assets, a)
		}
		return rows.Err()
	})
	return snap, err
}

// CurrentSeq devuelve el número del último evento.
func (s *Service) CurrentSeq(ctx context.Context) (int64, error) {
	var seq int64
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		seq, err = latestSeq(ctx, tx)
		return err
	})
	return seq, err
}

func latestSeq(ctx context.Context, tx *sql.Tx) (int64, error) {
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&seq); err != nil {
		return 0, fmt.Errorf("leer secuencia: %w", err)
	}
	return seq, nil
}

func readMeta(ctx context.Context, tx *sql.Tx, key string) (string, error) {
	var value string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value); err != nil {
		return "", fmt.Errorf("leer meta %s: %w", key, err)
	}
	return value, nil
}

// ErrEventsPruned indica que los eventos pedidos ya se eliminaron: hay que pedir
// un snapshot nuevo.
var ErrEventsPruned = errors.New("los eventos pedidos ya no están disponibles")

// EventPage es el resultado de consultar eventos.
type EventPage struct {
	Events      []Event `json:"events"`
	Seq         int64   `json:"seq"`
	ServerEpoch string  `json:"server_epoch"`
}

const maxEventsPerPage = 500

// EventsSince devuelve hasta una página de eventos posteriores a since, solo de
// los proyectos indicados, o de todos si no se indica ninguno. Seq es el valor con
// el que continuar: el último evento devuelto o, si no hay más, el último del
// servidor, aunque sea de un proyecto que no interesa.
func (s *Service) EventsSince(ctx context.Context, projectIDs []int64, since int64) (EventPage, error) {
	page := EventPage{Events: []Event{}, Seq: since}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		floorText, err := readMeta(ctx, tx, db.MetaEventsFloor)
		if err != nil {
			return err
		}
		var floor int64
		if _, err := fmt.Sscan(floorText, &floor); err != nil {
			return fmt.Errorf("interpretar %s: %w", db.MetaEventsFloor, err)
		}
		if since < floor {
			return ErrEventsPruned
		}
		if page.ServerEpoch, err = readMeta(ctx, tx, db.MetaServerEpoch); err != nil {
			return err
		}

		query := `SELECT seq, project_id, kind, asset_id, payload_json, created_at FROM events WHERE seq > ?`
		args := []any{since}
		if len(projectIDs) > 0 {
			query += ` AND project_id IN (` + placeholders(len(projectIDs)) + `)`
			for _, id := range projectIDs {
				args = append(args, id)
			}
		}
		query += fmt.Sprintf(` ORDER BY seq LIMIT %d`, maxEventsPerPage)

		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("consultar eventos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				e         Event
				assetID   sql.NullInt64
				payload   string
				createdAt int64
			)
			if err := rows.Scan(&e.Seq, &e.ProjectID, &e.Kind, &assetID, &payload, &createdAt); err != nil {
				return fmt.Errorf("leer evento: %w", err)
			}
			e.AssetID = assetID.Int64
			e.Payload = json.RawMessage(payload)
			e.CreatedAt = fromMillis(createdAt)
			page.Events = append(page.Events, e)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		if len(page.Events) == maxEventsPerPage {
			page.Seq = page.Events[len(page.Events)-1].Seq
			return nil
		}
		page.Seq, err = latestSeq(ctx, tx)
		return err
	})
	return page, err
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ProjectSummary es un proyecto con sus totales, para la lista de proyectos.
type ProjectSummary struct {
	Project
	Assets     int
	Locked     int
	TotalBytes int64
	LastUpload *time.Time
}

// ProjectSummaries devuelve los proyectos con sus totales actuales, sin contar
// archivos borrados ni versiones anteriores.
func (s *Service) ProjectSummaries(ctx context.Context) ([]ProjectSummary, error) {
	summaries := []ProjectSummary{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT p.id, p.name, p.description, p.created_by, p.created_at, p.archived,
				COUNT(a.id), COUNT(l.asset_id), COALESCE(SUM(v.size_bytes), 0), MAX(v.created_at)
			FROM projects p
			LEFT JOIN assets a ON a.project_id = p.id AND a.deleted_at IS NULL
			LEFT JOIN versions v ON v.asset_id = a.id AND v.number = a.head_version
			LEFT JOIN locks l ON l.asset_id = a.id
			GROUP BY p.id
			ORDER BY p.name_key`)
		if err != nil {
			return fmt.Errorf("resumir proyectos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				sum       ProjectSummary
				createdAt int64
				last      sql.NullInt64
			)
			if err := rows.Scan(&sum.ID, &sum.Name, &sum.Description, &sum.CreatedBy, &createdAt, &sum.Archived,
				&sum.Assets, &sum.Locked, &sum.TotalBytes, &last); err != nil {
				return fmt.Errorf("leer resumen: %w", err)
			}
			sum.CreatedAt = fromMillis(createdAt)
			if last.Valid {
				t := fromMillis(last.Int64)
				sum.LastUpload = &t
			}
			summaries = append(summaries, sum)
		}
		return rows.Err()
	})
	return summaries, err
}

// ProjectStorage es el espacio que usa un proyecto en Drive.
type ProjectStorage struct {
	ID   int64
	Name string
	// Assets cuenta los archivos actuales; Versions, todas las guardadas, también
	// las de archivos borrados que aún no se han purgado.
	Assets       int
	Versions     int
	CurrentBytes int64
	// StoredBytes es lo que ocupan en Drive los contenidos distintos que usa. Uno
	// compartido con otro proyecto cuenta en los dos.
	StoredBytes int64
}

// StorageUsage es el espacio usado en Drive.
type StorageUsage struct {
	StoredBytes int64
	FreeBytes   int64
	DiskBytes   int64
	FreeKnown   bool
	Assets      int
	Versions    int
	Projects    []ProjectStorage
}

// StorageUsage calcula el espacio usado en Drive, total y por proyecto.
func (s *Service) StorageUsage(ctx context.Context) (StorageUsage, error) {
	var usage StorageUsage
	free, total, err := s.DiskSpace(ctx)
	usage.FreeBytes, usage.DiskBytes, usage.FreeKnown = free, total, err == nil

	err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM blobs`).Scan(&usage.StoredBytes); err != nil {
			return fmt.Errorf("sumar trozos: %w", err)
		}
		// ponytail: recorre todas las versiones en cada visita. Es una página de
		// administración; si se vuelve lenta, guardar los totales al subir.
		rows, err := tx.QueryContext(ctx, `
			SELECT p.id, p.name,
				(SELECT COUNT(*) FROM assets a WHERE a.project_id = p.id AND a.deleted_at IS NULL),
				(SELECT COUNT(*) FROM versions v JOIN assets a ON a.id = v.asset_id WHERE a.project_id = p.id),
				(SELECT COALESCE(SUM(v.size_bytes), 0) FROM assets a
					JOIN versions v ON v.asset_id = a.id AND v.number = a.head_version
					WHERE a.project_id = p.id AND a.deleted_at IS NULL),
				(SELECT COALESCE(SUM(b.size), 0) FROM blobs b WHERE b.sha256 IN (
					SELECT v.file_sha256 FROM assets a
					JOIN versions v ON v.asset_id = a.id
					WHERE a.project_id = p.id))
			FROM projects p
			ORDER BY p.name_key`)
		if err != nil {
			return fmt.Errorf("calcular el uso por proyecto: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var p ProjectStorage
			if err := rows.Scan(&p.ID, &p.Name, &p.Assets, &p.Versions, &p.CurrentBytes, &p.StoredBytes); err != nil {
				return fmt.Errorf("leer el uso de un proyecto: %w", err)
			}
			usage.Assets += p.Assets
			usage.Versions += p.Versions
			usage.Projects = append(usage.Projects, p)
		}
		return rows.Err()
	})
	return usage, err
}
