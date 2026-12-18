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

	"3d-vault/internal/auth"
	"3d-vault/internal/rules"
)

const (
	minPasswordRunes = 1
	maxPasswordBytes = 1024
	maxNameRunes     = 100
)

var (
	usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)
	phonePattern    = regexp.MustCompile(`^\+?[0-9]{8,15}$`)
)

// Roles. Todos trabajan igual con los archivos; admin y desarrollador además
// crean y asignan solicitudes, y solo el admin administra.
const (
	RoleAdmin     = "admin"
	RoleModeler   = "modelador"
	RoleDeveloper = "desarrollador"
)

// RoleLabel es el nombre de un rol para mostrar.
func RoleLabel(role string) string {
	switch role {
	case RoleAdmin:
		return "Administrador"
	case RoleDeveloper:
		return "Desarrollador"
	}
	return "Modelador"
}

func checkRole(role string) (string, error) {
	switch role {
	case "":
		return RoleModeler, nil
	case RoleAdmin, RoleModeler, RoleDeveloper:
		return role, nil
	}
	return "", invalidInput("Rol no válido.")
}

// checkPhone acepta el número con espacios, guiones o paréntesis y lo deja solo
// con dígitos (y el + del código de país). Vacío: sin teléfono.
func checkPhone(raw string) (string, error) {
	phone := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" -().", r) {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	if phone != "" && !phonePattern.MatchString(phone) {
		return "", invalidInput("Escribe el teléfono con su código de país, por ejemplo +51 987 654 321.")
	}
	return phone, nil
}

// User es una cuenta. El admin crea las cuentas: no hay registro público.
type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	// IsAdmin sale de Role; se mantiene porque lo leen la app y Blender.
	IsAdmin      bool      `json:"is_admin"`
	IsSuper      bool      `json:"is_super,omitempty"` // super admin: un admin con esta marca
	Phone        string    `json:"phone"`
	WhatsApp     bool      `json:"whatsapp"` // recibe los avisos por WhatsApp
	IsActive     bool      `json:"is_active"`
	CreatedAt    time.Time `json:"created_at"`
	PasswordHash string    `json:"-"`
}

// CanAssign dice si puede crear y asignar solicitudes.
func (u User) CanAssign() bool { return u.Role == RoleAdmin || u.Role == RoleDeveloper }

// RoleLabel es el rol para mostrar.
func (u User) RoleLabel() string {
	if u.IsSuper {
		return "Super admin"
	}
	return RoleLabel(u.Role)
}

// Actor es la cuenta como autora de una acción.
func (u User) Actor() rules.Actor {
	return rules.Actor{UserID: u.ID, IsAdmin: u.IsAdmin, CanAssign: u.CanAssign()}
}

// NewUserInput describe una cuenta nueva. Role vacío: modelador.
type NewUserInput struct {
	Username    string
	DisplayName string
	Password    string
	Role        string
}

func checkPassword(password string) error {
	if utf8.RuneCountInString(password) < minPasswordRunes {
		return invalidInput("Escribe una contraseña.")
	}
	if len(password) > maxPasswordBytes {
		return invalidInput("La contraseña es demasiado larga.")
	}
	return nil
}

func normalizeUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// CreateUser crea una cuenta. actorID es 0 cuando la crea un comando de consola,
// como create-admin: en ese caso la actividad se atribuye a la cuenta creada.
func (s *Service) CreateUser(ctx context.Context, actorID int64, in NewUserInput) (User, error) {
	username := normalizeUsername(in.Username)
	if !usernamePattern.MatchString(username) {
		return User{}, invalidInput("El usuario debe tener de 2 a 32 caracteres: letras, números, puntos, guiones o guiones bajos.")
	}
	display := cleanDisplayName(in.DisplayName, username)
	if utf8.RuneCountInString(display) > maxNameRunes {
		return User{}, invalidInput(fmt.Sprintf("El nombre no puede superar los %d caracteres.", maxNameRunes))
	}
	if err := checkPassword(in.Password); err != nil {
		return User{}, err
	}
	role, err := checkRole(in.Role)
	if err != nil {
		return User{}, err
	}
	hash, err := auth.HashPassword(s.argon, in.Password)
	if err != nil {
		return User{}, err
	}

	now := s.now()
	user := User{Username: username, DisplayName: display, Role: role, IsAdmin: role == RoleAdmin, IsActive: true, CreatedAt: fromMillis(millis(now)), PasswordHash: hash}
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE username = ?`, username).Scan(&exists)
		if err == nil {
			return &rules.Error{Code: rules.CodeNameExists, Message: fmt.Sprintf("El usuario «%s» ya existe.", username)}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("consultar usuario: %w", err)
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO users(username, display_name, password_hash, role, is_active, created_at) VALUES (?, ?, ?, ?, 1, ?)`,
			username, display, hash, role, millis(now))
		if err != nil {
			return fmt.Errorf("crear usuario: %w", err)
		}
		user.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("leer id del usuario: %w", err)
		}

		author := actorID
		if author == 0 {
			author = user.ID
		}
		return s.addActivity(ctx, tx, activityEntry{userID: author, action: actionCreateUser, detail: username})
	})
	if err != nil {
		return User{}, err
	}
	return user, nil
}

const userColumns = `id, username, display_name, role, phone, whatsapp, is_active, created_at, password_hash, is_super`

func scanUser(row scanner) (User, error) {
	var (
		u         User
		createdAt int64
	)
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.Phone, &u.WhatsApp, &u.IsActive, &createdAt, &u.PasswordHash, &u.IsSuper); err != nil {
		return User{}, err
	}
	u.IsAdmin = u.Role == RoleAdmin
	u.CreatedAt = fromMillis(createdAt)
	return u, nil
}

// GetUser devuelve una cuenta.
func (s *Service) GetUser(ctx context.Context, id int64) (User, error) {
	var u User
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		u, err = scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, notFound("El usuario")
	}
	if err != nil {
		return User{}, fmt.Errorf("leer usuario: %w", err)
	}
	return u, nil
}

// ListUsers devuelve las cuentas por nombre de usuario.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	users := []User{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY username`)
		if err != nil {
			return fmt.Errorf("listar usuarios: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanUser(rows)
			if err != nil {
				return fmt.Errorf("leer usuario: %w", err)
			}
			users = append(users, u)
		}
		return rows.Err()
	})
	return users, err
}

