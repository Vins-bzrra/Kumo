// Package lang descreve os idiomas de áudio e legenda de um release e de onde veio cada informação.
package lang

import (
	"regexp"
	"slices"
	"strings"
)

// Origem da informação, da mais confiável para a menos confiável.
const (
	FromProbe = "ffprobe"  // faixas lidas do próprio arquivo
	FromFiles = "arquivos" // arquivos de legenda dentro do torrent (.srt com "pt-BR" no nome)
	FromTorz  = "torz"     // faixas informadas pelo StremThru Torz (lidas por terceiros, não pelo Kumo)
	FromName  = "nome"     // dedução pelo nome do release (DUBLADO, DUAL, LEGENDADO...)
)

type Langs struct {
	Audio     []string `json:"audio"`
	Subs      []string `json:"subs"`
	AudioFrom string   `json:"audioFrom"` // "" = nada se sabe sobre o áudio
	SubsFrom  string   `json:"subsFrom"`
}

func IsPT(code string) bool { return code == "pt" || strings.HasPrefix(code, "pt-") }

func (l Langs) AudioPT() bool { return slices.ContainsFunc(l.Audio, IsPT) }
func (l Langs) SubsPT() bool  { return slices.ContainsFunc(l.Subs, IsPT) }

// AudioConfirmed diz se o áudio foi lido do arquivo, e não deduzido.
func (l Langs) AudioConfirmed() bool { return l.AudioFrom == FromProbe }

// SubsConfirmed: legenda lida do arquivo ou vista como arquivo .srt no torrent.
func (l Langs) SubsConfirmed() bool { return l.SubsFrom == FromProbe || l.SubsFrom == FromFiles }

// Better junta duas leituras, ficando com a origem mais confiável de cada lado.
func Better(a, b Langs) Langs {
	rank := map[string]int{"": 0, FromName: 1, FromTorz: 2, FromFiles: 3, FromProbe: 4}
	out := a
	if rank[b.AudioFrom] > rank[a.AudioFrom] {
		out.Audio, out.AudioFrom = b.Audio, b.AudioFrom
	}
	if rank[b.SubsFrom] > rank[a.SubsFrom] {
		out.Subs, out.SubsFrom = b.Subs, b.SubsFrom
	}
	return out
}

// MergeNames junta o que foi deduzido de outro nome do mesmo torrent (o arquivo, ou o nome em outra fonte):
// um nome que não diz nada não apaga o português que o outro nome diz. Só mexe no que veio do nome.
func MergeNames(a, b Langs) Langs {
	out := a
	if !a.AudioPT() && b.AudioPT() && (a.AudioFrom == "" || a.AudioFrom == FromName) {
		out.Audio, out.AudioFrom = b.Audio, b.AudioFrom
	}
	if !a.SubsPT() && b.SubsPT() && (a.SubsFrom == "" || a.SubsFrom == FromName) {
		out.Subs, out.SubsFrom = b.Subs, b.SubsFrom
	}
	return out
}

var iso3 = map[string]string{
	"por": "pt", "pob": "pt-BR", "eng": "en", "spa": "es", "jpn": "ja", "fre": "fr", "fra": "fr",
	"ger": "de", "deu": "de", "ita": "it", "kor": "ko", "chi": "zh", "zho": "zh", "rus": "ru",
	"dan": "da", "fin": "fi", "nor": "no", "nob": "no", "swe": "sv", "dut": "nl", "nld": "nl", "pol": "pl",
}

// Code normaliza o idioma de uma faixa (tag "language" e título da faixa) para "pt-BR", "pt", "en"...
func Code(tag, title string) string {
	t := strings.ToLower(strings.TrimSpace(tag))
	if c, ok := iso3[t]; ok {
		t = c
	}
	switch t {
	case "pt-br", "pt_br":
		return "pt-BR"
	case "", "und":
		t = "und"
	}
	if t == "pt" {
		lt := " " + strings.ToLower(title) + " "
		if strings.Contains(lt, "bra") || strings.Contains(lt, "pt-br") || strings.Contains(lt, " br ") || strings.Contains(lt, "ptbr") {
			return "pt-BR"
		}
	}
	return t
}

