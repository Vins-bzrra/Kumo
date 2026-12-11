package meta

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// PTNames busca os nomes do título em português. Releases brasileiros usam o nome nacional
// ("Jogos.Vorazes.A.Esperança.O.Final.2016…"), que nem o Cinemeta nem o título original trazem.
//
// Fontes: TMDB (tradução pt-BR e títulos alternativos do Brasil e de Portugal), se houver chave,
// e Wikidata (rótulos e apelidos em pt-br e pt), que é público e não pede chave.
type PTNames struct {
	tmdb     *TMDB // nil sem KUMO_TMDB_KEY
	wikidata string
}

func NewPTNames(tmdbKey, wikidataURL string) *PTNames {
	p := &PTNames{wikidata: wikidataURL}
	if tmdbKey != "" {
		p.tmdb = NewTMDB(tmdbKey, "pt-BR")
	}
	return p
}

// HasTMDB diz se o TMDB, a fonte mais certeira para o título brasileiro, está em uso.
func (p *PTNames) HasTMDB() bool { return p.tmdb != nil }

// Get devolve os nomes em português conhecidos para o IMDb id, o título brasileiro primeiro.
// Falha numa fonte não impede a outra; sem nenhum nome, devolve o último erro.
func (p *PTNames) Get(ctx context.Context, kind, imdb string) ([]string, error) {
	var out []string
	var lastErr error
	if p.tmdb != nil {
		names, err := p.fromTMDB(ctx, kind, imdb)
		if err != nil {
			lastErr = err
		}
		out = appendNames(out, names...)
	}
	names, err := p.fromWikidata(ctx, imdb)
	if err != nil {
		lastErr = err
	}
	out = appendNames(out, names...)
	if len(out) == 0 {
		return nil, lastErr
	}
	return out, nil
}

// appendNames junta nomes sem repetir (ignorando maiúsculas) e sem vazios.
func appendNames(dst []string, names ...string) []string {
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !slices.ContainsFunc(dst, func(x string) bool { return strings.EqualFold(x, n) }) {
			dst = append(dst, n)
		}
	}
	return dst
}

func (p *PTNames) fromTMDB(ctx context.Context, kind, imdb string) ([]string, error) {
	var found struct {
		Movie []tmItem `json:"movie_results"`
		TV    []tmItem `json:"tv_results"`
	}
	if err := p.tmdb.get(ctx, "/find/"+url.PathEscape(imdb), url.Values{"external_source": {"imdb_id"}}, &found); err != nil {
		return nil, err
	}
	list := found.Movie
	if kind == Series {
		list = found.TV
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("tmdb: %s não encontrado", imdb)
	}
	base := "/" + tmdbKind(kind) + "/" + strconv.Itoa(list[0].ID)
	var out []string

	// Tradução: pt-BR primeiro, depois pt-PT.
	var tr struct {
		Translations []struct {
			Country  string `json:"iso_3166_1"`
			Language string `json:"iso_639_1"`
			Data     struct {
				Title string `json:"title"`
				Name  string `json:"name"`
			} `json:"data"`
		} `json:"translations"`
	}
	if err := p.tmdb.get(ctx, base+"/translations", nil, &tr); err != nil {
		return nil, err
	}
	for _, country := range []string{"BR", "PT"} {
		for _, t := range tr.Translations {
			if t.Language == "pt" && t.Country == country {
				out = append(out, t.Data.Title, t.Data.Name)
			}
		}
	}

	// Títulos alternativos do Brasil e de Portugal (relançamentos, nomes antigos...).
	var alt struct {
		Titles  []tmAlt `json:"titles"`  // filmes
		Results []tmAlt `json:"results"` // séries
	}
	if err := p.tmdb.get(ctx, base+"/alternative_titles", nil, &alt); err != nil {
		return out, nil
	}
	for _, t := range append(alt.Titles, alt.Results...) {
		if t.Country == "BR" || t.Country == "PT" {
			out = append(out, t.Title)
		}
	}
	return out, nil
}

type tmAlt struct {
	Country string `json:"iso_3166_1"`
	Title   string `json:"title"`
}

func (p *PTNames) fromWikidata(ctx context.Context, imdb string) ([]string, error) {
	var search struct {
		Query struct {
			Search []struct {
				Title string `json:"title"`
			} `json:"search"`
		} `json:"query"`
	}
	q := url.Values{"action": {"query"}, "list": {"search"}, "srsearch": {"haswbstatement:P345=" + imdb}, "format": {"json"}}
	if err := getJSON(ctx, p.wikidata+"?"+q.Encode(), nil, &search); err != nil {
		return nil, fmt.Errorf("wikidata: %w", err)
	}
	if len(search.Query.Search) == 0 {
		return nil, nil
	}
	var ent struct {
		Entities map[string]struct {
			Labels  map[string]struct{ Value string }   `json:"labels"`
			Aliases map[string][]struct{ Value string } `json:"aliases"`
		} `json:"entities"`
	}
	q = url.Values{"action": {"wbgetentities"}, "ids": {search.Query.Search[0].Title}, "props": {"labels|aliases"}, "languages": {"pt-br|pt"}, "format": {"json"}}
	if err := getJSON(ctx, p.wikidata+"?"+q.Encode(), nil, &ent); err != nil {
		return nil, fmt.Errorf("wikidata: %w", err)
	}
	var out []string
	for _, e := range ent.Entities {
		for _, l := range []string{"pt-br", "pt"} {
			out = append(out, e.Labels[l].Value)
			for _, al := range e.Aliases[l] {
				out = append(out, al.Value)
			}
		}
	}
	return out, nil
}