// HasAdmin indica si existe algún administrador activo.
func (s *Service) HasAdmin(ctx context.Context) (bool, error) {
	var count int
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND is_active = 1`).Scan(&count)
	})
	if err != nil {
		return false, fmt.Errorf("contar administradores: %w", err)
	}
	return count > 0, nil
}

// dummyPasswordHash se verifica cuando el usuario no existe, para que el tiempo de
// respuesta no revele qué usuarios existen.
func (s *Service) dummyPasswordHash() (string, error) {
	return auth.HashPassword(s.argon, "usuario-inexistente")
}

// Authenticate comprueba usuario y contraseña. Devuelve ok=false sin distinguir si
// falló el usuario, la contraseña o si la cuenta está desactivada.
func (s *Service) Authenticate(ctx context.Context, username, password string) (User, bool, error) {
	if len(password) > maxPasswordBytes {
		return User{}, false, nil
	}
	var u User
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		u, err = scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, normalizeUsername(username)))
		return err
	})
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return User{}, false, fmt.Errorf("leer usuario: %w", err)
	}

	hash := u.PasswordHash
	if !exists {
		if hash, err = s.dummyPasswordHash(); err != nil {
			return User{}, false, err
		}
	}
	matches, err := auth.VerifyPassword(hash, password)
	if err != nil {
		return User{}, false, fmt.Errorf("verificar contraseña: %w", err)
	}
	if !exists || !matches || !u.IsActive {
		return User{}, false, nil
	}
	return u, true, nil
}

// SetActive activa o desactiva una cuenta. Sus bloqueos siguen vigentes hasta que
// un admin los fuerce: pueden proteger trabajo sin subir.
func (s *Service) SetActive(ctx context.Context, actorID, userID int64, active bool) error {
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		target, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, userID))
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("El usuario")
		}
		if err != nil {
			return fmt.Errorf("leer usuario: %w", err)
		}
		if err := checkTouchSuper(ctx, tx, actorID, target); err != nil {
			return err
		}
		if !active {
			if err := checkLastSuper(ctx, tx, target); err != nil {
				return err
			}
		}
		if !active && target.IsAdmin {
			var admins int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND is_active = 1`).Scan(&admins); err != nil {
				return fmt.Errorf("contar administradores: %w", err)
			}
			if admins <= 1 && target.IsActive {
				return &rules.Error{Code: rules.CodeLastAdmin, Message: "No se puede desactivar al único administrador."}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET is_active = ? WHERE id = ?`, active, userID); err != nil {
			return fmt.Errorf("actualizar usuario: %w", err)
		}
		if !active {
			// Sus bloqueos se liberan: nadie más podría tocar esos archivos y seguirían sumando horas.
			if err := s.releaseLocksOf(ctx, tx, rules.Actor{UserID: actorID, IsAdmin: true}, userID); err != nil {
				return err
			}
		}
		detail := target.Username + ": desactivado"
		if active {
			detail = target.Username + ": activado"
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actorID, action: actionUpdateUser, detail: detail})
	})
	if err == nil && !active {
		s.hub.Notify()
	}
	return err
}

// UpdateUser cambia el nombre visible y el rol de una cuenta (lo hace el admin).
// Siempre queda al menos un administrador activo.
func (s *Service) UpdateUser(ctx context.Context, actorID, userID int64, displayName, role, phone string) error {
	role, err := checkRole(role)
	if err != nil {
		return err
	}
	phone, err = checkPhone(phone)
	if err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		target, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, userID))
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("El usuario")
		}
		if err != nil {
			return fmt.Errorf("leer usuario: %w", err)
		}
		display := cleanDisplayName(displayName, target.Username)
		if utf8.RuneCountInString(display) > maxNameRunes {
			return invalidInput(fmt.Sprintf("El nombre no puede superar los %d caracteres.", maxNameRunes))
		}
		if err := checkTouchSuper(ctx, tx, actorID, target); err != nil {
			return err
		}
		if role != RoleAdmin {
			if err := checkLastSuper(ctx, tx, target); err != nil {
				return err
			}
		}
		if target.IsAdmin && role != RoleAdmin && target.IsActive {
			var admins int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND is_active = 1`).Scan(&admins); err != nil {
				return fmt.Errorf("contar administradores: %w", err)
			}
			if admins <= 1 {
				return &rules.Error{Code: rules.CodeLastAdmin, Message: "Tiene que quedar al menos un administrador."}
			}
		}
		// Quien deja de ser admin deja de ser super admin.
		if _, err := tx.ExecContext(ctx, `UPDATE users SET display_name = ?, role = ?, phone = ?, is_super = is_super AND ? = 'admin' WHERE id = ?`, display, role, phone, role, userID); err != nil {
			return fmt.Errorf("actualizar usuario: %w", err)
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actorID, action: actionUpdateUser, detail: target.Username + ": " + RoleLabel(role)})
	})
}

// checkTouchSuper: a un super admin solo lo cambia otro super admin (o él mismo).
func checkTouchSuper(ctx context.Context, tx *sql.Tx, actorID int64, target User) error {
	if !target.IsSuper || actorID == target.ID {
		return nil
	}
	var super bool
	if err := tx.QueryRowContext(ctx, `SELECT is_super FROM users WHERE id = ?`, actorID).Scan(&super); err != nil {
		return fmt.Errorf("leer quién lo pide: %w", err)
	}
	if !super {
		return &rules.Error{Code: rules.CodeForbidden, Message: "Solo un super admin puede cambiar a otro super admin."}
	}
	return nil
}

