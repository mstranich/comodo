package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func urlPathEscape(s string) string { return url.PathEscape(s) }

// HumanSize formatea bytes en la unidad mas legible.
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// ErrInterrupted indica que la descarga se corto con Ctrl+C y el parcial
// quedo listo para reanudarse.
var ErrInterrupted = errors.New("descarga interrumpida")

// partMeta acompana al .part para saber si se puede reanudar.
type partMeta struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
	ETag   string `json:"etag,omitempty"`
}

// sameContent indica si el parcial guardado corresponde al mismo archivo.
// La URL de Hugging Face esta fijada a un commit; la de Civitai no cambia
// entre versiones, pero el SHA256 si.
func (m partMeta) sameContent(f File) bool {
	if m.SHA256 != "" || f.SHA256 != "" {
		return m.SHA256 == f.SHA256
	}
	return m.URL == f.URL
}

// Progress recibe los bytes escritos y el total (0 si se desconoce).
type Progress func(done, total int64)

// MaxRetries es la cantidad de reintentos seguidos sin avanzar.
const MaxRetries = 6

// Download baja f a dest pasando por dest+".part". Reanuda un parcial del
// mismo contenido, reintenta los cortes de red y verifica tamano y SHA256
// antes de dejar el archivo en su sitio. Ctrl+C (cancelar ctx) conserva el
// parcial y devuelve ErrInterrupted.
func (c *Client) Download(ctx context.Context, f File, dest string, progress Progress) error {
	part, metaPath := dest+".part", dest+".part.json"

	var meta partMeta
	if data, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(data, &meta)
	}
	if !meta.sameContent(f) {
		_ = os.Remove(part)
		meta = partMeta{}
	}
	meta.URL, meta.SHA256 = f.URL, f.SHA256
	if f.Size > 0 {
		meta.Size = f.Size
	}

	out, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	// El hash se calcula sobre el prefijo ya descargado y sigue con lo nuevo.
	hasher := sha256.New()
	offset, err := io.Copy(hasher, out)
	if err != nil {
		return err
	}

	saveMeta := func() {
		if data, err := json.Marshal(meta); err == nil {
			_ = os.WriteFile(metaPath, data, 0o644)
		}
	}
	saveMeta()

	failures := 0
	for {
		n, done, err := c.fetch(ctx, f, out, hasher, &offset, &meta, progress)
		if ctx.Err() != nil {
			saveMeta()
			return ErrInterrupted
		}
		if done {
			break
		}
		var fatal *fatalError
		if errors.As(err, &fatal) {
			saveMeta()
			return fatal.err
		}
		if n > 0 {
			failures = 0
		}
		failures++
		if failures > MaxRetries {
			saveMeta()
			return fmt.Errorf("se agotaron los reintentos (%v); el parcial queda para reanudar", err)
		}
		select {
		case <-ctx.Done():
			saveMeta()
			return ErrInterrupted
		case <-time.After(retryDelay(failures - 1)):
		}
	}

	// Windows no deja borrar ni renombrar un archivo abierto.
	if err := out.Close(); err != nil {
		return err
	}
	if meta.Size > 0 && offset != meta.Size {
		return c.discard(part, metaPath, fmt.Errorf("tamano incorrecto: %d de %d bytes", offset, meta.Size))
	}
	if f.SHA256 != "" {
		if got := hex.EncodeToString(hasher.Sum(nil)); got != f.SHA256 {
			return c.discard(part, metaPath, fmt.Errorf("el SHA256 no coincide (%s, se esperaba %s)", got, f.SHA256))
		}
	}
	if err := os.Rename(part, dest); err != nil {
		return err
	}
	_ = os.Remove(metaPath)
	return nil
}

func (c *Client) discard(part, metaPath string, err error) error {
	_ = os.Remove(part)
	_ = os.Remove(metaPath)
	return fmt.Errorf("%w; se descarto el archivo", err)
}

type fatalError struct{ err error }

func (e *fatalError) Error() string { return e.err.Error() }

// fetch hace una peticion desde offset y escribe hasta que termina o falla.
// Devuelve los bytes escritos y si la descarga quedo completa.
func (c *Client) fetch(ctx context.Context, f File, out *os.File, hasher hash.Hash,
	offset *int64, meta *partMeta, progress Progress) (int64, bool, error) {

	req, err := c.newRequest(ctx, f.URL)
	if err != nil {
		return 0, false, &fatalError{err}
	}
	if *offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(*offset, 10)+"-")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		// El servidor ignoro el rango (o no habia): se empieza de cero, sin
		// anexar una respuesta completa a un parcial.
		if *offset > 0 {
			if err := restart(out, hasher); err != nil {
				return 0, false, &fatalError{err}
			}
			*offset = 0
		}
		if resp.ContentLength > 0 {
			meta.Size = resp.ContentLength
		}
	case http.StatusPartialContent:
		start, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != *offset {
			if err := restart(out, hasher); err != nil {
				return 0, false, &fatalError{err}
			}
			*offset = 0
			return 0, false, fmt.Errorf("Content-Range incoherente; se reinicia el archivo")
		}
		if total > 0 {
			meta.Size = total
		}
	case http.StatusRequestedRangeNotSatisfiable:
		// Pedir desde el final significa que ya estaba todo.
		if meta.Size > 0 && *offset == meta.Size {
			return 0, true, nil
		}
		if err := restart(out, hasher); err != nil {
			return 0, false, &fatalError{err}
		}
		*offset = 0
		return 0, false, fmt.Errorf("rango no valido; se reinicia el archivo")
	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, false, &fatalError{ErrAuth}
	case http.StatusNotFound:
		return 0, false, &fatalError{fmt.Errorf("el archivo ya no existe en el origen (404)")}
	default:
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return 0, false, fmt.Errorf("respuesta %d", resp.StatusCode)
		}
		return 0, false, &fatalError{fmt.Errorf("respuesta %d", resp.StatusCode)}
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		meta.ETag = etag
	}

	if _, err := out.Seek(*offset, io.SeekStart); err != nil {
		return 0, false, &fatalError{err}
	}
	var written int64
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return written, false, &fatalError{err}
			}
			hasher.Write(buf[:n])
			written += int64(n)
			*offset += int64(n)
			if progress != nil {
				progress(*offset, meta.Size)
			}
		}
		if rerr == io.EOF {
			if meta.Size > 0 && *offset < meta.Size {
				return written, false, fmt.Errorf("respuesta truncada")
			}
			return written, true, nil
		}
		if rerr != nil {
			return written, false, rerr
		}
	}
}

func restart(out *os.File, hasher hash.Hash) error {
	hasher.Reset()
	if err := out.Truncate(0); err != nil {
		return err
	}
	_, err := out.Seek(0, io.SeekStart)
	return err
}

// parseContentRange interpreta "bytes inicio-fin/total".
func parseContentRange(h string) (start, total int64, ok bool) {
	rest, found := strings.CutPrefix(h, "bytes ")
	if !found {
		return 0, 0, false
	}
	rng, tot, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, false
	}
	s, _, found := strings.Cut(rng, "-")
	if !found {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if tot != "*" {
		total, _ = strconv.ParseInt(tot, 10, 64)
	}
	return start, total, true
}

// FileSHA256 calcula el SHA256 de un archivo local.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
