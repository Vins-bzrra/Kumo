// Package rules decide se um release é do filme ou série, quais episódios cobre e quanto vale segundo o perfil.
package rules

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"kumo/internal/lang"
	"kumo/internal/parser"
	"kumo/internal/prowlarr"
	"kumo/internal/store"
)

type Candidate struct {
	prowlarr.Release
	Parsed   parser.Release `json:"parsed"`
	Episodes []store.Key    `json:"episodes"` // episódios do item que o release cobre; filme = [{0,0}]
	Cached   bool           `json:"cached"`   // já está no cache da TorBox
	Langs    lang.Langs     `json:"langs"`
	Score    int            `json:"score"`
	Rejected string         `json:"rejected,omitempty"`
	Reasons  []string       `json:"reasons"`
	// LangPending: recusado só pelo idioma, e o ffprobe na TorBox pode tirar a dúvida.
	LangPending bool `json:"langPending"`
}

// Matcher compara releases com um item da biblioteca.
type Matcher struct {
	item   *store.Item
	titles map[string]bool
	imdb   int
	bySeas map[int][]store.Key // episódios conhecidos por temporada
	all    []store.Key
	parts  map[string]bool // "parte N" nos títulos do filme (ex.: Mockingjay Part 2)
}

func key(s string) string { return strings.ReplaceAll(parser.Normalize(s), " ", "") }

// rePart acha o número da parte no nome: "Parte 1", "Part 2", "Part II".
var rePart = regexp.MustCompile(`\b(?:parte|part)\s+(\d+|i{1,3}|iv)\b`)

func partOf(s string) string {
	m := rePart.FindStringSubmatch(parser.Normalize(s))
	if m == nil {
		return ""
	}
	if n, ok := map[string]string{"i": "1", "ii": "2", "iii": "3", "iv": "4"}[m[1]]; ok {
		return n
	}
	return m[1]
}

func NewMatcher(it *store.Item, eps []store.Episode) *Matcher {
	m := &Matcher{item: it, titles: map[string]bool{}, bySeas: map[int][]store.Key{}, parts: map[string]bool{}}
	for _, t := range it.AllTitles() {
		if p := partOf(t); p != "" {
			m.parts[p] = true
		}
		if k := key(t); k != "" {
			m.titles[k] = true
		}
		// "Coyote vs. Acme: O Filme" também aparece só como "Coyote vs Acme".
		if i := strings.IndexAny(t, ":–"); i > 0 {
			if k := key(t[:i]); len(k) >= 4 {
				m.titles[k] = true
			}
		}
	}
	m.imdb, _ = strconv.Atoi(strings.TrimPrefix(it.IMDbID, "tt"))
	for _, e := range eps {
		if e.Season > 0 {
			m.bySeas[e.Season] = append(m.bySeas[e.Season], e.Key())
			m.all = append(m.all, e.Key())
		}
	}
	return m
}

