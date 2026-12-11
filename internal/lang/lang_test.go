package lang

import (
	"slices"
	"testing"
)

func TestFromReleaseName(t *testing.T) {
	cases := []struct {
		name        string
		audio, subs bool
	}{
		{"Filme.2024.1080p.WEB-DL.DUAL.5.1", true, false},
		{"Filme 2024 1080p Dublado", true, false},
		{"Filme.2024.1080p.WEB-DL.Legendado", false, true},
		{"Filme.2024.PT-BR.1080p", false, true},
		{"Filme.2024.1080p.Dual.Audio.PT-BR.ENG", true, false},
		{"Filme.2024.1080p.WEB-DL.x264", false, false},
		{"Filme 2024 Nacional 720p", true, false},
		{"Filme.2024.1080p.MULTi.SUBS", false, false},
		{"The MATRIX 1999 REMASTERED 1080P BLURAY DUAL LATINO", false, false},
		{"The.matrix.1999.1080p-dual-lat-cinecalidad.is.mp4", false, false},
		{"Filme.2024.1080p.DUAL.ITA.ENG", false, false},
		{"Filme.2024.1080p.DUAL.PT-BR.ESP", true, false},
		{"Jogos Vorazes: A Esperana: O Final 2016 1080p WEB-DL Legenda Fixa BLUDV", false, true},
	}
	for _, c := range cases {
		l := FromReleaseName(c.name)
		if l.AudioPT() != c.audio || l.SubsPT() != c.subs {
			t.Errorf("%q: áudio PT=%v legenda PT=%v, esperado %v/%v", c.name, l.AudioPT(), l.SubsPT(), c.audio, c.subs)
		}
		if l.AudioConfirmed() || l.SubsConfirmed() {
			t.Errorf("%q: nome nunca confirma idioma", c.name)
		}
	}
}

func TestMergeNames(t *testing.T) {
	torrent := FromReleaseName("Jogos Vorazes A Esperança - O Final 2016 [1080p] ACESSE COMANDO4KFILMES.COM")
	file := FromReleaseName("Jogos.Vorazes.A.Esperança.O.Final.2016.1080p.BluRay.5.1.x264.DUAL-BLUDV.COM.mkv")
	if torrent.AudioPT() || !MergeNames(torrent, file).AudioPT() {
		t.Error("o DUAL do nome do arquivo devia valer para o torrent")
	}
	probe := Langs{Audio: []string{"en"}, AudioFrom: FromProbe}
	if MergeNames(probe, file).AudioPT() {
		t.Error("nome não pode sobrescrever o ffprobe")
	}
}

func TestSubtitleFileLang(t *testing.T) {
	for name, want := range map[string]string{
		"Subs/Movie.pt-BR.srt":       "pt-BR",
		"Movie.por.srt":              "pt",
		"Subs/2_Portuguese.srt":      "pt",
		"Movie.Brazilian.forced.srt": "pt-BR",
		"Movie.eng.srt":              "en",
		"Movie.srt":                  "",
		"Movie.2020.1080p.mkv":       "",
		"Subs/Movie.ptbr.SDH.ass":    "pt-BR",
		"Spanish.srt":                "",
	} {
		got := ""
		if IsSubtitle(name) {
			got = SubtitleFileLang(name)
		}
		if got != want {
			t.Errorf("SubtitleFileLang(%q) = %q, esperado %q", name, got, want)
		}
	}
}

func TestCodeAndBetter(t *testing.T) {
	if Code("por", "Português (Brasil)") != "pt-BR" || Code("por", "") != "pt" || Code("eng", "") != "en" || Code("", "") != "und" {
		t.Error("Code não normalizou")
	}
	name := Langs{Audio: []string{"pt-BR"}, AudioFrom: FromName, Subs: []string{"pt-BR"}, SubsFrom: FromName}
	probe := Langs{Audio: []string{"en"}, AudioFrom: FromProbe, Subs: []string{"pt"}, SubsFrom: FromProbe}
	got := Better(name, probe)
	if !slices.Equal(got.Audio, []string{"en"}) || got.AudioFrom != FromProbe || got.AudioPT() {
		t.Errorf("ffprobe deveria vencer o nome: %+v", got)
	}
	if Better(probe, name).AudioFrom != FromProbe {
		t.Error("nome não pode sobrescrever ffprobe")
	}
}
