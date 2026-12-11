// Package torbox fala direto com a API da TorBox: cria torrents, acompanha o progresso e gera links de download.
package torbox

import (
	"bytes"
	"encoding/base32"
	"encoding/hex"
	"regexp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	base, token string
	hc          *http.Client
}

func New(base, token string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), token: token, hc: &http.Client{Timeout: 60 * time.Second}}
}

type File struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"short_name"`
	Size      int64  `json:"size"`
}

type Torrent struct {
	ID               int64   `json:"id"`
	Hash             string  `json:"hash"`
	Name             string  `json:"name"`
	DownloadState    string  `json:"download_state"`
	Progress         float64 `json:"progress"`
	DownloadFinished bool    `json:"download_finished"`
	DownloadPresent  bool    `json:"download_present"`
	Files            []File  `json:"files"`
}

// Ready indica que a TorBox já tem os arquivos e eles podem ser baixados.
func (t *Torrent) Ready() bool { return t.DownloadFinished && t.DownloadPresent }

// Failed indica um estado terminal de erro na TorBox.
func (t *Torrent) Failed() bool {
	s := strings.ToLower(t.DownloadState)
	return strings.Contains(s, "error") || strings.Contains(s, "failed")
}

type envelope struct {
	Success bool            `json:"success"`
	Error   any             `json:"error"`
	Detail  string          `json:"detail"`
	Data    json.RawMessage `json:"data"`
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, contentType string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kumo/0.1")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("torbox: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("torbox: %w", err)
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("torbox: HTTP %d: resposta inválida", resp.StatusCode)
	}
	if !env.Success {
		msg := env.Detail
		if msg == "" {
			msg = fmt.Sprint(env.Error)
		}
		return fmt.Errorf("torbox: %s", msg)
	}
	if dst == nil || len(env.Data) == 0 || string(env.Data) == "null" {
		return nil
	}
	return json.Unmarshal(env.Data, dst)
}

// Create envia um magnet. Torrents em fila (sem slot livre) voltam com id 0; acompanhe-os pelo hash.
func (c *Client) Create(ctx context.Context, magnet, name string) (id int64, hash string, err error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("magnet", magnet)
	_ = w.WriteField("seed", "3") // não semear
	_ = w.WriteField("allow_zip", "false")
	if name != "" {
		_ = w.WriteField("name", name)
	}
	w.Close()
	var out struct {
		TorrentID int64  `json:"torrent_id"`
		Hash      string `json:"hash"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/torrents/createtorrent", &body, w.FormDataContentType(), &out); err != nil {
		return 0, "", err
	}
	return out.TorrentID, strings.ToLower(out.Hash), nil
}

// CreateFile envia um arquivo .torrent (indexadores que não dão magnet).
func (c *Client) CreateFile(ctx context.Context, torrent []byte, name string) (id int64, hash string, err error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, _ := w.CreateFormFile("file", "release.torrent")
	_, _ = fw.Write(torrent)
	_ = w.WriteField("seed", "3")
	_ = w.WriteField("allow_zip", "false")
	if name != "" {
		_ = w.WriteField("name", name)
	}
	w.Close()
	var out struct {
		TorrentID int64  `json:"torrent_id"`
		Hash      string `json:"hash"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/torrents/createtorrent", &body, w.FormDataContentType(), &out); err != nil {
		return 0, "", err
	}
	return out.TorrentID, strings.ToLower(out.Hash), nil
}

// Cached é um torrent que a TorBox já tem pronto: baixa na hora, sem depender de seeders.
type Cached struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Hash  string `json:"hash"`
	Files []File `json:"files"`
}

// CheckCached diz quais hashes já estão no cache da TorBox, com a lista de arquivos de cada um.
func (c *Client) CheckCached(ctx context.Context, hashes []string) (map[string]Cached, error) {
	out := map[string]Cached{}
	for i := 0; i < len(hashes); i += 50 {
		chunk := hashes[i:min(i+50, len(hashes))]
		q := url.Values{"hash": {strings.Join(chunk, ",")}, "format": {"object"}, "list_files": {"true"}}
		var page map[string]Cached
		if err := c.do(ctx, http.MethodGet, "/api/torrents/checkcached?"+q.Encode(), nil, "", &page); err != nil {
			return out, err
		}
		for h, v := range page {
			out[strings.ToLower(h)] = v
		}
	}
	return out, nil
}

var reBTIH = regexp.MustCompile(`(?i)xt=urn:btih:([0-9a-z]+)`)

// HashFromMagnet extrai o info hash (hex, minúsculo) de um magnet; aceita também a forma base32.
func HashFromMagnet(magnet string) string {
	m := reBTIH.FindStringSubmatch(magnet)
	if m == nil {
		return ""
	}
	h := m[1]
	switch len(h) {
	case 40:
		return strings.ToLower(h)
	case 32:
		if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h)); err == nil {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

// NameFromMagnet devolve o "dn" (nome) do magnet.
func NameFromMagnet(magnet string) string {
	if i := strings.Index(magnet, "?"); i >= 0 {
		if q, err := url.ParseQuery(magnet[i+1:]); err == nil {
			return q.Get("dn")
		}
	}
	return ""
}

var trackers = []string{
	"udp://tracker.opentrackr.org:1337/announce", "udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce", "udp://exodus.desync.com:6969/announce",
}

// Magnet monta um magnet a partir do hash, para releases que só trazem o hash.
func Magnet(hash, name string) string {
	v := url.Values{"dn": {name}, "tr": trackers}
	return "magnet:?xt=urn:btih:" + hash + "&" + v.Encode()
}

func (c *Client) Get(ctx context.Context, id int64) (*Torrent, error) {
	var t Torrent
	q := url.Values{"id": {strconv.FormatInt(id, 10)}, "bypass_cache": {"true"}}
	if err := c.do(ctx, http.MethodGet, "/api/torrents/mylist?"+q.Encode(), nil, "", &t); err != nil {
		return nil, err
	}
	if t.ID == 0 {
		return nil, fmt.Errorf("torbox: torrent %d não encontrado", id)
	}
	return &t, nil
}

// FindByHash procura um torrent pelo hash na lista da conta.
func (c *Client) FindByHash(ctx context.Context, hash string) (*Torrent, error) {
	var list []Torrent
	if err := c.do(ctx, http.MethodGet, "/api/torrents/mylist?bypass_cache=true", nil, "", &list); err != nil {
		return nil, err
	}
	for i := range list {
		if strings.EqualFold(list[i].Hash, hash) {
			return &list[i], nil
		}
	}
	return nil, nil
}

// Link gera o link direto de um arquivo do torrent.
func (c *Client) Link(ctx context.Context, torrentID, fileID int64) (string, error) {
	q := url.Values{
		"token":      {c.token},
		"torrent_id": {strconv.FormatInt(torrentID, 10)},
		"file_id":    {strconv.FormatInt(fileID, 10)},
		"zip_link":   {"false"},
		"redirect":   {"false"},
	}
	var link string
	if err := c.do(ctx, http.MethodGet, "/api/torrents/requestdl?"+q.Encode(), nil, "", &link); err != nil {
		return "", err
	}
	return link, nil
}

func (c *Client) Delete(ctx context.Context, id int64) error {
	body, _ := json.Marshal(map[string]any{"torrent_id": id, "operation": "delete"})
	return c.do(ctx, http.MethodPost, "/api/torrents/controltorrent", bytes.NewReader(body), "application/json", nil)
}
