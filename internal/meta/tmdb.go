package meta

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// TMDB usa a API v3. A chave pode ser a "API Key" curta ou o "Read Access Token" (Bearer) longo.
type TMDB struct {
	key, lang string
	base      string
}

func NewTMDB(key, lang string) *TMDB {
	return &TMDB{key: key, lang: lang, base: "https://api.themoviedb.org/3"}
}

func (t *TMDB) Name() string { return "TMDB" }

const tmdbImg = "https://image.tmdb.org/t/p/"

func (t *TMDB) get(ctx context.Context, path string, q url.Values, dst any) error {
	if t.key == "" {
		return errors.New("tmdb: defina KUMO_TMDB_KEY")
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("language", t.lang)
	hdr := map[string]string{}
	if len(t.key) > 40 {
		hdr["Authorization"] = "Bearer " + t.key
	} else {
		q.Set("api_key", t.key)
	}
	if err := getJSON(ctx, t.base+path+"?"+q.Encode(), hdr, dst); err != nil {
		return fmt.Errorf("tmdb: %w", err)
	}
	return nil
}

type tmItem struct {
	ID            int     `json:"id"`
	Title         string  `json:"title"`
	Name          string  `json:"name"`
	OriginalTitle string  `json:"original_title"`
	OriginalName  string  `json:"original_name"`
	Overview      string  `json:"overview"`
	PosterPath    string  `json:"poster_path"`
	BackdropPath  string  `json:"backdrop_path"`
	ReleaseDate   string  `json:"release_date"`
	FirstAirDate  string  `json:"first_air_date"`
	Status        string  `json:"status"`
	Popularity    float64 `json:"popularity"`
	Genres        []struct {
		Name string `json:"name"`
	} `json:"genres"`
	Seasons []struct {
		SeasonNumber int `json:"season_number"`
	} `json:"seasons"`
	ExternalIDs struct {
		IMDbID string `json:"imdb_id"`
	} `json:"external_ids"`
}

func (it tmItem) title(kind string) Title {
	out := Title{Kind: kind, Name: it.Title, Description: it.Overview, ID: it.ExternalIDs.IMDbID}
	date := it.ReleaseDate
	orig := it.OriginalTitle
	if kind == Series {
		out.Name, date, orig = it.Name, it.FirstAirDate, it.OriginalName
	}
	if orig != "" && orig != out.Name {
		out.Names = []string{orig}
	}
	if len(date) >= 4 {
		out.Year, _ = strconv.Atoi(date[:4])
	}
	out.Released = unix(date)
	if it.PosterPath != "" {
		out.Poster = tmdbImg + "w500" + it.PosterPath
	}
	if it.BackdropPath != "" {
		out.Background = tmdbImg + "w1280" + it.BackdropPath
	}
	for _, g := range it.Genres {
		out.Genres = append(out.Genres, g.Name)
	}
	switch it.Status {
	case "Ended", "Canceled":
		out.Status = "ended"
	case "Returning Series", "In Production", "Planned":
		out.Status = "continuing"
	}
	return out
}

func tmdbKind(kind string) string {
	if kind == Series {
		return "tv"
	}
	return "movie"
}

// Search devolve ids "tmdb:<n>": o IMDb id só vem no detalhe, e Get resolve na hora de adicionar.
func (t *TMDB) Search(ctx context.Context, kind, q string) ([]Title, error) {
	return searchKinds(kind, func(k string) ([]Title, error) {
		var out struct {
			Results []tmItem `json:"results"`
		}
		if err := t.get(ctx, "/search/"+tmdbKind(k), url.Values{"query": {q}}, &out); err != nil {
			return nil, err
		}
		var res []Title
		for _, it := range out.Results {
			ti := it.title(k)
			ti.ID = fmt.Sprintf("tmdb:%d", it.ID)
			res = append(res, ti)
		}
		return res, nil
	})
}

func (t *TMDB) Get(ctx context.Context, kind, id string) (*Title, error) {
	tid := strings.TrimPrefix(id, "tmdb:")
	if strings.HasPrefix(id, "tt") {
		var found struct {
			Movie []tmItem `json:"movie_results"`
			TV    []tmItem `json:"tv_results"`
		}
		if err := t.get(ctx, "/find/"+url.PathEscape(id), url.Values{"external_source": {"imdb_id"}}, &found); err != nil {
			return nil, err
		}
		list := found.Movie
		if kind == Series {
			list = found.TV
		}
		if len(list) == 0 {
			return nil, fmt.Errorf("tmdb: %s não encontrado", id)
		}
		tid = strconv.Itoa(list[0].ID)
	}
	var it tmItem
	if err := t.get(ctx, "/"+tmdbKind(kind)+"/"+url.PathEscape(tid), url.Values{"append_to_response": {"external_ids"}}, &it); err != nil {
		return nil, err
	}
	out := it.title(kind)
	if out.ID == "" {
		if !strings.HasPrefix(id, "tt") {
			return nil, errors.New("tmdb: este título não tem IMDb id; não dá para buscar releases por ele")
		}
		out.ID = id
	}
	if kind != Series {
		return &out, nil
	}
	for _, s := range it.Seasons {
		if s.SeasonNumber <= 0 {
			continue
		}
		var season struct {
			Episodes []struct {
				EpisodeNumber int    `json:"episode_number"`
				Name          string `json:"name"`
				AirDate       string `json:"air_date"`
			} `json:"episodes"`
		}
		if err := t.get(ctx, fmt.Sprintf("/tv/%s/season/%d", tid, s.SeasonNumber), nil, &season); err != nil {
			return nil, err
		}
		for _, e := range season.Episodes {
			out.Videos = append(out.Videos, Video{Season: s.SeasonNumber, Episode: e.EpisodeNumber, Name: e.Name, Released: unix(e.AirDate)})
		}
	}
	return &out, nil
}
