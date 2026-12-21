package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"3d-vault/internal/rules"
)

// Note es una indicación escrita en el proyecto, en una carpeta o en un archivo.
// Path vacío es el proyecto entero.
type Note struct {
	ID          int64     `json:"id"`
	ProjectID   int64     `json:"project_id"`
	ProjectName string    `json:"project_name"`
	Path        string    `json:"path"`
	Body        string    `json:"body"`
	CreatedBy   int64     `json:"created_by"`
	Author      string    `json:"author"`
	CreatedAt   time.Time `json:"created_at"`
}

const (
	maxNoteRunes = 4000

	actionAddNote    = "agregar_nota"
	actionDeleteNote = "borrar_nota"
)

// mentionPattern encuentra @usuario; el usuario sigue las reglas de las cuentas.
var mentionPattern = regexp.MustCompile(`(^|[^\w@.])@([a-zA-Z0-9][a-zA-Z0-9._-]{1,31})`)

// Mentions devuelve los usuarios escritos con @ en un texto, sin repetir y en
// minúsculas. No comprueba que existan.
func Mentions(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		name := strings.TrimRight(strings.ToLower(m[2]), ".-_")
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func checkText(text, what string, max int) (string, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return "", invalidInput(fmt.Sprintf("Escribe %s.", what))
	}
	if utf8.RuneCountInString(text) > max {
		return "", invalidInput(fmt.Sprintf("El texto es demasiado largo (máximo %d caracteres).", max))
	}
	return text, nil
}

// notePath limpia la ruta de una nota: vacía para el proyecto entero.
func notePath(raw string) (rules.Path, error) {
	if strings.Trim(strings.TrimSpace(raw), `/\`) == "" {
		return rules.Path{}, nil
	}
	return cleanFolderPath(raw)
}

// AddNote escribe una nota y avisa a quienes menciona con @.
func (s *Service) AddNote(ctx context.Context, actor rules.Actor, projectID int64, rawPath, body string) (Note, error) {
	body, err := checkText(body, "la nota", maxNoteRunes)
	if err != nil {
		return Note{}, err
	}
	path, err := notePath(rawPath)
	if err != nil {
		return Note{}, err
	}
	var note Note
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		project, err := loadProject(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if project.Archived {
			return invalidInput("El proyecto está borrado: no se pueden agregar notas.")
		}
		now := s.now()
		res, err := tx.ExecContext(ctx, `
			INSERT INTO notes(project_id, path, path_key, body, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			projectID, path.Clean, path.Key, body, actor.UserID, millis(now))
		if err != nil {
			return fmt.Errorf("guardar la nota: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		where := path.Clean
		if where == "" {
			where = project.Name
		}
		if err := s.notifyMentions(ctx, tx, actor.UserID, body, noticeMention, id, 0, "en "+where); err != nil {
			return err
		}
		if err := s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionAddNote, projectID: projectID, detail: where}); err != nil {
			return err
		}
		note, err = loadNote(ctx, tx, id)
		return err
	})
	return note, err
}

const noteColumns = `n.id, n.project_id, p.name, n.path, n.body, n.created_by, u.display_name, n.created_at`

const noteFrom = ` FROM notes n JOIN projects p ON p.id = n.project_id JOIN users u ON u.id = n.created_by `

func scanNote(row scanner) (Note, error) {
	var (
		n  Note
		at int64
	)
	if err := row.Scan(&n.ID, &n.ProjectID, &n.ProjectName, &n.Path, &n.Body, &n.CreatedBy, &n.Author, &at); err != nil {
		return Note{}, err
	}
	n.CreatedAt = fromMillis(at)
	return n, nil
}

func loadNote(ctx context.Context, tx *sql.Tx, id int64) (Note, error) {
	n, err := scanNote(tx.QueryRowContext(ctx, `SELECT `+noteColumns+noteFrom+`WHERE n.id = ? AND n.deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, notFound("la nota")
	}
	return n, err
}

// ListNotes devuelve las notas de un lugar del proyecto, la más reciente primero.
func (s *Service) ListNotes(ctx context.Context, projectID int64, rawPath string) ([]Note, error) {
	path, err := notePath(rawPath)
	if err != nil {
		return nil, err
	}
	notes := []Note{}
	err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+noteColumns+noteFrom+`
			WHERE n.project_id = ? AND n.path_key = ? AND n.deleted_at IS NULL ORDER BY n.created_at DESC, n.id DESC`, projectID, path.Key)
		if err != nil {
			return fmt.Errorf("listar notas: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			n, err := scanNote(rows)
			if err != nil {
				return fmt.Errorf("leer nota: %w", err)
			}
			notes = append(notes, n)
		}
		return rows.Err()
	})
	return notes, err
}

// NoteCounts cuenta las notas de cada lugar de un proyecto, por clave de ruta
// ("" es el proyecto entero).
func (s *Service) NoteCounts(ctx context.Context, projectID int64) (map[string]int, error) {
	counts := map[string]int{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT path_key, count(*) FROM notes WHERE project_id = ? AND deleted_at IS NULL GROUP BY path_key`, projectID)
		if err != nil {
			return fmt.Errorf("contar notas: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				key string
				n   int
			)
			if err := rows.Scan(&key, &n); err != nil {
				return err
			}
			counts[key] = n
		}
		return rows.Err()
	})
	return counts, err
}

