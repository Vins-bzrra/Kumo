// Package meta traz metadados de filmes e séries (títulos, ano, pôster, episódios), sempre identificados pelo IMDb id.
// Cinemeta é o padrão (público, sem chave); TMDB entra com uma chave e devolve títulos em português.
package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	Movie  = "movie"
	Series = "series"
)

type Video struct {
	Season   int    `json:"season"`
	Episode  int    `json:"episode"`
	Name     string `json:"name"`
	Released int64  `json:"released"` // unix; 0 = desconhecido
}

type Title struct {
	ID          string   `json:"id"` // IMDb id (tt…); na busca do TMDB pode vir "tmdb:123"
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Names       []string `json:"names"` // título original e outros nomes conhecidos
	Year        int      `json:"year"`
	Poster      string   `json:"poster"`
	Background  string   `json:"background"`
	Description string   `json:"description"`
	Status      string   `json:"status"` // continuing, ended ou vazio
	Genres      []string `json:"genres"`
	Released    int64    `json:"released"` // filmes: estreia
	Videos      []Video  `json:"videos"`
}

type Provider interface {
	Name() string
	// Search procura por nome; kind vazio busca filmes e séries.
	Search(ctx context.Context, kind, q string) ([]Title, error)
	// Get traz tudo de um título, inclusive os episódios.
	Get(ctx context.Context, kind, id string) (*Title, error)
}

var hc = &http.Client{Timeout: 30 * time.Second}

func getJSON(ctx context.Context, u string, hdr map[string]string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kumo/0.1")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, dst)
}

// ---- Cinemeta

type Cinemeta struct{ base string }

func NewCinemeta(base string) *Cinemeta { return &Cinemeta{base: strings.TrimRight(base, "/")} }

func (c *Cinemeta) Name() string { return "Cinemeta" }

type cmMeta struct {
	ID          string   `json:"id"`
	IMDbID      string   `json:"imdb_id"`
	Name        string   `json:"name"`
	Poster      string   `json:"poster"`
	Background  string   `json:"background"`
	Description string   `json:"description"`
	ReleaseInfo string   `json:"releaseInfo"`
	Year        any      `json:"year"`
	Released    string   `json:"released"`
	Status      string   `json:"status"`
	Genres      []string `json:"genres"`
	Videos      []struct {
		Season   int    `json:"season"`
		Episode  int    `json:"episode"`
		Number   int    `json:"number"`
		Name     string `json:"name"`
		Title    string `json:"title"`
		Released string `json:"released"`
	} `json:"videos"`
}

var reYear = regexp.MustCompile(`\d{4}`)

func (m cmMeta) title(kind string) Title {
	t := Title{ID: m.IMDbID, Kind: kind, Name: m.Name, Poster: m.Poster, Background: m.Background,
		Description: m.Description, Genres: m.Genres, Released: unix(m.Released)}
	if t.ID == "" {
		t.ID = m.ID
	}
	if y := reYear.FindString(m.ReleaseInfo + " " + fmt.Sprint(m.Year)); y != "" {
		t.Year, _ = strconv.Atoi(y)
	}
	// "2011-2019" terminou; "2024-" ou "2024–" continua.
	ri := strings.TrimSpace(m.ReleaseInfo)
	switch {
	case strings.EqualFold(m.Status, "Ended") || len(reYear.FindAllString(ri, -1)) == 2:
		t.Status = "ended"
	case strings.EqualFold(m.Status, "Continuing") || strings.HasSuffix(ri, "-") || strings.HasSuffix(ri, "–"):
		t.Status = "continuing"
	}
	for _, v := range m.Videos {
		ep := v.Episode
		if ep == 0 {
			ep = v.Number
		}
		name := v.Name
		if name == "" {
			name = v.Title
		}
		if v.Season <= 0 || ep <= 0 {
			continue // especiais (temporada 0) ficam de fora
		}
		t.Videos = append(t.Videos, Video{Season: v.Season, Episode: ep, Name: name, Released: unix(v.Released)})
	}
	sort.Slice(t.Videos, func(i, j int) bool {
		a, b := t.Videos[i], t.Videos[j]
		return a.Season < b.Season || (a.Season == b.Season && a.Episode < b.Episode)
	})
	return t
}

func unix(s string) int64 {
	if s == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05.000Z", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func kinds(kind string) []string {
	if kind == Movie || kind == Series {
		return []string{kind}
	}
	return []string{Series, Movie}
}

// searchKinds roda a busca de cada tipo em paralelo e junta os resultados.
func searchKinds(kind string, fn func(k string) ([]Title, error)) ([]Title, error) {
	ks := kinds(kind)
	res := make([][]Title, len(ks))
	errs := make([]error, len(ks))
	var wg sync.WaitGroup
	for i, k := range ks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i], errs[i] = fn(k)
		}()
	}
	wg.Wait()
	var all []Title
	for i := range ks {
		all = append(all, res[i]...)
	}
	if len(all) == 0 && errs[0] != nil {
		return nil, errs[0]
	}
	return all, nil
}

func (c *Cinemeta) Search(ctx context.Context, kind, q string) ([]Title, error) {
	return searchKinds(kind, func(k string) ([]Title, error) {
		var out struct {
			Metas []cmMeta `json:"metas"`
		}
		u := fmt.Sprintf("%s/catalog/%s/top/search=%s.json", c.base, k, url.PathEscape(q))
		if err := getJSON(ctx, u, nil, &out); err != nil {
			return nil, fmt.Errorf("cinemeta: %w", err)
		}
		var res []Title
		for _, m := range out.Metas {
			if t := m.title(k); strings.HasPrefix(t.ID, "tt") {
				t.Videos = nil
				res = append(res, t)
			}
		}
		return res, nil
	})
}

func (c *Cinemeta) Get(ctx context.Context, kind, id string) (*Title, error) {
	var out struct {
		Meta *cmMeta `json:"meta"`
	}
	if err := getJSON(ctx, fmt.Sprintf("%s/meta/%s/%s.json", c.base, kind, url.PathEscape(id)), nil, &out); err != nil {
		return nil, fmt.Errorf("cinemeta: %w", err)
	}
	if out.Meta == nil || out.Meta.Name == "" {
		return nil, fmt.Errorf("cinemeta: %s não encontrado", id)
	}
	t := out.Meta.title(kind)
	if t.ID == "" {
		t.ID = id
	}
	return &t, nil
}