// checkLastSuper: si ya hay super admin, siempre queda uno activo. Si no, un
// admin cualquiera podría nombrarse el primero.
func checkLastSuper(ctx context.Context, tx *sql.Tx, target User) error {
	if !target.IsSuper || !target.IsActive {
		return nil
	}
	var supers int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE is_super = 1 AND is_active = 1`).Scan(&supers); err != nil {
		return fmt.Errorf("contar super admins: %w", err)
	}
	if supers <= 1 {
		return &rules.Error{Code: rules.CodeLastAdmin, Message: "Es el único super admin. Nombra a otro antes."}
	}
	return nil
}

// SetSuper nombra o quita a un super admin. Mientras no haya ninguno, cualquier
// admin nombra al primero; después, solo un super admin. Siempre queda uno.
func (s *Service) SetSuper(ctx context.Context, actorID, userID int64, on bool) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		target, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, userID))
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("El usuario")
		}
		if err != nil {
			return fmt.Errorf("leer usuario: %w", err)
		}
		if on && (!target.IsAdmin || !target.IsActive) {
			return invalidInput("Solo un administrador activo puede ser super admin.")
		}
		var supers int
		var actorSuper bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE is_super = 1 AND is_active = 1`).Scan(&supers); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT is_super FROM users WHERE id = ?`, actorID).Scan(&actorSuper); err != nil {
			return err
		}
		if supers > 0 && !actorSuper {
			return &rules.Error{Code: rules.CodeForbidden, Message: "Solo un super admin puede nombrar o quitar a otro."}
		}
		if !on && target.IsSuper && supers <= 1 {
			return &rules.Error{Code: rules.CodeLastAdmin, Message: "Tiene que quedar al menos un super admin."}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET is_super = ? WHERE id = ?`, on, userID); err != nil {
			return fmt.Errorf("actualizar usuario: %w", err)
		}
		detail := target.Username + ": super admin"
		if !on {
			detail = target.Username + ": ya no es super admin"
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actorID, action: actionUpdateUser, detail: detail})
	})
}

// UpdateProfile cambia el nombre visible, el teléfono y si recibe avisos por
// WhatsApp, de la propia cuenta.
func (s *Service) UpdateProfile(ctx context.Context, userID int64, displayName, phone string, whatsApp bool) (User, error) {
	phone, err := checkPhone(phone)
	if err != nil {
		return User{}, err
	}
	var u User
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		target, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, userID))
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("El usuario")
		}
		if err != nil {
			return fmt.Errorf("leer usuario: %w", err)
		}
		display := cleanDisplayName(displayName, target.Username)
		if utf8.RuneCountInString(display) > maxNameRunes {
			return invalidInput(fmt.Sprintf("El nombre no puede superar los %d caracteres.", maxNameRunes))
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET display_name = ?, phone = ?, whatsapp = ? WHERE id = ?`, display, phone, whatsApp, userID); err != nil {
			return fmt.Errorf("actualizar perfil: %w", err)
		}
		target.DisplayName, target.Phone, target.WhatsApp = display, phone, whatsApp
		u = target
		return nil
	})
	return u, err
}

// SetPassword cambia una contraseña. Esto invalida las sesiones del usuario y
// revoca sus tokens: si se cambia, es porque la anterior pudo verse comprometida.
func (s *Service) SetPassword(ctx context.Context, actorID, userID int64, password string) error {
	if err := checkPassword(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(s.argon, password)
	if err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if target, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, userID)); err == nil {
			if err := checkTouchSuper(ctx, tx, actorID, target); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, userID)
		if err != nil {
			return fmt.Errorf("actualizar contraseña: %w", err)
		}
		changed, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("actualizar contraseña: %w", err)
		}
		if changed == 0 {
			return notFound("El usuario")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, millis(s.now()), userID); err != nil {
			return fmt.Errorf("revocar tokens: %w", err)
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actorID, action: actionSetPassword, detail: fmt.Sprintf("usuario %d", userID)})
	})
}

// Token es un token de API, sin su valor.
type Token struct {
	ID         int64      `json:"id"`
	UserID     int64      `json:"user_id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// CreateToken crea un token y devuelve su valor, que no se puede volver a consultar.
func (s *Service) CreateToken(ctx context.Context, userID int64, name string) (Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return Token{}, "", invalidInput(fmt.Sprintf("El nombre del token debe tener de 1 a %d caracteres.", maxNameRunes))
	}
	plain, hash, err := auth.NewToken()
	if err != nil {
		return Token{}, "", err
	}
	now := s.now()
	token := Token{UserID: userID, Name: name, CreatedAt: fromMillis(millis(now))}
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO api_tokens(user_id, name, token_hash, created_at) VALUES (?, ?, ?, ?)`,
			userID, name, hash, millis(now))
		if err != nil {
			return fmt.Errorf("crear token: %w", err)
		}
		token.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("leer id del token: %w", err)
		}
		return s.addActivity(ctx, tx, activityEntry{userID: userID, action: actionCreateToken, detail: name})
	})
	if err != nil {
		return Token{}, "", err
	}
	return token, plain, nil
}

// RevokeToken revoca un token propio, o de cualquiera si el actor es admin.
func (s *Service) RevokeToken(ctx context.Context, actor rules.Actor, tokenID int64) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var owner int64
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM api_tokens WHERE id = ?`, tokenID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("El token")
		}
		if err != nil {
			return fmt.Errorf("leer token: %w", err)
		}
		if owner != actor.UserID && !actor.IsAdmin {
			// Igual que si no existiera: no revela tokens de otros.
			return notFound("El token")
		}
		target, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, owner))
		if err != nil {
			return fmt.Errorf("leer el dueño del token: %w", err)
		}
		if err := checkTouchSuper(ctx, tx, actor.UserID, target); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, millis(s.now()), tokenID); err != nil {
			return fmt.Errorf("revocar token: %w", err)
		}
		return s.addActivity(ctx, tx, activityEntry{userID: actor.UserID, action: actionRevokeToken, detail: fmt.Sprintf("token %d", tokenID)})
	})
}

