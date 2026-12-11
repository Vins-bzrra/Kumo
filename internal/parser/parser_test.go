package parser

import (
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name       string
		title      string
		year       int
		seasons    []int
		episodes   []int
		complete   bool
		res, codec string
		source     string
	}{
		{"Coyote.vs.Acme.2026.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC.DTS-HD.MA.5.1-RFX.DUAL-LACTATO.mkv", "Coyote vs Acme", 2026, nil, nil, false, "2160p", "hevc", "remux"},
		{"Coyote vs. Acme 2026 WEB-DL 1080p x264 FULLHD DUAL 5.1.mkv", "Coyote vs Acme", 2026, nil, nil, false, "1080p", "avc", "web"},
		{"1917.2019.1080p.BluRay.x264-SPARKS", "1917", 2019, nil, nil, false, "1080p", "avc", "bluray"},
		{"The.Last.of.Us.S02E03.1080p.WEB-DL.DUAL.5.1", "The Last of Us", 0, []int{2}, []int{3}, false, "1080p", "", "web"},
		{"Severance S01E01-E03 2160p ATVP WEB-DL", "Severance", 0, []int{1}, []int{1, 2, 3}, false, "2160p", "", "web"},
		{"Dark.S01E01E02.720p.NF.WEBRip", "Dark", 0, []int{1}, []int{1, 2}, false, "720p", "", "web"},
		{"Breaking Bad S03 Completa 1080p Dublado", "Breaking Bad", 0, []int{3}, nil, false, "1080p", "", ""},
		{"Breaking Bad 1ª Temporada Completa Dual Áudio 720p", "Breaking Bad", 0, []int{1}, nil, false, "720p", "", ""},
		{"Friends S01-S10 COMPLETE 1080p BluRay", "Friends", 0, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, nil, false, "1080p", "", "bluray"},
		{"The Office (US) Complete Series 720p WEB-DL", "The Office US", 0, nil, nil, true, "720p", "", "web"},
		{"Lost 2x05 HDTV XviD", "Lost", 0, []int{2}, []int{5}, false, "", "", "hdtv"},
		{"Filme Qualquer 2025 HDCAM", "Filme Qualquer", 2025, nil, nil, false, "", "", "cam"},
	}
	for _, c := range cases {
		r := Parse(c.name)
		if r.Title != c.title || r.Year != c.year || !slices.Equal(r.Seasons, c.seasons) || !slices.Equal(r.Episodes, c.episodes) ||
			r.Complete != c.complete || r.Resolution != c.res || (c.codec != "" && r.Codec != c.codec) || r.Source != c.source {
			t.Errorf("Parse(%q) = title=%q year=%d seasons=%v eps=%v complete=%v res=%q codec=%q source=%q",
				c.name, r.Title, r.Year, r.Seasons, r.Episodes, r.Complete, r.Resolution, r.Codec, r.Source)
		}
	}
}

func TestParseLangsAndGroup(t *testing.T) {
	r := Parse("Coyote.vs.Acme.2026.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC-RFX.DUAL-LACTATO.mkv")
	if r.Group != "LACTATO" {
		t.Errorf("grupo = %q", r.Group)
	}
	if !r.Langs.AudioPT() || r.Langs.AudioFrom != "nome" {
		t.Errorf("DUAL deveria indicar áudio PT provável: %+v", r.Langs)
	}
	if !slices.Contains(r.HDR, "DV") || !slices.Contains(r.HDR, "HDR") {
		t.Errorf("HDR = %v", r.HDR)
	}
}

func TestNormalize(t *testing.T) {
	if got := Normalize("Pokémon: Ação & Aventura"); got != "pokemon acao and aventura" {
		t.Errorf("Normalize = %q", got)
	}
}

func TestIsSample(t *testing.T) {
	for name, want := range map[string]bool{
		"Movie.2020/Sample/movie-sample.mkv": true,
		"movie.sample.mkv":                   true,
		"Movie.2020.1080p.mkv":               false,
		"Samplers.2020.mkv":                  false,
	} {
		if IsSample(name) != want {
			t.Errorf("IsSample(%q) = %v", name, !want)
		}
	}
}
