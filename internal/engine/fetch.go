package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

var dlClient = &http.Client{} // sem timeout global: arquivos grandes; o contexto cancela

// fetchWithRetry pede um link novo à TorBox a cada tentativa e continua de onde parou.
func (e *Engine) fetchWithRetry(ctx context.Context, torrentID, fileID int64, dst string, progress func(int64)) error {
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			e.log.Warn("tentando baixar de novo", "file", fileID, "attempt", attempt+1, "err", err)
			sleep(ctx, time.Duration(attempt*10)*time.Second)
		}
		var link string
		if link, err = e.tb.Link(ctx, torrentID, fileID); err != nil {
			continue
		}
		if err = fetch(ctx, link, dst, progress); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func fetch(ctx context.Context, link, dst string, progress func(int64)) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := dlClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		progress(offset)
		return nil // já estava completo
	case resp.StatusCode == http.StatusOK && offset > 0:
		// Servidor ignorou o Range: recomeça do zero.
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	case resp.StatusCode == http.StatusPartialContent:
		progress(offset)
	case resp.StatusCode == http.StatusOK:
	default:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	_, err = io.Copy(f, &countingReader{r: resp.Body, fn: progress})
	return err
}

type countingReader struct {
	r  io.Reader
	fn func(int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.fn(int64(n))
	}
	return n, err
}

// move renomeia; se staging e biblioteca estiverem em discos diferentes, copia e apaga.
func move(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp")
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return os.Remove(src)
}
