// Package qbit fala com a WebUI API v2 do qBittorrent: adiciona torrents, acompanha o progresso e lista os arquivos.
// Os arquivos baixados ficam no disco do qBittorrent; o kumo os lê de lá (com KUMO_QBIT_PATH_MAP se os caminhos diferirem).
package qbit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Client struct {
	base, user, pass, category string
	hc                         *http.Client
	mu                         sync.Mutex
	logged                     bool
}

func New(base, user, pass, category string) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{
		base: strings.TrimRight(base, "/"), user: user, pass: pass, category: category,
		hc: &http.Client{Timeout: 60 * time.Second, Jar: jar},
	}
}

type Torrent struct {
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	State    string  `json:"state"`
	Progress float64 `json:"progress"`
	SavePath string  `json:"save_path"`
}

// Ready indica que o download terminou (o torrent pode estar semeando ou parado).
func (t *Torrent) Ready() bool {
	return t.Progress >= 1 && !strings.Contains(t.State, "checking") && t.State != "moving"
}

// Failed indica um estado terminal de erro.
func (t *Torrent) Failed() bool { return t.State == "error" || t.State == "missingFiles" }

type File struct {
	Index int64  `json:"index"`
	Name  string `json:"name"` // caminho relativo ao save_path
	Size  int64  `json:"size"`
}

func (c *Client) login(ctx context.Context) error {
	form := url.Values{"username": {c.user}, "password": {c.pass}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", c.base)
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("qbittorrent: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "Ok." {
		return fmt.Errorf("qbittorrent: login recusado (HTTP %d)", resp.StatusCode)
	}
	c.logged = true
	return nil
}

// do faz a chamada; se a sessão expirou (403), entra de novo e repete uma vez.
func (c *Client) do(ctx context.Context, method, path string, body func() (io.Reader, string), dst any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if !c.logged && c.user != "" {
			if err := c.login(ctx); err != nil {
				return err
			}
		}
		var rd io.Reader
		var ct string
		if body != nil {
			rd, ct = body()
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
		if err != nil {
			return err
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		req.Header.Set("Referer", c.base)
		resp, err := c.hc.Do(req)
		if err != nil {
			return fmt.Errorf("qbittorrent: %w", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("qbittorrent: %w", err)
		}
		if resp.StatusCode == http.StatusForbidden && c.user != "" && attempt == 0 {
			c.logged = false
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("qbittorrent: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		if dst == nil {
			return nil
		}
		return json.Unmarshal(raw, dst)
	}
	return errors.New("qbittorrent: sessão recusada")
}

func form(v url.Values) func() (io.Reader, string) {
	return func() (io.Reader, string) {
		return strings.NewReader(v.Encode()), "application/x-www-form-urlencoded"
	}
}

// Add envia um magnet ou um arquivo .torrent para a categoria do kumo.
func (c *Client) Add(ctx context.Context, magnet string, torrent []byte, name string) error {
	body := func() (io.Reader, string) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		if len(torrent) > 0 {
			fw, _ := w.CreateFormFile("torrents", "release.torrent")
			_, _ = fw.Write(torrent)
		} else {
			_ = w.WriteField("urls", magnet)
		}
		if c.category != "" {
			_ = w.WriteField("category", c.category)
		}
		if name != "" {
			_ = w.WriteField("rename", name)
		}
		w.Close()
		return &b, w.FormDataContentType()
	}
	return c.do(ctx, http.MethodPost, "/api/v2/torrents/add", body, nil)
}

// Get devolve o torrent pelo hash; nil se ainda não aparece (magnet sendo resolvido) ou não existe.
func (c *Client) Get(ctx context.Context, hash string) (*Torrent, error) {
	var list []Torrent
	if err := c.do(ctx, http.MethodGet, "/api/v2/torrents/info?hashes="+url.QueryEscape(hash), nil, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if strings.EqualFold(list[i].Hash, hash) {
			return &list[i], nil
		}
	}
	return nil, nil
}

func (c *Client) Files(ctx context.Context, hash string) ([]File, error) {
	var files []File
	err := c.do(ctx, http.MethodGet, "/api/v2/torrents/files?hash="+url.QueryEscape(hash), nil, &files)
	for i := range files {
		if files[i].Index == 0 && i > 0 { // versões antigas não mandam "index"
			files[i].Index = int64(i)
		}
	}
	return files, err
}

// Delete remove o torrent e, com deleteFiles, os arquivos do disco.
func (c *Client) Delete(ctx context.Context, hash string, deleteFiles bool) error {
	return c.do(ctx, http.MethodPost, "/api/v2/torrents/delete",
		form(url.Values{"hashes": {hash}, "deleteFiles": {fmt.Sprint(deleteFiles)}}), nil)
}
