// Package client habla con la API de 3D-Vault. Lo usan 3dvault-sync push/pull y,
// en la Fase 2, el agente de sincronización.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

const (
	jsonTimeout = 2 * time.Minute
	// commitTimeout cubre la consulta del servidor a Drive antes de confirmar.
	commitTimeout = 5 * time.Minute
	// downloadStall es cuánto se espera sin recibir nada en una bajada.
	downloadStall = 2 * time.Minute

	maxErrorBody = 1 << 20
	maxJSONBody  = 64 << 20
)

// Config configura un Client.
type Config struct {
	Server string
	Token  string
	// ClientID identifica esta PC: los bloqueos pertenecen a una PC concreta.
	ClientID   string
	ClientName string
	// UserAgent dice qué programa habla, para que el servidor anote su versión.
	UserAgent string
	// HTTP permite sustituir el cliente HTTP en tests.
	HTTP *http.Client
	// RetryDelay es la espera inicial entre reintentos. Por defecto, medio segundo.
	RetryDelay time.Duration
}

// Client es seguro para uso concurrente.
type Client struct {
	base       string
	token      string
	clientID   string
	clientName string
	userAgent  string
	http       *http.Client
	retryDelay time.Duration
}

// New devuelve un Client.
func New(cfg Config) *Client {
	httpClient := cfg.HTTP
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	delay := cfg.RetryDelay
	if delay == 0 {
		delay = 500 * time.Millisecond
	}
	return &Client{
		base:       strings.TrimRight(cfg.Server, "/"),
		token:      cfg.Token,
		clientID:   cfg.ClientID,
		clientName: cfg.ClientName,
		userAgent:  cfg.UserAgent,
		http:       httpClient,
		retryDelay: delay,
	}
}

// ServerError es una respuesta de error sin un código de negocio.
type ServerError struct {
	Status  int
	Message string
}

func (e *ServerError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "el servidor respondió " + strconv.Itoa(e.Status)
}

func (c *Client) request(ctx context.Context, timeout time.Duration, method, path string, body io.Reader, contentType string) (*http.Response, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("preparar la petición: %w", err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.clientID != "" {
		req.Header.Set("X-Client-Id", c.clientID)
		req.Header.Set("X-Client-Name", url.QueryEscape(c.clientName))
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return resp, cancel, nil
}

// doJSON envía in y decodifica out. Los errores de negocio se devuelven como
// *rules.Error, igual que en el servidor.
func (c *Client) doJSON(ctx context.Context, timeout time.Duration, method, path string, in, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("codificar la petición: %w", err)
		}
		body = bytes.NewReader(raw)
		contentType = "application/json"
	}
	resp, cancel, err := c.request(ctx, timeout, method, path, body, contentType)
	if err != nil {
		return err
	}
	defer cancel()
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		return readError(resp)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBody)).Decode(out); err != nil {
		return fmt.Errorf("leer la respuesta: %w", err)
	}
	return nil
}

func readError(resp *http.Response) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return &ServerError{Status: resp.StatusCode}
	}
	var ruleErr rules.Error
	if json.Unmarshal(raw, &ruleErr) == nil && ruleErr.Message != "" {
		switch ruleErr.Code {
		case "unauthorized", "bad_credentials", "too_many_attempts", "internal", "events_pruned":
			return &ServerError{Status: resp.StatusCode, Message: ruleErr.Message}
		}
		if ruleErr.Code != "" {
			return &ruleErr
		}
		return &ServerError{Status: resp.StatusCode, Message: ruleErr.Message}
	}
	return &ServerError{Status: resp.StatusCode}
}

// retryable indica si merece la pena reintentar: fallos de red y errores del
// servidor. Un rechazo por una regla seguirá igual, y un 4xx también.
func retryable(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var ruleErr *rules.Error
	if errors.As(err, &ruleErr) {
		return false
	}
	var serverErr *ServerError
	if errors.As(err, &serverErr) {
		return serverErr.Status >= http.StatusInternalServerError
	}
	return true
}

