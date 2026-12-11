// Package parser extrai título, ano, temporada, episódios e qualidade de nomes de release de filmes e séries.
package parser

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"kumo/internal/lang"
)

type Release struct {
	Name       string     `json:"name"`
	Title      string     `json:"title"`
	Year       int        `json:"year"`
	Seasons    []int      `json:"seasons"`  // temporadas cobertas; vazio = não informado
	Episodes   []int      `json:"episodes"` // vazio com Seasons = pack da temporada
	Complete   bool       `json:"complete"` // "Complete", "Série Completa" sem temporada: todas
	Resolution string     `json:"resolution"`
	Codec      string     `json:"codec"`
	Source     string     `json:"source"` // remux, bluray, web, hdtv, cam
	HDR        []string   `json:"hdr"`
	Group      string     `json:"group"`
	Langs      lang.Langs `json:"langs"`
}

// IsEpisodic diz se o nome indica série (temporada, episódio ou pack completo).
func (r Release) IsEpisodic() bool { return len(r.Seasons) > 0 || len(r.Episodes) > 0 || r.Complete }

var (
	reExt     = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|m4v|webm|ts|m2ts|wmv|mov)$`)
	reDots    = regexp.MustCompile(`[._]`)
	reBrack   = regexp.MustCompile(`[\[\](){}]`)
	reSE      = regexp.MustCompile(`(?i)\bS(\d{1,2}) ?E(\d{1,3})((?: ?E\d{1,3})*)(?: ?- ?(?:S\d{1,2} ?)?E?(\d{1,3}))?\b`)
	reXE      = regexp.MustCompile(`(?i)\b(\d{1,2})x(\d{2,3})\b`)
	reMoreEp  = regexp.MustCompile(`(?i)E(\d{1,3})`)
	reSRange  = regexp.MustCompile(`(?i)\bS(\d{1,2}) ?(?:-|a|to|~) ?S?(\d{1,2})\b`)
	reS       = regexp.MustCompile(`(?i)\bS(\d{1,2})\b`)
	reSeasonW = regexp.MustCompile(`(?i)\b(?:season|temporada|temp)\.? ?(\d{1,2})\b|\b(\d{1,2})(?:ª|a|º|o|st|nd|rd|th)? (?:season|temporada)\b`)
	reYear    = regexp.MustCompile(`\b(19[2-9]\d|20[0-4]\d)\b`)
	reComp    = regexp.MustCompile(`(?i)\b(?:complete|completa|completo|integral)\b`)
	reRes     = regexp.MustCompile(`(?i)\b(2160|1080|720|576|480)[pi]\b|\b(4k|uhd)\b`)
	reGroup   = regexp.MustCompile(`-([A-Za-z0-9][A-Za-z0-9_]{1,24})$`)
	reLead    = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*`)
	reQualTag = regexp.MustCompile(`(?i)\b(?:2160p|1080p|720p|576p|480p|4k|uhd|web-?dl|web-?rip|web|blu-?ray|bdrip|brrip|bdremux|remux|hdtv|dvdrip|hdrip|x26[45]|h ?26[45]|hevc|avc|av1|dual|dublado|legendado|nacional|multi|proper|repack|extended|unrated|imax|hdr10?|dv|dovi)\b`)
	reCam     = regexp.MustCompile(`\b(?:hd)?cam(?:rip)?\b|\btelesync\b|\bhdts\b|\bts ?rip\b|\btelecine\b|\b(?:pre)?dvdscr\b`)
	reDV      = regexp.MustCompile(`\b(?:dv|dovi|dolby ?vision)\b`)
	reHDR     = regexp.MustCompile(`\bhdr(?:10)?\b`)
	reSample  = regexp.MustCompile(`(?:^|[/ ._\-\[(])(sample|trailer|featurette|extras?|behind the scenes|deleted scenes)(?:[/ ._\-\])]|$)`)
)

