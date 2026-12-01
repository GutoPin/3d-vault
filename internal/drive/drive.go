// Package drive habla con la API REST v3 de Google Drive con una sola cuenta
// dueña: el servidor guarda su refresh token y nada de esa cuenta sale de él.
// Las PCs suben a sesiones resumables que crea el servidor; las bajadas pasan
// por el servidor.
package drive

import (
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
	"sync"
	"time"
)

// Scope es el permiso completo de Drive, el mismo que usa MMM.
const Scope = "https://www.googleapis.com/auth/drive"

const (
	defaultAPI   = "https://www.googleapis.com"
	defaultToken = "https://oauth2.googleapis.com/token"
	authURL      = "https://accounts.google.com/o/oauth2/v2/auth"
	folderMime   = "application/vnd.google-apps.folder"
	fileFields   = "id,name,parents,size,sha256Checksum,appProperties,trashed"
)

// ErrNotFound es un archivo que no existe o que la cuenta no ve.
var ErrNotFound = errors.New("drive: no existe")

// Client es una cuenta de Drive. APIBase y TokenURL se cambian en las pruebas.
type Client struct {
	ClientID, ClientSecret, RefreshToken string
	APIBase, TokenURL                    string
	HTTP                                 *http.Client

	mu     sync.Mutex
	token  string
	expiry time.Time
}

// File son los metadatos que usa 3D-Vault.
type File struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Parents        []string          `json:"parents"`
	Size           int64             `json:"size,string"`
	SHA256Checksum string            `json:"sha256Checksum"`
	AppProperties  map[string]string `json:"appProperties"`
	Trashed        bool              `json:"trashed"`
}

// Error es una respuesta de error de Google, con su estado HTTP.
type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string { return fmt.Sprintf("drive: %d %s", e.Status, e.Body) }

// Origin es adonde suben los navegadores con las sesiones: el servidor lo
// permite en su política de seguridad (CSP).
func (c *Client) Origin() string { return c.api() }

func (c *Client) api() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	return defaultAPI
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) tokenURL() string {
	if c.TokenURL != "" {
		return c.TokenURL
	}
	return defaultToken
}

// AuthURL es la página de consentimiento que da un refresh token.
func AuthURL(clientID, redirect, state string) string {
	q := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirect},
		"response_type": {"code"},
		"scope":         {Scope},
		"access_type":   {"offline"},
		"prompt":        {"consent"}, // Sin esto, Google no repite el refresh token.
		"state":         {state},
	}
	return authURL + "?" + q.Encode()
}

// Exchange canjea el código del consentimiento por un refresh token.
func (c *Client) Exchange(ctx context.Context, redirect, code string) (string, error) {
	var out struct {
		RefreshToken string `json:"refresh_token"`
	}
	err := c.postToken(ctx, url.Values{
		"code": {code}, "client_id": {c.ClientID}, "client_secret": {c.ClientSecret},
		"redirect_uri": {redirect}, "grant_type": {"authorization_code"},
	}, &out)
	if err == nil && out.RefreshToken == "" {
		err = errors.New("drive: Google no devolvió refresh token")
	}
	return out.RefreshToken, err
}

func (c *Client) postToken(ctx context.Context, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return readError(res)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// accessToken renueva el token un minuto antes de que venza.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expiry) {
		return c.token, nil
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	err := c.postToken(ctx, url.Values{
		"client_id": {c.ClientID}, "client_secret": {c.ClientSecret},
		"refresh_token": {c.RefreshToken}, "grant_type": {"refresh_token"},
	}, &out)
	if err != nil {
		return "", fmt.Errorf("renovar el acceso a Drive: %w", err)
	}
	c.token, c.expiry = out.AccessToken, time.Now().Add(time.Duration(out.ExpiresIn)*time.Second-time.Minute)
	return c.token, nil
}

// do envía una petición autenticada. Un 401 renueva el token y reintenta una vez.
func (c *Client) do(ctx context.Context, method, rawURL string, body []byte, header http.Header) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		token, err := c.accessToken(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for k, v := range header {
			req.Header[k] = v
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := c.httpClient().Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode == http.StatusUnauthorized && attempt == 0 {
			res.Body.Close()
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			continue
		}
		return res, nil
	}
}

