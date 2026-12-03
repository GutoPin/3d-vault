package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"3d-vault/internal/drive"
	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// ScanFile calcula el SHA-256 y el tamaño de un archivo local.
func ScanFile(path string) (vault.Content, error) {
	f, err := os.Open(path)
	if err != nil {
		return vault.Content{}, fmt.Errorf("abrir el archivo: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return vault.Content{}, fmt.Errorf("leer el archivo: %w", err)
	}
	return vault.Content{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, nil
}

// ErrFileChanged indica que el archivo local cambió durante la subida.
var ErrFileChanged = errors.New("el archivo cambió durante la subida: vuelve a intentarlo cuando deje de cambiar")

// Upload sube el contenido de localPath a Drive si el servidor aún no lo tiene, y
// devuelve content con el archivo de Drive para confirmar la versión. remotePath
// solo da nombre al archivo en Drive. onBytes, si no es nil, recibe los bytes
// confirmados por Google. Devuelve cuántos bytes viajaron.
func (c *Client) Upload(ctx context.Context, localPath, remotePath string, content vault.Content, onBytes func(int64)) (vault.Content, int64, error) {
	up, err := c.StartUpload(ctx, content, remotePath)
	if err != nil || up.Exists {
		return content, 0, err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return content, 0, fmt.Errorf("abrir el archivo: %w", err)
	}
	defer f.Close()

	var sent int64
	file, err := drive.Upload(ctx, c.http, up.SessionURL, f, content.Size, func(n int64) {
		if onBytes != nil {
			onBytes(n - sent)
		}
		sent = n
	})
	if err != nil {
		return content, sent, fmt.Errorf("subir a Google Drive: %w", err)
	}
	// Por ejemplo, si alguien guarda desde Blender justo ahora.
	if file.SHA256Checksum != "" && file.SHA256Checksum != content.SHA256 {
		return content, sent, ErrFileChanged
	}
	content.DriveFileID = file.ID
	return content, sent, nil
}

// PushInput describe una subida.
type PushInput struct {
	ProjectID  int64
	RemotePath string
	LocalPath  string
	Comment    string
	// BaseVersion es la versión sobre la que se trabajó. Con 0 se usa la última:
	// lo adecuado para la herramienta de prueba, pero no para el agente, que debe
	// indicar la versión que tiene descargada.
	BaseVersion int64
	ReleaseLock bool
}

// PushResult resume una subida.
type PushResult struct {
	Commit        vault.CommitResult
	TotalBytes    int64
	UploadedBytes int64
}

// Push sube un archivo, salvo que el servidor ya tenga ese contenido, y confirma
// la versión.
func (c *Client) Push(ctx context.Context, in PushInput) (PushResult, error) {
	if _, err := rules.CheckComment(in.Comment); err != nil {
		return PushResult{}, err
	}
	path, err := rules.NormalizePath(in.RemotePath)
	if err != nil {
		return PushResult{}, err
	}
	content, err := ScanFile(in.LocalPath)
	if err != nil {
		return PushResult{}, err
	}
	result := PushResult{TotalBytes: content.Size}
	content, result.UploadedBytes, err = c.Upload(ctx, in.LocalPath, path.Clean, content, nil)
	if err != nil {
		return result, err
	}

	asset, found, err := c.findAsset(ctx, in.ProjectID, path)
	if err != nil {
		return result, err
	}
	if !found {
		result.Commit, err = c.CreateAsset(ctx, in.ProjectID, path.Clean, content, in.Comment)
		return result, err
	}
	base := in.BaseVersion
	if base == 0 {
		base = asset.HeadVersion
	}
	result.Commit, err = c.CommitVersion(ctx, CommitInput{
		AssetID:     asset.ID,
		BaseVersion: base,
		Content:     content,
		Comment:     in.Comment,
		ReleaseLock: in.ReleaseLock,
	})
	return result, err
}

func (c *Client) findAsset(ctx context.Context, projectID int64, path rules.Path) (vault.Asset, bool, error) {
	snap, err := c.Snapshot(ctx, projectID)
	if err != nil {
		return vault.Asset{}, false, err
	}
	for _, asset := range snap.Assets {
		other, err := rules.NormalizePath(asset.Path)
		if err == nil && other.Key == path.Key {
			return asset, true, nil
		}
	}
	return vault.Asset{}, false, nil
}

// PullInput describe una descarga.
type PullInput struct {
	ProjectID  int64
	RemotePath string
	LocalPath  string
	// Overwrite permite reemplazar un archivo local distinto. Sin él, Pull se niega:
	// nunca se pisa trabajo local en silencio.
	Overwrite bool
}

// PullResult resume una descarga.
type PullResult struct {
	Version         vault.Version
	AlreadyUpToDate bool
	TotalBytes      int64
}

// ErrLocalFileDiffers indica que ya existe un archivo local con otro contenido.
var ErrLocalFileDiffers = errors.New("ya existe un archivo local distinto: usa la opción de sobrescribir si quieres reemplazarlo")

// Pull descarga la última versión. Solo reemplaza el archivo tras verificar el
// resultado completo.
func (c *Client) Pull(ctx context.Context, in PullInput) (PullResult, error) {
	path, err := rules.NormalizePath(in.RemotePath)
	if err != nil {
		return PullResult{}, err
	}
	asset, found, err := c.findAsset(ctx, in.ProjectID, path)
	if err != nil {
		return PullResult{}, err
	}
	if !found {
		return PullResult{}, &rules.Error{Code: rules.CodeNotFound, Message: "El archivo no existe en el servidor."}
	}
	result := PullResult{
		Version:    vault.Version{ID: asset.HeadVersionID, AssetID: asset.ID, Number: asset.HeadVersion, FileSHA256: asset.FileSHA256, SizeBytes: asset.SizeBytes},
		TotalBytes: asset.SizeBytes,
	}

	if _, statErr := os.Stat(in.LocalPath); statErr == nil {
		local, err := ScanFile(in.LocalPath)
		if err != nil {
			return result, err
		}
		if local.SHA256 == asset.FileSHA256 {
			result.AlreadyUpToDate = true
			return result, nil
		}
		if !in.Overwrite {
			return result, ErrLocalFileDiffers
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return result, fmt.Errorf("consultar el archivo local: %w", statErr)
	}

	if err := os.MkdirAll(filepath.Dir(in.LocalPath), 0o750); err != nil {
		return result, fmt.Errorf("crear la carpeta: %w", err)
	}
	tmpPath, err := c.Download(ctx, result.Version, filepath.Dir(in.LocalPath), nil)
	if err != nil {
		return result, err
	}
	if err := os.Rename(tmpPath, in.LocalPath); err != nil {
		_ = os.Remove(tmpPath)
		return result, fmt.Errorf("reemplazar el archivo: %w", err)
	}
	return result, nil
}

// Download baja una versión a un temporal dentro de tmpDir y verifica su hash,
// sin tocar el destino. Si la conexión se corta, sigue desde donde quedó.
// Devuelve la ruta del temporal: quien llama decide cómo y cuándo reemplazar.
func (c *Client) Download(ctx context.Context, v vault.Version, tmpDir string, onBytes func(int64)) (tmpPath string, err error) {
	tmp, err := os.CreateTemp(tmpDir, ".3dvault-tmp-*")
	if err != nil {
		return "", fmt.Errorf("crear el temporal: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()

	h := sha256.New()
	var got int64
	err = c.withRetry(ctx, func() error {
		n, err := c.downloadFrom(ctx, v.ID, got, io.MultiWriter(tmp, h), onBytes)
		got += n
		return err
	})
	if err != nil {
		return "", err
	}
	if got != v.SizeBytes || hex.EncodeToString(h.Sum(nil)) != v.FileSHA256 {
		return "", errors.New("el archivo descargado no coincide con el servidor")
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("sincronizar el temporal: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("cerrar el temporal: %w", err)
	}
	return tmp.Name(), nil
}

// downloadFrom escribe en dst la versión desde el byte offset y devuelve cuántos
// bytes escribió, también si falla a medias. onBytes, si no es nil, recibe cada
// trozo según llega.
func (c *Client) downloadFrom(ctx context.Context, versionID, offset int64, dst io.Writer, onBytes func(int64)) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/versions/%d/download", c.base, versionID), nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		return 0, nil // Ya estaba todo.
	case resp.StatusCode >= http.StatusBadRequest:
		return 0, readError(resp)
	case offset > 0 && resp.StatusCode != http.StatusPartialContent:
		return 0, &ServerError{Status: http.StatusBadGateway, Message: "el servidor no siguió la descarga donde quedó"}
	}

	// Corta una conexión que deja de traer datos sin cerrarse.
	watchdog := time.AfterFunc(downloadStall, cancel)
	defer watchdog.Stop()
	buf := make([]byte, 1<<20)
	var n int64
	for {
		k, err := resp.Body.Read(buf)
		if k > 0 {
			watchdog.Reset(downloadStall)
			if _, werr := dst.Write(buf[:k]); werr != nil {
				return n, fmt.Errorf("escribir el temporal: %w", werr)
			}
			n += int64(k)
			if onBytes != nil {
				onBytes(int64(k))
			}
		}
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}