// Covers devolve os episódios do item cobertos pelo release, ou o motivo de não casar.
// imdb é o id que o indexador informou (0 = nenhum).
func (m *Matcher) Covers(r parser.Release, imdb int) ([]store.Key, string) {
	sameID := imdb > 0 && imdb == m.imdb
	if imdb > 0 && m.imdb > 0 && !sameID {
		return nil, fmt.Sprintf("indexador diz que é outro título (tt%07d)", imdb)
	}
	if !sameID && !m.titles[key(r.Title)] {
		return nil, "título não corresponde"
	}
	it := m.item
	if it.IsMovie() {
		if r.IsEpisodic() {
			return nil, "é episódio de série"
		}
		if r.Year > 0 && it.Year > 0 && (r.Year < it.Year-1 || r.Year > it.Year+1) {
			return nil, fmt.Sprintf("ano %d, o filme é de %d", r.Year, it.Year)
		}
		// O IMDb id da fonte às vezes está errado ("Parte 1" ligado à Parte 2): a parte no nome manda.
		if p := partOf(r.Title); p != "" && len(m.parts) > 0 && !m.parts[p] {
			return nil, "é a parte " + p + " de outro filme"
		}
		return []store.Key{store.MovieKey}, ""
	}
	switch {
	case len(r.Episodes) > 0:
		var out []store.Key
		for _, e := range r.Episodes {
			k := store.Key{S: r.Seasons[0], E: e}
			if slices.Contains(m.bySeas[k.S], k) {
				out = append(out, k)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Sprintf("S%02dE%v não existe na série", r.Seasons[0], r.Episodes)
		}
		return out, ""
	case len(r.Seasons) > 0:
		var out []store.Key
		for _, s := range r.Seasons {
			out = append(out, m.bySeas[s]...)
		}
		if len(out) == 0 {
			return nil, fmt.Sprintf("temporada %v desconhecida", r.Seasons)
		}
		return out, ""
	case r.Complete:
		if len(m.all) == 0 {
			return nil, "série sem episódios conhecidos"
		}
		return slices.Clone(m.all), ""
	}
	return nil, "sem temporada nem episódio no nome"
}

const (
	ReasonNoPT        = "sem português (áudio ou legenda)"
	ReasonNoDub       = "sem áudio em português"
	ReasonUnconfirmed = "idioma não confirmado pelo ffprobe"
)

// LangCheck diz se os idiomas atendem ao perfil; "" = atende.
func LangCheck(p store.Profile, l lang.Langs) string {
	switch p.Language {
	case store.LangDub:
		if !l.AudioPT() {
			return ReasonNoDub
		}
		if p.ConfirmedOnly && !l.AudioConfirmed() {
			return ReasonUnconfirmed
		}
	case store.LangDubOrSub, "":
		audio, subs := l.AudioPT(), l.SubsPT()
		if !audio && !subs {
			return ReasonNoPT
		}
		if p.ConfirmedOnly && !(audio && l.AudioConfirmed()) && !(subs && l.SubsConfirmed()) {
			return ReasonUnconfirmed
		}
	}
	return ""
}

// Evaluate aplica o perfil ao candidato e calcula a pontuação.
func Evaluate(p store.Profile, c *Candidate) {
	r := c.Parsed
	lname := strings.ToLower(c.Title)
	reject := func(why string) {
		if c.Rejected == "" {
			c.Rejected = why
		}
	}
	reason := func(s string) { c.Reasons = append(c.Reasons, s) }

	if r.Source == "cam" && !p.AllowCam {
		reject("gravação de cinema (CAM/TS)")
	}
	resRank := -1
	if len(p.Resolutions) > 0 {
		resRank = slices.IndexFunc(p.Resolutions, func(x string) bool { return strings.EqualFold(x, r.Resolution) })
		if resRank < 0 {
			reject("resolução " + orDash(r.Resolution) + " não aceita")
		}
	}
	for _, w := range p.Require {
		if w != "" && !strings.Contains(lname, strings.ToLower(w)) {
			reject("falta o termo \"" + w + "\"")
		}
	}
	for _, w := range p.Exclude {
		if w != "" && strings.Contains(lname, strings.ToLower(w)) {
			reject("contém o termo \"" + w + "\"")
		}
	}
	// No cache da TorBox o release baixa na hora: seeders não importam.
	if !c.Cached && c.Seeders < p.MinSeeders {
		reject(fmt.Sprintf("%d seeders (mínimo %d)", c.Seeders, p.MinSeeders))
	}
	if p.CachedOnly && !c.Cached {
		reject("fora do cache da TorBox")
	}
	if c.Size > 0 {
		per := float64(c.Size) / float64(max(len(c.Episodes), 1))
		if p.MaxSizeGB > 0 && per > p.MaxSizeGB*(1<<30) {
			reject(fmt.Sprintf("%.1f GiB por arquivo (máximo %.1f)", per/(1<<30), p.MaxSizeGB))
		}
		if p.MinSizeMB > 0 && per < float64(p.MinSizeMB)*(1<<20) {
			reject(fmt.Sprintf("%.0f MiB por arquivo (mínimo %d)", per/(1<<20), p.MinSizeMB))
		}
	}
	if why := LangCheck(p, c.Langs); why != "" {
		// O ffprobe só muda a resposta se o release está no cache e o áudio ainda não foi lido.
		c.LangPending = c.Rejected == "" && c.Cached && c.Langs.AudioFrom != lang.FromProbe
		reject(why)
	}

	score := 0
	if resRank >= 0 {
		score += 300 - resRank*100
	}
	if c.Langs.AudioPT() {
		if p.PreferDub {
			score += 400
		} else {
			score += 200
		}
		if c.Langs.AudioConfirmed() {
			score += 100
			reason("áudio PT confirmado")
		} else {
			reason("áudio PT provável")
		}
	}
	if c.Langs.SubsPT() {
		score += 150
		if c.Langs.SubsConfirmed() {
			score += 50
			reason("legenda PT confirmada")
		} else {
			reason("legenda PT provável")
		}
	}
	if c.Cached {
		score += 250
		reason("no cache da TorBox")
	}
	if p.Codec != "" && strings.EqualFold(p.Codec, r.Codec) {
		score += 50
		reason("codec preferido")
	}
	if p.Source != "" && strings.EqualFold(p.Source, r.Source) {
		score += 40
		reason("origem preferida")
	}
	for _, w := range p.Prefer {
		if w != "" && strings.Contains(lname, strings.ToLower(w)) {
			score += 25
			reason("termo \"" + w + "\"")
		}
	}
	if p.PreferPack && len(c.Episodes) > 1 {
		score += 60
		reason("pack")
	}
	score += min(c.Seeders, 100) / 5
	c.Score = score
}

// Sort ordena: aceitos primeiro, depois por pontuação e por seeders.
func Sort(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if (a.Rejected == "") != (b.Rejected == "") {
			return a.Rejected == ""
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Seeders > b.Seeders
	})
}

func orDash(s string) string {
	if s == "" {
		return "desconhecida"
	}
	return s
}
