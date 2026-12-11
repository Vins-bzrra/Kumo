package torz

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"kumo/internal/lang"
)

const sample = `{"streams":[
{"infoHash":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","description":"💿 WEB-DL 🎞️ H264\n📦 4.1 GB 👤 7\n🎙️ 🇵🇹 🇬🇧\n💬 🇧🇷 🇬🇧\n⚙️ LatTeam 🔍 Knaben\n📄 Fallout.S02E08.1080p.WEB-DL.DUAL.5.1.mkv","behaviorHints":{"filename":"Fallout.S02E08.1080p.WEB-DL.DUAL.5.1.mkv","videoSize":4400000000}},
{"infoHash":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","description":"🌐 🔉\n📄 x.mkv","behaviorHints":{"filename":"Fallout S02E08 WEB-DL 1080p x264 DUAL 5.1.mkv"}},
{"infoHash":"nao-e-hash","behaviorHints":{"filename":"x.mkv"}}]}`

func TestEpisode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/stremio/torz/") || !strings.HasSuffix(r.URL.Path, "/stream/series/tt12637874:2:8.json") {
			t.Errorf("caminho %q", r.URL.Path)
		}
		w.Write([]byte(sample))
	}))
	defer srv.Close()
	got, err := New(srv.URL).Episode(context.Background(), "tt12637874", 2, 8)
	if err != nil || len(got) != 2 {
		t.Fatalf("%d releases, err %v", len(got), err)
	}
	r := got[0]
	if r.Hash != strings.Repeat("a", 40) || r.Seeders != 7 || r.Size != 4400000000 || r.Source != "LatTeam · Knaben" {
		t.Errorf("release: %+v", r)
	}
	if !r.Langs.AudioPT() || !r.Langs.SubsPT() || r.Langs.AudioFrom != lang.FromTorz || r.Langs.AudioConfirmed() {
		t.Errorf("idiomas: %+v", r.Langs)
	}
	if got[1].Langs.AudioFrom != "" {
		t.Errorf("sem bandeiras não diz nada do idioma: %+v", got[1].Langs)
	}
}

func TestLangsOnlyEnglish(t *testing.T) {
	l := Langs("🎙️ 🇬🇧\n💬 🇬🇧 🇸🇦")
	if l.AudioPT() || l.SubsPT() || l.AudioFrom != lang.FromTorz {
		t.Errorf("%+v", l)
	}
}

func TestLangsCompact(t *testing.T) {
	l := Langs("💬 🇬🇧 🇸🇦 🏳️ 🇨🇿 🇩🇰 🇩🇪 🇬🇷 🇲🇽 🇪🇸 🇫🇮 🇧🇷 🇵🇹 🇷🇴 🇮🇳 🇮🇳 🇹🇷")
	want := []string{"en", "de", "es", "pt-BR", "pt", "outro"}
	if !slices.Equal(l.Subs, want) {
		t.Errorf("legendas %v, esperado %v", l.Subs, want)
	}
}
