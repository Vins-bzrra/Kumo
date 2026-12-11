// Package torrentio consulta o addon público do Torrentio, o mesmo que o Stremio usa. Ele já liga cada
// torrent ao IMDb id e coleta sites brasileiros (Comando, BLUDV, THEPIRATEFILMES, LAPUMiA...)
// que não estão no DMM nem nos indexadores públicos do Prowlarr.
package torrentio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Release é um torrent devolvido pelo Torrentio.
type Release struct {
	Title   string // nome do torrent (primeira linha do título)
	File    string // nome do arquivo de vídeo, quando o Torrentio informa (às vezes diz DUAL e o torrent não)
	Hash    string
	Size    int64 // do arquivo de vídeo escolhido (em packs, do episódio)
	Seeders int
	Source  string // site de onde o Torrentio tirou (Comando, ThePirateBay...)
}

type Client struct {
	base string
	hc   *http.Client
}

func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), hc: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) Configured() bool { return c.base != "" }

// Movie devolve os torrents de um filme.
func (c *Client) Movie(ctx context.Context, imdb string) ([]Release, error) {
	return c.streams(ctx, "/stream/movie/"+imdb+".json")
}

// Episode devolve os torrents que têm o episódio (inclusive packs da temporada).
func (c *Client) Episode(ctx context.Context, imdb string, season, episode int) ([]Release, error) {
	return c.streams(ctx, fmt.Sprintf("/stream/series/%s:%d:%d.json", imdb, season, episode))
}

var (
	reSeeders = regexp.MustCompile(`👤\s*(\d+)`)
	reSize    = regexp.MustCompile(`💾\s*([\d.]+)\s*(TB|GB|MB|KB)`)
	reSource  = regexp.MustCompile(`⚙️\s*([^\n]+)`)
	reHash    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func (c *Client) streams(ctx context.Context, path string) ([]Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kumo")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("torrentio: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("torrentio: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("torrentio: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Streams []struct {
			Title         string `json:"title"`
			InfoHash      string `json:"infoHash"`
			BehaviorHints struct {
				Filename string `json:"filename"`
			} `json:"behaviorHints"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("torrentio: resposta inválida: %w", err)
	}
	var list []Release
	for _, s := range out.Streams {
		if r, ok := parse(s.Title, s.InfoHash); ok {
			r.File = s.BehaviorHints.Filename
			list = append(list, r)
		}
	}
	return list, nil
}

// parse lê o título do Torrentio: "nome do torrent\n[arquivo\n]👤 12 💾 2.8 GB ⚙️ Comando[\nbandeiras]".
func parse(title, hash string) (Release, bool) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	name, _, _ := strings.Cut(title, "\n")
	name = strings.TrimSpace(name)
	if !reHash.MatchString(hash) || name == "" {
		return Release{}, false
	}
	r := Release{Title: name, Hash: hash}
	if m := reSeeders.FindStringSubmatch(title); m != nil {
		r.Seeders, _ = strconv.Atoi(m[1])
	}
	if m := reSize.FindStringSubmatch(title); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		mult := map[string]float64{"KB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40}[m[2]]
		r.Size = int64(v * mult)
	}
	if m := reSource.FindStringSubmatch(title); m != nil {
		r.Source = strings.TrimSpace(m[1])
	}
	return r, true
}