func (c *Client) doJSON(ctx context.Context, method, rawURL string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	res, err := c.do(ctx, method, rawURL, body, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode/100 != 2 {
		return readError(res)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func readError(res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	return &Error{Status: res.StatusCode, Body: strings.TrimSpace(string(b))}
}

// CreateUploadSession prepara la subida de un archivo nuevo en folder y devuelve
// la URL de la sesión. Quien tenga la URL sube los bytes sin token. origin es
// el de la página que subirá desde un navegador; vacío para un programa.
func (c *Client) CreateUploadSession(ctx context.Context, folder, name string, size int64, props map[string]string, origin string) (string, error) {
	body, err := json.Marshal(map[string]any{"name": name, "parents": []string{folder}, "appProperties": props})
	if err != nil {
		return "", err
	}
	header := http.Header{
		"X-Upload-Content-Type":   {"application/octet-stream"},
		"X-Upload-Content-Length": {strconv.FormatInt(size, 10)},
	}
	if origin != "" {
		header.Set("Origin", origin)
	}
	u := c.api() + "/upload/drive/v3/files?uploadType=resumable&supportsAllDrives=true&fields=" + url.QueryEscape(fileFields)
	res, err := c.do(ctx, http.MethodPost, u, body, header)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", readError(res)
	}
	session := res.Header.Get("Location")
	if session == "" {
		return "", errors.New("drive: la sesión de subida no trajo URL")
	}
	return session, nil
}

// Get lee los metadatos de un archivo.
func (c *Client) Get(ctx context.Context, id string) (File, error) {
	var f File
	err := c.doJSON(ctx, http.MethodGet, c.api()+"/drive/v3/files/"+url.PathEscape(id)+"?supportsAllDrives=true&fields="+url.QueryEscape(fileFields), nil, &f)
	return f, err
}

// Open devuelve el contenido de un archivo. rangeHeader, si no está vacío, se
// pasa tal cual: la respuesta es entonces 206 con Content-Range.
func (c *Client) Open(ctx context.Context, id, rangeHeader string) (*http.Response, error) {
	header := http.Header{}
	if rangeHeader != "" {
		header.Set("Range", rangeHeader)
	}
	res, err := c.do(ctx, http.MethodGet, c.api()+"/drive/v3/files/"+url.PathEscape(id)+"?alt=media&supportsAllDrives=true", nil, header)
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		res.Body.Close()
		return nil, ErrNotFound
	case res.StatusCode/100 != 2:
		defer res.Body.Close()
		return nil, readError(res)
	}
	return res, nil
}

// Trash manda un archivo a la papelera de Drive, donde dura 30 días.
func (c *Client) Trash(ctx context.Context, id string) error {
	err := c.doJSON(ctx, http.MethodPatch, c.api()+"/drive/v3/files/"+url.PathEscape(id)+"?supportsAllDrives=true", map[string]any{"trashed": true}, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// CreateFolder crea una carpeta en la raíz de la cuenta.
func (c *Client) CreateFolder(ctx context.Context, name string) (string, error) {
	var f File
	err := c.doJSON(ctx, http.MethodPost, c.api()+"/drive/v3/files?supportsAllDrives=true", map[string]any{"name": name, "mimeType": folderMime}, &f)
	return f.ID, err
}

// Quota es el espacio de la cuenta en bytes. Limit es 0 si no tiene límite.
type Quota struct {
	Limit int64 `json:"limit,string"`
	Usage int64 `json:"usage,string"`
}

// Quota lee el espacio de la cuenta.
func (c *Client) Quota(ctx context.Context) (Quota, error) {
	var out struct {
		StorageQuota Quota `json:"storageQuota"`
	}
	err := c.doJSON(ctx, http.MethodGet, c.api()+"/drive/v3/about?fields=storageQuota(limit,usage)", nil, &out)
	return out.StorageQuota, err
}

// List devuelve los archivos de folder que no están en la papelera.
func (c *Client) List(ctx context.Context, folder string) ([]File, error) {
	var all []File
	page := ""
	for {
		q := url.Values{
			"q":                         {fmt.Sprintf("'%s' in parents and trashed = false", strings.ReplaceAll(folder, "'", `\'`))},
			"fields":                    {"nextPageToken,files(" + fileFields + ")"},
			"pageSize":                  {"1000"},
			"supportsAllDrives":         {"true"},
			"includeItemsFromAllDrives": {"true"},
		}
		if page != "" {
			q.Set("pageToken", page)
		}
		var out struct {
			NextPageToken string `json:"nextPageToken"`
			Files         []File `json:"files"`
		}
		if err := c.doJSON(ctx, http.MethodGet, c.api()+"/drive/v3/files?"+q.Encode(), nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Files...)
		if page = out.NextPageToken; page == "" {
			return all, nil
		}
	}
}
