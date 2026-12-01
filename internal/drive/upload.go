package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// pieceSize es lo que se envía por petición a una sesión. Google exige
// múltiplos de 256 KiB; si una se corta, se repite solo esa. Variable para que
// las pruebas usen piezas pequeñas.
var pieceSize int64 = 64 << 20

const maxRetries = 5

// Upload sube size bytes de r a una sesión resumable, sin token: la URL de la
// sesión basta. Si una pieza falla, pregunta a Google cuánto recibió y sigue
// desde ahí. progress, si no es nil, recibe los bytes confirmados.
func Upload(ctx context.Context, hc *http.Client, session string, r io.ReaderAt, size int64, progress func(int64)) (File, error) {
	if hc == nil {
		hc = http.DefaultClient
	}
	var offset int64
	for retries := 0; ; {
		f, next, err := putPiece(ctx, hc, session, r, offset, size)
		if err == nil && next < 0 {
			if progress != nil {
				progress(size)
			}
			return f, nil
		}
		if err == nil {
			offset = next
			retries = 0
			if progress != nil {
				progress(offset)
			}
			continue
		}
		var gerr *Error
		if ctx.Err() != nil || (errors.As(err, &gerr) && gerr.Status/100 == 4) || retries >= maxRetries {
			return File{}, err
		}
		retries++
		select {
		case <-ctx.Done():
			return File{}, ctx.Err()
		case <-time.After(time.Duration(retries) * time.Second):
		}
		if f, next, err = status(ctx, hc, session, size); err != nil {
			continue
		}
		if next < 0 {
			return f, nil
		}
		offset = next
	}
}

// putPiece envía la pieza que empieza en offset. next es -1 si la subida terminó.
func putPiece(ctx context.Context, hc *http.Client, session string, r io.ReaderAt, offset, size int64) (File, int64, error) {
	n := min(pieceSize, size-offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, io.NewSectionReader(r, offset, n))
	if err != nil {
		return File{}, 0, err
	}
	req.ContentLength = n
	if size == 0 {
		req.Header.Set("Content-Range", "bytes */0")
	} else {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+n-1, size))
	}
	return finish(hc.Do(req))
}

// status pregunta cuántos bytes tiene ya la sesión.
func status(ctx context.Context, hc *http.Client, session string, size int64) (File, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, nil)
	if err != nil {
		return File{}, 0, err
	}
	req.Header.Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
	return finish(hc.Do(req))
}

func finish(res *http.Response, err error) (File, int64, error) {
	if err != nil {
		return File{}, 0, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated:
		var f File
		if err := json.NewDecoder(res.Body).Decode(&f); err != nil {
			return File{}, 0, fmt.Errorf("drive: respuesta final: %w", err)
		}
		return f, -1, nil
	case res.StatusCode == http.StatusPermanentRedirect: // 308: falta el resto.
		// "bytes=0-N" dice lo recibido; sin cabecera, nada.
		got := res.Header.Get("Range")
		if got == "" {
			return File{}, 0, nil
		}
		end, err := strconv.ParseInt(got[strings.LastIndexByte(got, '-')+1:], 10, 64)
		if err != nil {
			return File{}, 0, fmt.Errorf("drive: Range %q: %w", got, err)
		}
		return File{}, end + 1, nil
	default:
		return File{}, 0, readError(res)
	}
}
