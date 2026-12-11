// Package dmm lê as hashlists públicas do Debrid Media Manager (github.com/debridmediamanager/hashlists).
// Cada arquivo é um HTML com a lista comprimida (lz-string) no link; nada é pedido ao servidor do DMM.
package dmm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Torrent é uma entrada da hashlist.
type Torrent struct {
	Name string `json:"filename"`
	Hash string `json:"hash"`
	Size int64  `json:"bytes"`
}

// List é um arquivo do repositório; o SHA muda se o conteúdo mudar.
type List struct {
	Path string
	SHA  string
}

var reData = regexp.MustCompile(`hashlist#([A-Za-z0-9+\-$ ]+)"`)
var reHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ErrNoData marca as hashlists sem dados no arquivo: vazias ou que só apontam para o servidor do DMM (hashlist#id=…).
var ErrNoData = errors.New("hashlist sem dados no arquivo")

// Parse extrai os torrents de um arquivo da hashlist.
func Parse(page []byte) ([]Torrent, error) {
	m := reData.FindSubmatch(page)
	if m == nil || strings.Contains(string(page), "hashlist#id=") {
		return nil, ErrNoData
	}
	raw, err := decompressURI(string(m[1]))
	if err != nil {
		return nil, err
	}
	var list []Torrent
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		// Formato antigo/alternativo: {"title": ..., "torrents": [...]}.
		var obj struct {
			Torrents []Torrent `json:"torrents"`
		}
		if err2 := json.Unmarshal([]byte(raw), &obj); err2 != nil {
			return nil, fmt.Errorf("hashlist: %w", err)
		}
		list = obj.Torrents
	}
	out := list[:0]
	for _, t := range list {
		t.Hash = strings.ToLower(strings.TrimSpace(t.Hash))
		t.Name = strings.TrimSpace(t.Name)
		if reHash.MatchString(t.Hash) && t.Name != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

type Client struct {
	api, raw string
	hc       *http.Client
}

func New(repo string) *Client {
	return &Client{
		api: "https://api.github.com/repos/" + repo + "/git/trees/main",
		raw: "https://raw.githubusercontent.com/" + repo + "/main/",
		hc:  &http.Client{Timeout: 2 * time.Minute},
	}
}

// Lists devolve todos os arquivos .html do repositório (uma chamada à API do GitHub).
func (c *Client) Lists(ctx context.Context) ([]List, error) {
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	body, err := c.get(ctx, c.api, 64<<20)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &tree); err != nil {
		return nil, fmt.Errorf("dmm: árvore inválida: %w", err)
	}
	var out []List
	for _, t := range tree.Tree {
		if t.Type == "blob" && strings.HasSuffix(t.Path, ".html") {
			out = append(out, List{Path: t.Path, SHA: t.SHA})
		}
	}
	return out, nil
}

// Fetch baixa e interpreta um arquivo da hashlist.
func (c *Client) Fetch(ctx context.Context, path string) ([]Torrent, error) {
	body, err := c.get(ctx, c.raw+path, 64<<20)
	if err != nil {
		return nil, err
	}
	return Parse(body)
}

func (c *Client) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kumo")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("dmm: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("dmm: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("dmm: HTTP %d em %s", resp.StatusCode, url)
	}
	return body, nil
}