const maxAttempts = 5

// withRetry reintenta con espera creciente. Solo se usa con operaciones idempotentes.
func (c *Client) withRetry(ctx context.Context, op func() error) error {
	delay := c.retryDelay
	var err error
	for attempt := 1; ; attempt++ {
		err = op()
		if err == nil || attempt == maxAttempts || !retryable(ctx, err) {
			return err
		}
		select {
		case <-time.After(delay):
			delay *= 2
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Login obtiene un token a partir de usuario y contraseña. La contraseña no se
// guarda en ningún sitio.
func (c *Client) Login(ctx context.Context, username, password, tokenName string) (string, vault.User, error) {
	var resp struct {
		User  vault.User `json:"user"`
		Token string     `json:"token"`
	}
	err := c.doJSON(ctx, jsonTimeout, http.MethodPost, "/api/login", map[string]string{
		"username": username, "password": password, "token_name": tokenName,
	}, &resp)
	if err != nil {
		return "", vault.User{}, err
	}
	return resp.Token, resp.User, nil
}

// CreateToken crea otro token del mismo usuario, por ejemplo para Blender.
func (c *Client) CreateToken(ctx context.Context, name string) (string, error) {
	var resp struct {
		Token string `json:"token"`
	}
	if err := c.doJSON(ctx, jsonTimeout, http.MethodPost, "/api/tokens", map[string]string{"name": name}, &resp); err != nil {
		return "", err
	}
	return resp.Token, nil
}

// Projects lista los proyectos.
func (c *Client) Projects(ctx context.Context) ([]vault.Project, error) {
	var resp struct {
		Projects []vault.Project `json:"projects"`
	}
	if err := c.doJSON(ctx, jsonTimeout, http.MethodGet, "/api/projects", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Projects, nil
}

// CreateProject crea un proyecto.
func (c *Client) CreateProject(ctx context.Context, name, description string) (vault.Project, error) {
	var project vault.Project
	err := c.doJSON(ctx, jsonTimeout, http.MethodPost, "/api/projects", map[string]string{"name": name, "description": description}, &project)
	return project, err
}

// Snapshot devuelve el estado de un proyecto.
func (c *Client) Snapshot(ctx context.Context, projectID int64) (vault.Snapshot, error) {
	var snap vault.Snapshot
	err := c.doJSON(ctx, jsonTimeout, http.MethodGet, fmt.Sprintf("/api/projects/%d/snapshot", projectID), nil, &snap)
	return snap, err
}

// Events devuelve los eventos posteriores a since.
func (c *Client) Events(ctx context.Context, projectID, since int64) (vault.EventPage, error) {
	var page vault.EventPage
	err := c.doJSON(ctx, jsonTimeout, http.MethodGet, fmt.Sprintf("/api/projects/%d/events?since=%d", projectID, since), nil, &page)
	return page, err
}

// StartUpload pide al servidor dónde subir un contenido. Si ya está guardado,
// Exists es true y no hay que subir nada.
func (c *Client) StartUpload(ctx context.Context, content vault.Content, path string) (vault.Upload, error) {
	var up vault.Upload
	err := c.withRetry(ctx, func() error {
		return c.doJSON(ctx, jsonTimeout, http.MethodPost, "/api/uploads", map[string]any{
			"sha256": content.SHA256, "size_bytes": content.Size, "path": path,
		}, &up)
	})
	return up, err
}

// CreateAsset crea un archivo nuevo.
func (c *Client) CreateAsset(ctx context.Context, projectID int64, path string, content vault.Content, comment string) (vault.CommitResult, error) {
	var result vault.CommitResult
	err := c.withRetry(ctx, func() error {
		return c.doJSON(ctx, commitTimeout, http.MethodPost, "/api/assets", map[string]any{
			"project_id": projectID, "path": path, "comment": comment,
			"sha256": content.SHA256, "size_bytes": content.Size, "drive_file_id": content.DriveFileID,
		}, &result)
	})
	return result, err
}

// CommitInput describe una versión nueva.
type CommitInput struct {
	AssetID     int64
	BaseVersion int64
	Content     vault.Content
	Comment     string
	ReleaseLock bool
}

// CommitVersion confirma una versión. Reintentar es seguro: si la primera llegó a
// confirmarse, la respuesta indica que no hay cambios.
func (c *Client) CommitVersion(ctx context.Context, in CommitInput) (vault.CommitResult, error) {
	var result vault.CommitResult
	err := c.withRetry(ctx, func() error {
		return c.doJSON(ctx, commitTimeout, http.MethodPost, fmt.Sprintf("/api/assets/%d/versions", in.AssetID), map[string]any{
			"base_version": in.BaseVersion, "comment": in.Comment, "release_lock": in.ReleaseLock,
			"sha256": in.Content.SHA256, "size_bytes": in.Content.Size, "drive_file_id": in.Content.DriveFileID,
		}, &result)
	})
	return result, err
}

// Lock bloquea un archivo.
func (c *Client) Lock(ctx context.Context, assetID int64, takeover bool) (vault.LockResult, error) {
	var result vault.LockResult
	err := c.doJSON(ctx, jsonTimeout, http.MethodPost, fmt.Sprintf("/api/assets/%d/lock", assetID), map[string]bool{"takeover": takeover}, &result)
	return result, err
}

// Unlock libera un bloqueo.
func (c *Client) Unlock(ctx context.Context, assetID int64) error {
	return c.doJSON(ctx, jsonTimeout, http.MethodDelete, fmt.Sprintf("/api/assets/%d/lock", assetID), nil, nil)
}

// Versions devuelve el historial de un archivo.
func (c *Client) Versions(ctx context.Context, assetID int64) ([]vault.Version, error) {
	var resp struct {
		Versions []vault.Version `json:"versions"`
	}
	if err := c.doJSON(ctx, jsonTimeout, http.MethodGet, fmt.Sprintf("/api/assets/%d/versions", assetID), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Versions, nil
}

// Move cambia la ruta de un archivo en el servidor y conserva su historial.
func (c *Client) Move(ctx context.Context, assetID, baseVersion int64, path string) (vault.Asset, error) {
	var asset vault.Asset
	err := c.doJSON(ctx, jsonTimeout, http.MethodPost, fmt.Sprintf("/api/assets/%d/move", assetID), map[string]any{"base_version": baseVersion, "path": path}, &asset)
	return asset, err
}

// Delete hace un borrado suave en el servidor.
func (c *Client) Delete(ctx context.Context, assetID, baseVersion int64) error {
	return c.doJSON(ctx, jsonTimeout, http.MethodDelete, fmt.Sprintf("/api/assets/%d?base_version=%d", assetID, baseVersion), nil, nil)
}

// Restore crea una versión nueva con el contenido de la versión number. base es la
// versión que tiene esta PC: si otro subió entretanto, el servidor lo rechaza.
func (c *Client) Restore(ctx context.Context, assetID, number, base int64) (vault.CommitResult, error) {
	var result vault.CommitResult
	err := c.doJSON(ctx, commitTimeout, http.MethodPost, fmt.Sprintf("/api/assets/%d/restore/%d", assetID, number), map[string]int64{"base_version": base}, &result)
	return result, err
}

// RequestUnlock avisa a quien tiene bloqueado el archivo de que lo necesitas.
func (c *Client) RequestUnlock(ctx context.Context, assetID int64) error {
	return c.doJSON(ctx, jsonTimeout, http.MethodPost, fmt.Sprintf("/api/assets/%d/request-unlock", assetID), nil, nil)
}

// PendingItem es un archivo que esta PC tiene sin subir. Status: new, changed,
// missing, moved, conflict o error.
type PendingItem struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// ReportPending cuenta al servidor lo que esta PC tiene sin subir en un proyecto,
// para que los demás lo vean en la web. Una lista vacía quita el aviso.
func (c *Client) ReportPending(ctx context.Context, projectID int64, items []PendingItem) error {
	return c.doJSON(ctx, jsonTimeout, http.MethodPut, fmt.Sprintf("/api/projects/%d/pending", projectID), map[string]any{"items": items}, nil)
}

// Notice es un aviso para esta cuenta: una mención, un cambio en una solicitud o,
// con Kind "liberar", que alguien necesita un archivo que tienes bloqueado.
type Notice struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Message   string    `json:"message"`
	Link      string    `json:"link"`
	AssetID   int64     `json:"asset_id,omitempty"`
	RequestID int64     `json:"request_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Seen      bool      `json:"seen"`
}

// Notices devuelve los últimos avisos, el más nuevo primero.
func (c *Client) Notices(ctx context.Context) ([]Notice, error) {
	var out []Notice
	err := c.doJSON(ctx, jsonTimeout, http.MethodGet, "/api/notices", nil, &out)
	return out, err
}

// MarkNoticesSeen marca todos los avisos como vistos.
func (c *Client) MarkNoticesSeen(ctx context.Context) error {
	return c.doJSON(ctx, jsonTimeout, http.MethodPost, "/api/notices/seen", nil, nil)
}

// Call hace una petición JSON cualquiera a la API. La usa la ventana de la app para
// las solicitudes, que solo muestra lo que el servidor responde.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	return c.doJSON(ctx, jsonTimeout, method, path, in, out)
}

// streamStall es cuánto se espera sin recibir nada. El servidor envía un latido cada
// 25 s, así que tanto silencio indica una conexión muerta que TCP aún no ha notado.
const streamStall = 90 * time.Second

// Stream escucha eventos hasta que la conexión se corta o ctx termina, y siempre
// devuelve un error. onEvent recibe el tipo de cada evento, incluido el saludo
// inicial, que indica que ya no se pierde ningún cambio a partir de ese momento.
func (c *Client) Stream(ctx context.Context, projectIDs []int64, onEvent func(kind string)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ids := make([]string, len(projectIDs))
	for i, id := range projectIDs {
		ids[i] = strconv.FormatInt(id, 10)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/stream?projects="+strings.Join(ids, ","), nil)
	if err != nil {
		return fmt.Errorf("preparar la petición: %w", err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "text/event-stream")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return readError(resp)
	}

	watchdog := time.AfterFunc(streamStall, cancel)
	defer watchdog.Stop()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		watchdog.Reset(streamStall)
		if kind, ok := strings.CutPrefix(scanner.Text(), "event: "); ok {
			onEvent(kind)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

// IsUnauthorized indica que el token ya no es válido.
func IsUnauthorized(err error) bool {
	var serverErr *ServerError
	return errors.As(err, &serverErr) && serverErr.Status == http.StatusUnauthorized
}

// DesktopVersion es la versión de la app de escritorio que entrega el servidor:
// el SHA-256 de su .exe. Vacía si el servidor no la tiene.
func (c *Client) DesktopVersion(ctx context.Context) (string, error) {
	var out struct {
		Desktop string `json:"desktop"`
	}
	err := c.doJSON(ctx, jsonTimeout, http.MethodGet, "/api/version", nil, &out)
	return out.Desktop, err
}

// DownloadDesktop baja la app de escritorio a w y devuelve la versión que el
// servidor dice entregar. Quien llama debe comprobar que el contenido coincide.
func (c *Client) DownloadDesktop(ctx context.Context, w io.Writer) (string, error) {
	resp, cancel, err := c.request(ctx, 30*time.Minute, http.MethodGet, "/api/desktop", nil, "")
	if err != nil {
		return "", err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return "", readError(resp)
	}
	if _, err := io.Copy(w, resp.Body); err != nil {
		return "", fmt.Errorf("bajar la app: %w", err)
	}
	return resp.Header.Get("X-Desktop-Version"), nil
}
