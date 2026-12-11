// Package prowlarr busca releases pela API do Prowlarr (todos os indexadores configurados nele de uma vez).
package prowlarr

import (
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
)

// Categorias Newznab usadas pelo Prowlarr.
const (
	CatMovies = 2000
	CatTV     = 5000
)

type Release struct {
	Title       string    `json:"title"`
	Indexer     string    `json:"indexer"`
	Size        int64     `json:"size"`
	Seeders     int       `json:"seeders"`
	Leechers    int       `json:"leechers"`
	InfoHash    string    `json:"infoHash"`
	MagnetURL   string    `json:"magnetUrl"`
	DownloadURL string    `json:"downloadUrl"`
	InfoURL     string    `json:"infoUrl"`
	Published   time.Time `json:"publishDate"`
	IMDbID      int       `json:"imdbId"`
	GUID        string    `json:"guid"`
}

type Query struct {
	Q          string
	Type       string // search, movie ou tvsearch
	Categories []int
}

type Client struct {
	base, key string
	hc        *http.Client
}

var ErrNotConfigured = errors.New("Prowlarr não configurado: defina KUMO_PROWLARR_URL e KUMO_PROWLARR_KEY")

func New(base, key string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), key: key, hc: &http.Client{Timeout: 90 * time.Second}}
}

func (c *Client) Configured() bool { return c.base != "" && c.key != "" }

// Search consulta o Prowlarr. Aceita os termos especiais dele, como "{ImdbId:tt0111161}{Season:1}{Episode:2}".
func (c *Client) Search(ctx context.Context, q Query) ([]Release, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	v := url.Values{"query": {q.Q}, "type": {q.Type}, "limit": {"100"}, "offset": {"0"}}
	for _, cat := range q.Categories {
		v.Add("categories", strconv.Itoa(cat))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/search?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", c.key)
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prowlarr: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("prowlarr: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("prowlarr: HTTP %d: %s", resp.StatusCode, snippet(body))
	}
	var out []Release
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("prowlarr: resposta inválida: %w", err)
	}
	for i := range out {
		r := &out[i]
		if r.MagnetURL == "" && strings.HasPrefix(r.GUID, "magnet:") {
			r.MagnetURL = r.GUID
		}
		r.InfoHash = strings.ToLower(r.InfoHash)
	}
	return out, nil
}

// Resolve segue o link de download do Prowlarr: devolve um magnet ou o conteúdo do arquivo .torrent.
// O primeiro link precisa ser do próprio Prowlarr, para o Kumo não virar um proxy de URLs arbitrárias.
func (c *Client) Resolve(ctx context.Context, link string) (magnet string, torrent []byte, err error) {
	if strings.HasPrefix(link, "magnet:") {
		return link, nil, nil
	}
	u, err := url.Parse(link)
	b, _ := url.Parse(c.base)
	if err != nil || b == nil || c.base == "" || !strings.EqualFold(u.Host, b.Host) {
		return "", nil, errors.New("link de download fora do Prowlarr")
	}
	hc := &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for hop := 0; hop < 5; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		if err != nil {
			return "", nil, err
		}
		if hop == 0 {
			req.Header.Set("X-Api-Key", c.key)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return "", nil, fmt.Errorf("baixar o .torrent: %w", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			if strings.HasPrefix(loc, "magnet:") {
				return loc, nil, nil
			}
			next, err := resp.Request.URL.Parse(loc)
			if err != nil || loc == "" {
				return "", nil, errors.New("redirecionamento inválido")
			}
			link = next.String()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return "", nil, fmt.Errorf("baixar o .torrent: HTTP %d", resp.StatusCode)
		}
		if len(body) == 0 || body[0] != 'd' {
			return "", nil, errors.New("o indexador não devolveu um arquivo .torrent")
		}
		return "", body, nil
	}
	return "", nil, errors.New("redirecionamentos demais")
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