// DeleteNote borra una nota. Solo quien la escribió o un administrador.
func (s *Service) DeleteNote(ctx context.Context, actor rules.Actor, id int64) (Note, error) {
	var note Note
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		note, err = loadNote(ctx, tx, id)
		if err != nil {
			return err
		}
		if note.CreatedBy != actor.UserID && !actor.IsAdmin {
			return &rules.Error{Code: rules.CodeForbidden, Message: "Solo quien escribió la nota, o un administrador, puede borrarla."}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notes SET deleted_at = ? WHERE id = ?`, millis(s.now()), id); err != nil {
			return fmt.Errorf("borrar la nota: %w", err)
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionDeleteNote, projectID: note.ProjectID, detail: note.Path})
	})
	return note, err
}

// ---------- avisos ----------

// Clases de aviso.
const (
	noticeMention         = "mencion"
	noticeRequestMention  = "mencion_solicitud"
	noticeRequestAssigned = "solicitud_asignada"
	noticeRequestChanged  = "solicitud_cambio"
	noticeRequestComment  = "solicitud_mensaje"
	noticeUnlock          = "liberar" // text: la ruta del archivo
	noticeRequestReview   = "solicitud_revisar"
	noticeShared          = "compartida"
)

// Notice es un aviso para una persona.
type Notice struct {
	ID        int64
	Kind      string
	By        string
	Text      string
	Note      *Note
	RequestID int64
	Request   string
	AssetID   int64
	CreatedAt time.Time
	Seen      bool
}

// notifyMentions avisa a cada usuario activo mencionado, salvo a quien escribe
// y a quien no ve la carpeta privada de la nota o la solicitud.
func (s *Service) notifyMentions(ctx context.Context, tx *sql.Tx, by int64, body, kind string, noteID, requestID int64, text string) error {
	var projectID int64
	if noteID != 0 {
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM notes WHERE id = ?`, noteID).Scan(&projectID); err != nil {
			return fmt.Errorf("leer la nota: %w", err)
		}
	} else if requestID != 0 {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(project_id, 0) FROM requests WHERE id = ?`, requestID).Scan(&projectID); err != nil {
			return fmt.Errorf("leer la solicitud: %w", err)
		}
	}
	for _, name := range Mentions(body) {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ? AND is_active = 1`, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("buscar a @%s: %w", name, err)
		}
		if a, err := userAccess(ctx, tx, id, projectID); err != nil || !a.CanRead() {
			if err != nil {
				return err
			}
			continue
		}
		if err := s.addNotice(ctx, tx, id, by, kind, noteID, requestID, text); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) addNotice(ctx context.Context, tx *sql.Tx, userID, by int64, kind string, noteID, requestID int64, text string) error {
	if userID == by {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO notices(user_id, kind, by_user, note_id, request_id, text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, kind, by, nullableID(noteID), nullableID(requestID), text, millis(s.now()))
	if err != nil {
		return fmt.Errorf("guardar el aviso: %w", err)
	}
	return s.noticeWhatsApp(ctx, tx, userID, by, kind, noteID, requestID, text)
}

// UnseenNotices cuenta los avisos sin leer de una persona.
func (s *Service) UnseenNotices(ctx context.Context, userID int64) (int, error) {
	n := 0
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM notices WHERE user_id = ? AND seen_at IS NULL`, userID).Scan(&n)
	})
	return n, err
}

// ListNotices devuelve los últimos avisos de una persona, el más reciente primero.
func (s *Service) ListNotices(ctx context.Context, userID int64, limit int) ([]Notice, error) {
	out := []Notice{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT x.id, x.kind, u.display_name, x.text, coalesce(x.note_id, 0), coalesce(x.request_id, 0), coalesce(r.title, ''), coalesce(x.asset_id, 0), x.created_at, x.seen_at IS NOT NULL
			FROM notices x JOIN users u ON u.id = x.by_user LEFT JOIN requests r ON r.id = x.request_id
			WHERE x.user_id = ? ORDER BY x.created_at DESC, x.id DESC LIMIT ?`, userID, limit)
		if err != nil {
			return fmt.Errorf("listar avisos: %w", err)
		}
		type row struct {
			n      Notice
			noteID int64
		}
		var list []row
		for rows.Next() {
			var (
				r  row
				at int64
			)
			if err := rows.Scan(&r.n.ID, &r.n.Kind, &r.n.By, &r.n.Text, &r.noteID, &r.n.RequestID, &r.n.Request, &r.n.AssetID, &at, &r.n.Seen); err != nil {
				rows.Close()
				return err
			}
			r.n.CreatedAt = fromMillis(at)
			list = append(list, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range list {
			if r.noteID != 0 {
				// Una nota borrada ya no se muestra, pero el aviso queda.
				if note, err := scanNote(tx.QueryRowContext(ctx, `SELECT `+noteColumns+noteFrom+`WHERE n.id = ?`, r.noteID)); err == nil {
					r.n.Note = &note
				}
			}
			out = append(out, r.n)
		}
		return nil
	})
	return out, err
}

// MarkNoticesSeen da por leídos todos los avisos de una persona.
func (s *Service) MarkNoticesSeen(ctx context.Context, userID int64) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE notices SET seen_at = ? WHERE user_id = ? AND seen_at IS NULL`, millis(s.now()), userID)
		return err
	})
}