var (
	reSep  = regexp.MustCompile(`[._\[\](){}+]+`)
	reDub  = regexp.MustCompile(`\bdublad[oa]s?\b|\bnacional\b|\b(?:pt ?-?br|ptbr|portugues[e]?|por) ?(?:dub|audio|áudio)\b|\b(?:audio|áudio) ?(?:pt|portugu[eê]s)\b`)
	reDual = regexp.MustCompile(`\bdual(?:[ -]?(?:audio|áudio))?\b|\btri ?(?:audio|áudio)\b`)
	// Outro idioma nomeado junto do DUAL (comum nos releases latinos, italianos, indianos...): aí o DUAL não é português.
	reDualOther = regexp.MustCompile(`\b(?:lat|latino|latam|castellano|cast|esp|español|espanol|spanish|spa|ita|italian|french|fre|vff|truefrench|hindi|hin|tamil|telugu|rus|russian|ukr)\b`)
	reLeg       = regexp.MustCompile(`\blegendad[oa]s?\b|\bleg\b|\blegendas? (?:fixas?|embutidas?|pt ?-?br)\b|\bsubs? ?(?:pt ?-?br|ptbr|portugu[eê]se?)\b|\b(?:pt ?-?br|ptbr|portugu[eê]se?) ?subs?\b`)
	rePT        = regexp.MustCompile(`\b(?:pt ?-?br|ptbr|brazilian|portugu[eê]se?|por)\b`)
	reEnglish   = regexp.MustCompile(`\b(?:eng|english|ingl[eê]s)\b`)
	reSubFile   = regexp.MustCompile(`(?i)\.(srt|ass|ssa|vtt|sub)$`)
	rePTSubFile = regexp.MustCompile(`(?i)(?:^|[^a-z])(pt[-_. ]?br|ptbr|pob|brazil\w*|portugu[eê]se?|por|pt)(?:[^a-z]|$)`)
	reENSubFile = regexp.MustCompile(`(?i)(?:^|[^a-z])(en|eng|english)(?:[^a-z]|$)`)
)

// FromReleaseName deduz os idiomas pelo nome do release. É heurística: "DUAL" quase sempre é português + original
// em releases brasileiros, mas nada garante; um "PT-BR" solto é tratado como legenda, que é o caso mais seguro.
func FromReleaseName(name string) Langs {
	s := " " + strings.ToLower(reSep.ReplaceAllString(name, " ")) + " "
	var l Langs
	switch {
	case reDub.MatchString(s):
		l.Audio = []string{"pt-BR"}
	case reDual.MatchString(s) && (!reDualOther.MatchString(s) || rePT.MatchString(s)):
		l.Audio = []string{"pt-BR", "orig"}
	}
	if reLeg.MatchString(s) || (l.Audio == nil && rePT.MatchString(s)) {
		l.Subs = []string{"pt-BR"}
	}
	if l.Audio != nil && reEnglish.MatchString(s) && !slices.Contains(l.Audio, "en") {
		l.Audio = append(l.Audio, "en")
	}
	if l.Audio != nil {
		l.AudioFrom = FromName
	}
	if l.Subs != nil {
		l.SubsFrom = FromName
	}
	return l
}

// IsSubtitle diz se o arquivo é de legenda.
func IsSubtitle(name string) bool { return reSubFile.MatchString(name) }

// SubtitleFileLang tenta tirar o idioma do nome de um arquivo de legenda; "" se não der.
func SubtitleFileLang(name string) string {
	base := reSubFile.ReplaceAllString(name, "")
	if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
		base = base[i+1:]
	}
	if m := rePTSubFile.FindStringSubmatch(base); m != nil {
		v := strings.ToLower(m[1])
		if v == "pt" || v == "por" || strings.HasPrefix(v, "portug") {
			return "pt"
		}
		return "pt-BR"
	}
	if reENSubFile.MatchString(base) {
		return "en"
	}
	return ""
}

// FromFileList olha os arquivos do torrent: legendas em português ali são uma informação firme.
func FromFileList(names []string) Langs {
	var l Langs
	for _, n := range names {
		if !IsSubtitle(n) {
			continue
		}
		if c := SubtitleFileLang(n); c != "" && !slices.Contains(l.Subs, c) {
			l.Subs = append(l.Subs, c)
		}
	}
	if l.Subs != nil {
		l.SubsFrom = FromFiles
	}
	return l
}
