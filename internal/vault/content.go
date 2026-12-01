package vault

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"

	"3d-vault/internal/drive"
	"3d-vault/internal/rules"
)

// Content identifica el contenido de una versión: su SHA-256 y su tamaño. Si es
// nuevo, DriveFileID es el archivo de Drive que el cliente acaba de subir.
type Content struct {
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size_bytes"`
	DriveFileID string `json:"drive_file_id,omitempty"`
}

func (s *Service) validateContent(c Content) error {
	if b, err := hex.DecodeString(c.SHA256); err != nil || len(b) != 32 {
		return &rules.Error{Code: rules.CodeInvalidContent, Message: "El SHA-256 del archivo no es válido."}
	}
	if c.Size < 0 || c.Size > s.maxFileSize {
		return &rules.Error{Code: rules.CodeInvalidContent, Message: fmt.Sprintf("El archivo supera el máximo de %d GB.", s.maxFileSize>>30)}
	}
	return nil
}

// Upload es la respuesta a StartUpload: o el contenido ya está guardado, o una
// sesión de Drive a la que subir los bytes sin token.
type Upload struct {
	Exists     bool   `json:"exists"`
	SessionURL string `json:"session_url,omitempty"`
}

// StartUpload prepara la subida de un contenido. name es el nombre del archivo,
// que se usa en Drive para que una persona lo reconozca. origin es el de la
// página que sube desde un navegador, o vacío.
func (s *Service) StartUpload(ctx context.Context, c Content, name, origin string) (Upload, error) {
	if err := s.validateContent(c); err != nil {
		return Upload{}, err
	}
	if _, err := s.blob(ctx, c.SHA256); err == nil {
		return Upload{Exists: true}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Upload{}, err
	}
	name = path.Base(name) + " · " + c.SHA256[:8]
	session, err := s.drive.CreateUploadSession(ctx, s.folder, name, c.Size, map[string]string{"sha256": c.SHA256}, origin)
	if err != nil {
		return Upload{}, fmt.Errorf("preparar la subida a Drive: %w", err)
	}
	return Upload{SessionURL: session}, nil
}

type blobRow struct {
	driveID string
	size    int64
}

func (s *Service) blob(ctx context.Context, sha string) (blobRow, error) {
	var b blobRow
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT drive_file_id, size FROM blobs WHERE sha256 = ?`, sha).Scan(&b.driveID, &b.size)
	})
	return b, err
}

// ensureBlob comprueba que el contenido esté guardado. Si es nuevo, lo registra
// después de comprobar en Drive, sin fiarse del cliente, que el archivo está en
// la carpeta de 3D-Vault y tiene ese tamaño y ese SHA-256.
func (s *Service) ensureBlob(ctx context.Context, c Content) error {
	if err := s.validateContent(c); err != nil {
		return err
	}
	b, err := s.blob(ctx, c.SHA256)
	if err == nil {
		if b.size != c.Size {
			return &rules.Error{Code: rules.CodeContentMismatch, Message: "El tamaño no coincide con el contenido ya guardado."}
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if c.DriveFileID == "" {
		return &rules.Error{Code: rules.CodeMissingContent, Message: "Falta subir el archivo."}
	}

	f, err := s.drive.Get(ctx, c.DriveFileID)
	if errors.Is(err, drive.ErrNotFound) {
		return &rules.Error{Code: rules.CodeMissingContent, Message: "El archivo subido no está en Drive."}
	}
	if err != nil {
		return fmt.Errorf("comprobar el archivo en Drive: %w", err)
	}
	if f.Trashed || !slices.Contains(f.Parents, s.folder) || f.AppProperties["sha256"] != c.SHA256 {
		return &rules.Error{Code: rules.CodeContentMismatch, Message: "El archivo de Drive no es una subida de 3D-Vault para este contenido."}
	}
	sum := f.SHA256Checksum
	if sum == "" && f.Size == c.Size {
		// Google no siempre lo da: se calcula leyendo el archivo, más lento.
		if sum, err = s.hashDriveFile(ctx, f.ID); err != nil {
			return fmt.Errorf("comprobar el archivo en Drive: %w", err)
		}
	}
	if f.Size != c.Size || sum != c.SHA256 {
		return &rules.Error{Code: rules.CodeContentMismatch, Message: "El archivo llegó incompleto o distinto a Drive. Vuelve a subirlo."}
	}

	var duplicate bool
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO blobs(sha256, drive_file_id, size, created_at) VALUES (?, ?, ?, ?)`,
			c.SHA256, f.ID, f.Size, millis(s.now()))
		if err != nil {
			return fmt.Errorf("registrar el contenido: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			return nil
		}
		// Ya registrado: por otra subida idéntica a la vez (otro id, sobra), o
		// este mismo id usado para otro contenido (rechazo).
		var sha string
		switch err := tx.QueryRowContext(ctx, `SELECT sha256 FROM blobs WHERE drive_file_id = ?`, f.ID).Scan(&sha); {
		case errors.Is(err, sql.ErrNoRows):
			duplicate = true
			return nil
		case err != nil:
			return err
		case sha != c.SHA256:
			return &rules.Error{Code: rules.CodeContentMismatch, Message: "Ese archivo de Drive ya es otro contenido."}
		}
		return nil
	})
	if err == nil && duplicate {
		_ = s.drive.Trash(context.WithoutCancel(ctx), f.ID)
	}
	return err
}

// OpenContent abre el contenido con ese SHA-256 desde Drive. rangeHeader se pasa
// tal cual: con él, la respuesta puede ser 206 con Content-Range.
func (s *Service) OpenContent(ctx context.Context, sha, rangeHeader string) (*http.Response, error) {
	b, err := s.blob(ctx, sha)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("falta en Drive el contenido %s: %w", sha, drive.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return s.drive.Open(ctx, b.driveID, rangeHeader)
}

// contentReader lee un contenido de Drive solo cuando se pide el primer byte.
// err guarda un fallo de lectura, que no dice nada del contenido.
type contentReader struct {
	ctx      context.Context
	s        *Service
	sha, rng string
	body     io.ReadCloser
	err      error
}

func (r *contentReader) Read(p []byte) (int, error) {
	if r.body == nil {
		res, err := r.s.OpenContent(r.ctx, r.sha, r.rng)
		if err != nil {
			r.err = err
			return 0, err
		}
		r.body = res.Body
	}
	n, err := r.body.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (r *contentReader) Close() error {
	if r.body == nil {
		return nil
	}
	return r.body.Close()
}

// DriveQuota es el espacio de la cuenta de Drive.
func (s *Service) DriveQuota(ctx context.Context) (drive.Quota, error) {
	return s.drive.Quota(ctx)
}

// DriveOrigin es adonde suben los navegadores el contenido.
func (s *Service) DriveOrigin() string { return s.drive.Origin() }

// hashDriveFile calcula el SHA-256 de un archivo de Drive leyéndolo entero.
func (s *Service) hashDriveFile(ctx context.Context, id string) (string, error) {
	res, err := s.drive.Open(ctx, id, "")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	h := sha256.New()
	if _, err := io.Copy(h, res.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