const tokenTouchInterval = time.Minute

// UserByToken devuelve el dueño de un token vigente. La última fecha de uso se
// actualiza como mucho una vez por minuto, para no convertir cada lectura en una
// escritura.
func (s *Service) UserByToken(ctx context.Context, plain string) (User, bool, error) {
	hash := auth.HashToken(plain)
	var (
		u        User
		tokenID  int64
		lastUsed sql.NullInt64
	)
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			SELECT t.id, t.last_used_at, u.id, u.username, u.display_name, u.role, u.phone, u.whatsapp, u.is_active, u.created_at, u.password_hash, u.is_super
			FROM api_tokens t JOIN users u ON u.id = t.user_id
			WHERE t.token_hash = ? AND t.revoked_at IS NULL AND u.is_active = 1`, hash).Scan(
			&tokenID, &lastUsed, &u.ID, &u.Username, &u.DisplayName, &u.Role, &u.Phone, &u.WhatsApp, &u.IsActive, new(int64), &u.PasswordHash, &u.IsSuper)
	})
	u.IsAdmin = u.Role == RoleAdmin
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("leer token: %w", err)
	}

	now := s.now()
	if !lastUsed.Valid || now.Sub(fromMillis(lastUsed.Int64)) >= tokenTouchInterval {
		err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, millis(now), tokenID)
			return err
		})
		if err != nil {
			return User{}, false, fmt.Errorf("actualizar uso del token: %w", err)
		}
	}
	return u, true, nil
}

// ListTokens devuelve los tokens vigentes de un usuario, el más nuevo primero.
func (s *Service) ListTokens(ctx context.Context, userID int64) ([]Token, error) {
	tokens := []Token{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT id, name, created_at, last_used_at FROM api_tokens
			WHERE user_id = ? AND revoked_at IS NULL ORDER BY id DESC`, userID)
		if err != nil {
			return fmt.Errorf("listar tokens: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var (
				t         = Token{UserID: userID}
				createdAt int64
				lastUsed  sql.NullInt64
			)
			if err := rows.Scan(&t.ID, &t.Name, &createdAt, &lastUsed); err != nil {
				return fmt.Errorf("leer token: %w", err)
			}
			t.CreatedAt = fromMillis(createdAt)
			if lastUsed.Valid {
				used := fromMillis(lastUsed.Int64)
				t.LastUsedAt = &used
			}
			tokens = append(tokens, t)
		}
		return rows.Err()
	})
	return tokens, err
}