func Parse(name string) Release {
	r := Release{Name: name, Langs: lang.FromReleaseName(name)}
	base := reExt.ReplaceAllString(strings.TrimSpace(name), "")
	if m := reGroup.FindStringSubmatch(base); m != nil && !reQualTag.MatchString(m[1]) {
		r.Group = m[1]
	}
	if m := reLead.FindStringSubmatch(base); m != nil {
		if r.Group == "" && !reQualTag.MatchString(m[1]) {
			r.Group = strings.TrimSpace(m[1])
		}
		base = base[len(m[0]):]
	}
	// Pontos e sublinhados viram espaço; a qualidade é lida nas duas formas ("H.264" e "H 264").
	s := collapse(reDots.ReplaceAllString(base, " "))
	parseQuality(&r, " "+strings.ToLower(base)+" "+strings.ToLower(s)+" ")

	cut := len(s)
	mark := func(i int) {
		if i >= 0 && i < cut {
			cut = i
		}
	}
	switch {
	case reSE.MatchString(s):
		m := reSE.FindStringSubmatchIndex(s)
		g := sub(s, m)
		mark(m[0])
		r.Seasons = []int{atoi(g[1])}
		from := atoi(g[2])
		r.Episodes = []int{from}
		for _, x := range reMoreEp.FindAllStringSubmatch(g[3], -1) {
			r.Episodes = appendUniq(r.Episodes, atoi(x[1]))
		}
		if to := atoi(g[4]); to > from && to-from < 200 {
			r.Episodes = r.Episodes[:0]
			for n := from; n <= to; n++ {
				r.Episodes = append(r.Episodes, n)
			}
		}
	case reXE.MatchString(s):
		m := reXE.FindStringSubmatchIndex(s)
		g := sub(s, m)
		mark(m[0])
		r.Seasons, r.Episodes = []int{atoi(g[1])}, []int{atoi(g[2])}
	case reSRange.MatchString(s):
		m := reSRange.FindStringSubmatchIndex(s)
		g := sub(s, m)
		mark(m[0])
		for n := atoi(g[1]); n <= atoi(g[2]) && n-atoi(g[1]) < 50; n++ {
			r.Seasons = append(r.Seasons, n)
		}
	case reSeasonW.MatchString(s):
		m := reSeasonW.FindStringSubmatchIndex(s)
		g := sub(s, m)
		mark(m[0])
		r.Seasons = []int{atoi(g[1] + g[2])}
	case reS.MatchString(s):
		m := reS.FindStringSubmatchIndex(s)
		mark(m[0])
		r.Seasons = []int{atoi(sub(s, m)[1])}
	}
	if m := reComp.FindStringIndex(s); m != nil {
		mark(m[0])
		r.Complete = len(r.Seasons) == 0
	}
	// Ano: o primeiro que não esteja no começo ("1917 2019 1080p" é o filme 1917, de 2019).
	for _, m := range reYear.FindAllStringSubmatchIndex(s, -1) {
		if m[0] == 0 {
			continue
		}
		r.Year = atoi(s[m[2]:m[3]])
		mark(m[0])
		break
	}
	if m := reQualTag.FindStringIndex(s); m != nil && m[0] > 0 {
		mark(m[0])
	}
	r.Title = strings.Trim(collapse(reBrack.ReplaceAllString(s[:cut], " ")), " -–:|,")
	return r
}

func parseQuality(r *Release, l string) {
	if m := reRes.FindStringSubmatch(l); m != nil {
		if m[1] != "" {
			r.Resolution = m[1] + "p"
		} else {
			r.Resolution = "2160p"
		}
	}
	switch {
	case containsAny(l, "hevc", "x265", "h265", "h.265", "h 265"):
		r.Codec = "hevc"
	case containsAny(l, " av1"):
		r.Codec = "av1"
	case containsAny(l, "avc", "x264", "h264", "h.264", "h 264"):
		r.Codec = "avc"
	}
	switch {
	case reCam.MatchString(l):
		r.Source = "cam"
	case containsAny(l, "remux"):
		r.Source = "remux"
	case containsAny(l, "bluray", "blu-ray", "blu ray", "bdrip", "brrip", "bd rip"):
		r.Source = "bluray"
	case containsAny(l, "web-dl", "webdl", "web dl", "webrip", "web-rip", " web ", " amzn ", " dsnp ", " hmax ", " atvp "):
		r.Source = "web"
	case containsAny(l, "hdtv", "pdtv"):
		r.Source = "hdtv"
	}
	if reDV.MatchString(l) {
		r.HDR = append(r.HDR, "DV")
	}
	if strings.Contains(l, "hdr10+") || strings.Contains(l, "hdr10plus") {
		r.HDR = append(r.HDR, "HDR10+")
	} else if reHDR.MatchString(l) {
		r.HDR = append(r.HDR, "HDR")
	}
}

// Normalize reduz um título à forma usada na comparação: minúsculas, sem acento, só letras e números.
func Normalize(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "&", " and "))
	var b strings.Builder
	space := false
	for _, r := range s {
		r = fold(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			space = false
		} else if r != '\'' && r != '’' {
			space = true
		}
	}
	return b.String()
}

var folds = map[rune]rune{
	'á': 'a', 'à': 'a', 'â': 'a', 'ã': 'a', 'ä': 'a', 'å': 'a', 'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e',
	'í': 'i', 'ì': 'i', 'î': 'i', 'ï': 'i', 'ó': 'o', 'ò': 'o', 'ô': 'o', 'õ': 'o', 'ö': 'o',
	'ú': 'u', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ç': 'c', 'ñ': 'n', 'ý': 'y',
}

// fold tira o acento das letras latinas mais comuns, para "Pokémon" casar com "Pokemon".
func fold(r rune) rune {
	if f, ok := folds[r]; ok {
		return f
	}
	return r
}

// IsVideo diz se o nome de arquivo é de vídeo.
func IsVideo(name string) bool { return reExt.MatchString(name) }

// IsSample marca amostras e extras que vêm junto com o filme.
func IsSample(name string) bool { return reSample.MatchString(strings.ToLower(name)) }

func sub(s string, idx []int) []string {
	out := make([]string, len(idx)/2)
	for i := range out {
		if idx[2*i] >= 0 {
			out[i] = s[idx[2*i]:idx[2*i+1]]
		}
	}
	return out
}

func appendUniq(a []int, n int) []int {
	for _, x := range a {
		if x == n {
			return a
		}
	}
	return append(a, n)
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
