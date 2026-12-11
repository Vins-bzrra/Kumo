package rules

import (
	"strings"
	"testing"

	"kumo/internal/lang"
	"kumo/internal/parser"
	"kumo/internal/prowlarr"
	"kumo/internal/store"
)

func series() (*store.Item, []store.Episode) {
	it := &store.Item{Kind: store.KindSeries, IMDbID: "tt3581920", Title: "The Last of Us", Year: 2023}
	var eps []store.Episode
	for s := 1; s <= 2; s++ {
		for e := 1; e <= 3; e++ {
			eps = append(eps, store.Episode{Season: s, Number: e})
		}
	}
	return it, eps
}

func TestCoversSeries(t *testing.T) {
	it, eps := series()
	m := NewMatcher(it, eps)
	cases := []struct {
		name string
		n    int
		why  string
	}{
		{"The.Last.of.Us.S02E03.1080p.WEB-DL", 1, ""},
		{"The Last of Us S01 1080p Dublado", 3, ""},
		{"The Last of Us S01-S02 1080p", 6, ""},
		{"The Last of Us Complete Series 1080p", 6, ""},
		{"The.Last.of.Us.S05E01.1080p", 0, "não existe"},
		{"The.Last.Ship.S01E01.1080p", 0, "título não corresponde"},
		{"The.Last.of.Us.2023.1080p", 0, "sem temporada"},
	}
	for _, c := range cases {
		got, why := m.Covers(parser.Parse(c.name), 0)
		if len(got) != c.n || (c.why != "" && !strings.Contains(why, c.why)) {
			t.Errorf("%q: %d episódios, motivo %q", c.name, len(got), why)
		}
	}
	// O IMDb id do indexador vence o nome: release em português com outro título.
	if got, why := m.Covers(parser.Parse("Ultimos.de.Nos.S01E01.1080p"), 3581920); len(got) != 1 || why != "" {
		t.Errorf("IMDb id deveria casar: %v %q", got, why)
	}
	if _, why := m.Covers(parser.Parse("The.Last.of.Us.S01E01"), 1234567); why == "" {
		t.Error("IMDb id diferente deveria recusar")
	}
}

func TestCoversMovie(t *testing.T) {
	it := &store.Item{Kind: store.KindMovie, IMDbID: "tt1234567", Title: "Coyote vs. Acme", Year: 2026,
		Aliases: []string{"Coiote vs. Acme"}}
	m := NewMatcher(it, []store.Episode{{}})
	for name, ok := range map[string]bool{
		"Coyote.vs.Acme.2026.2160p.UHD.BluRay.REMUX-LACTATO": true,
		"Coiote vs Acme 2026 1080p Dublado":                  true,
		"Coyote vs Acme 2027 1080p":                          true, // ano ±1
		"Coyote vs Acme 1990 1080p":                          false,
		"Coyote vs Acme S01E01 1080p":                        false,
	} {
		_, why := m.Covers(parser.Parse(name), 0)
		if (why == "") != ok {
			t.Errorf("%q: motivo %q", name, why)
		}
	}
}

func TestCoversMoviePart(t *testing.T) {
	it := &store.Item{Kind: store.KindMovie, IMDbID: "tt1951266", Title: "The Hunger Games: Mockingjay - Part 2", Year: 2015,
		Names: []string{"Jogos Vorazes: A Esperança - O Final"}}
	m := NewMatcher(it, []store.Episode{{}})
	// Todos chegam com o mesmo IMDb id (como no Torrentio); a parte no nome decide.
	for name, ok := range map[string]bool{
		"Jogos Vorazes A Esperança O Final 2016 1080p Bluray Dublado":      true,
		"The.Hunger.Games.Mockingjay.Part.2.2015.1080p.BluRay":             true,
		"The Hunger Games Mockingjay Part II 2015 1080p":                   true,
		"Jogos Vorazes - A Esperanca Parte 1 (2015) BRRip 720p HD Dublado": false,
		"The.Hunger.Games.Mockingjay.Part.1.2014.1080p":                    false,
	} {
		_, why := m.Covers(parser.Parse(name), 1951266)
		if (why == "") != ok {
			t.Errorf("%q: motivo %q", name, why)
		}
	}
}

func cand(title string, seeders int, cached bool) Candidate {
	c := Candidate{Release: prowlarr.Release{Title: title, Seeders: seeders, Size: 4 << 30}, Parsed: parser.Parse(title), Cached: cached}
	c.Langs = c.Parsed.Langs
	c.Episodes = []store.Key{{}}
	return c
}

func TestEvaluateLanguage(t *testing.T) {
	p := store.DefaultProfile()
	dub := cand("Filme 2024 1080p WEB-DL DUAL", 10, false)
	leg := cand("Filme 2024 1080p WEB-DL Legendado", 10, false)
	none := cand("Filme 2024 1080p WEB-DL x264", 10, true)
	for _, c := range []*Candidate{&dub, &leg, &none} {
		Evaluate(p, c)
	}
	if dub.Rejected != "" || leg.Rejected != "" {
		t.Fatalf("dublado/legendado deveriam passar: %q %q", dub.Rejected, leg.Rejected)
	}
	if dub.Score <= leg.Score {
		t.Errorf("dublado (%d) deveria valer mais que legendado (%d)", dub.Score, leg.Score)
	}
	if none.Rejected != ReasonNoPT || !none.LangPending {
		t.Errorf("sem português e em cache: recusado e pendente de ffprobe; veio %q pending=%v", none.Rejected, none.LangPending)
	}

	p.Language = store.LangDub
	leg2 := cand("Filme 2024 1080p WEB-DL Legendado", 10, false)
	Evaluate(p, &leg2)
	if leg2.Rejected != ReasonNoDub || leg2.LangPending {
		t.Errorf("perfil dublado recusa legendado fora do cache sem pendência: %q %v", leg2.Rejected, leg2.LangPending)
	}

	p.ConfirmedOnly = true
	conf := cand("Filme 2024 1080p WEB-DL", 10, true)
	conf.Langs = lang.Langs{Audio: []string{"pt-BR", "en"}, AudioFrom: lang.FromProbe}
	Evaluate(p, &conf)
	if conf.Rejected != "" {
		t.Errorf("áudio confirmado pelo ffprobe deveria passar: %q", conf.Rejected)
	}
}

func TestEvaluateFilters(t *testing.T) {
	p := store.DefaultProfile()
	cam := cand("Filme 2024 HDCAM Dublado", 50, false)
	Evaluate(p, &cam)
	if !strings.Contains(cam.Rejected, "CAM") {
		t.Errorf("CAM deveria ser recusado: %q", cam.Rejected)
	}
	noSeeds := cand("Filme 2024 1080p Dublado", 0, false)
	Evaluate(p, &noSeeds)
	if !strings.Contains(noSeeds.Rejected, "seeders") {
		t.Errorf("sem seeders deveria ser recusado: %q", noSeeds.Rejected)
	}
	cachedNoSeeds := cand("Filme 2024 1080p Dublado", 0, true)
	Evaluate(p, &cachedNoSeeds)
	if cachedNoSeeds.Rejected != "" {
		t.Errorf("no cache da TorBox seeders não importam: %q", cachedNoSeeds.Rejected)
	}
	res := cand("Filme 2024 480p Dublado", 10, false)
	Evaluate(p, &res)
	if !strings.Contains(res.Rejected, "resolução") {
		t.Errorf("480p fora do perfil: %q", res.Rejected)
	}
}
