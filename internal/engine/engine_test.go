package engine

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kumo/internal/config"
	"kumo/internal/lang"
	"kumo/internal/rules"
	"kumo/internal/store"
	"kumo/internal/torbox"
)

const (
	hash    = "0123456789abcdef0123456789abcdef01234567"
	release = "Coyote.vs.Acme.2026.1080p.WEB-DL.DUAL.5.1"
)

// fake simula Cinemeta, Prowlarr e TorBox num servidor só.
type fake struct {
	mu      sync.Mutex
	created int
	deleted int
}

func (f *fake) handler(t *testing.T, base func() string) http.Handler {
	ok := func(w http.ResponseWriter, data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}
	files := []map[string]any{
		{"id": 1, "name": "Coyote/" + release + ".mkv", "size": 11},
		{"id": 2, "name": "Coyote/Subs/Coyote.pt-BR.srt", "size": 5},
		{"id": 3, "name": "Coyote/Sample/sample.mkv", "size": 3},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /meta/movie/tt1.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"meta":{"id":"tt1","imdb_id":"tt1","name":"Coyote vs. Acme","releaseInfo":"2026","released":"2026-01-01T00:00:00.000Z","poster":"p.jpg"}}`)
	})
	mux.HandleFunc("GET /api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" {
			http.Error(w, "sem chave", 401)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"title": release, "size": 4 << 30, "seeders": 0, "infoHash": strings.ToUpper(hash), "indexer": "BR", "imdbId": 1},
			{"title": "Coyote.vs.Acme.2026.2160p.WEB-DL", "size": 9 << 30, "seeders": 90, "infoHash": "ffff456789abcdef0123456789abcdef01234567", "indexer": "X"},
			{"title": "Outro.Filme.2026.1080p.Dublado", "size": 2 << 30, "seeders": 50, "infoHash": "eeee456789abcdef0123456789abcdef01234567"},
		})
	})
	mux.HandleFunc("GET /api/torrents/checkcached", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{hash: map[string]any{"name": release, "size": 4 << 30, "hash": hash, "files": files}})
	})
	mux.HandleFunc("POST /api/torrents/createtorrent", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.created++
		f.mu.Unlock()
		ok(w, map[string]any{"torrent_id": 7, "hash": hash})
	})
	mux.HandleFunc("GET /api/torrents/mylist", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"id": 7, "hash": hash, "name": release, "download_finished": true, "download_present": true,
			"download_state": "cached", "progress": 1, "files": files})
	})
	mux.HandleFunc("GET /api/torrents/requestdl", func(w http.ResponseWriter, r *http.Request) {
		ok(w, base()+"/file/"+r.URL.Query().Get("file_id"))
	})
	mux.HandleFunc("POST /api/torrents/controltorrent", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.deleted++
		f.mu.Unlock()
		ok(w, nil)
	})
	mux.HandleFunc("GET /file/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "2" {
			fmt.Fprint(w, "1\n00")
			return
		}
		fmt.Fprint(w, "videobytes!")
	})
	return mux
}

// fakeFFprobe cria um "ffprobe" que sempre responde com as faixas dadas.
func fakeFFprobe(t *testing.T, audioLang string) string {
	t.Helper()
	out := fmt.Sprintf(`{"streams":[{"codec_type":"video","codec_name":"h264","width":1920,"height":1080},
{"codec_type":"audio","codec_name":"eac3","channels":6,"tags":{"language":"%s"}},
{"codec_type":"audio","codec_name":"eac3","channels":6,"tags":{"language":"eng"}}],"format":{"duration":"5000"}}`, audioLang)
	p := filepath.Join(t.TempDir(), "ffprobe")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat <<'EOF'\n"+out+"\nEOF\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func setup(t *testing.T, audioLang string, profile func(*store.Profile)) (*Engine, *store.Store, *fake, string) {
	t.Helper()
	f := &fake{}
	var srv *httptest.Server
	srv = httptest.NewServer(f.handler(t, func() string { return srv.URL }))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg := &config.Config{
		Series: filepath.Join(dir, "series"), Movies: filepath.Join(dir, "filmes"), Staging: filepath.Join(dir, "staging"),
		TorBoxURL: srv.URL, TorBoxToken: "t", DeleteFromTorBox: true,
		ProwlarrURL: srv.URL, ProwlarrKey: "k", Metadata: "cinemeta", CinemetaURL: srv.URL, WikidataURL: srv.URL + "/wikidata",
		FFprobe: fakeFFprobe(t, audioLang),
	}
	st, err := store.Open(filepath.Join(dir, "kumo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := store.DefaultProfile()
	if profile != nil {
		profile(&p)
	}
	if err := st.SetDefaultProfile(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil))), st, f, dir
}

func waitGrab(t *testing.T, en *Engine, st *store.Store, id int64) *store.Grab {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		en.pollGrabs(ctx)
		g, err := st.GetGrab(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !g.Active() {
			return g
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("o download não terminou")
	return nil
}

func TestMovieEndToEnd(t *testing.T) {
	en, st, f, dir := setup(t, "por", nil)
	ctx := context.Background()
	it, err := en.AddItem(ctx, store.KindMovie, "tt1", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if it.Folder != "Coyote vs. Acme (2026) [imdbid-tt1]" {
		t.Errorf("pasta = %q", it.Folder)
	}

	cands, err := en.Candidates(ctx, it)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 || cands[0].InfoHash != hash || !cands[0].Cached || cands[0].Rejected != "" {
		t.Fatalf("o release DUAL em cache deveria ser o melhor: %+v", cands[0])
	}
	if !cands[0].Langs.SubsConfirmed() {
		t.Errorf("a legenda .pt-BR.srt do torrent deveria confirmar a legenda: %+v", cands[0].Langs)
	}
	for _, c := range cands[1:] {
		if c.Rejected == "" {
			t.Errorf("%q deveria ser recusado (sem português ou outro título)", c.Title)
		}
	}

	n, err := en.AutoSearch(ctx, it)
	if err != nil || n != 1 {
		t.Fatalf("AutoSearch = %d, %v", n, err)
	}
	probes, _ := st.Probes(ctx, []string{hash})
	if p := probes[hash]; p == nil || !p.Langs.AudioConfirmed() || !p.Langs.AudioPT() {
		t.Fatalf("o idioma deveria ter sido conferido antes de baixar: %+v", p)
	}
	grabs, _ := st.Grabs(ctx, false, 10)
	g := waitGrab(t, en, st, grabs[0].ID)
	if g.State != store.GrabDone {
		t.Fatalf("grab = %s: %s", g.State, g.Error)
	}

	video := filepath.Join(dir, "filmes", it.Folder, "Coyote vs. Acme (2026) [1080p DUB].mkv")
	if b, err := os.ReadFile(video); err != nil || string(b) != "videobytes!" {
		t.Fatalf("vídeo não importado: %v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(video, ".mkv") + ".pt-BR.srt"); err != nil {
		t.Errorf("legenda não importada: %v", err)
	}
	eps, _ := st.Episodes(ctx, it.ID)
	if eps[0].Status != store.EpDownloaded || eps[0].Langs == nil || !eps[0].Langs.AudioPT() {
		t.Errorf("episódio = %+v", eps[0])
	}
	if f.created < 2 || f.deleted < 2 {
		t.Errorf("a TorBox deveria ter recebido o torrent da conferência e o do download, e os dois removidos (%d/%d)", f.created, f.deleted)
	}

	files, err := en.Files(ctx, it)
	if err != nil || len(files) != 2 {
		t.Fatalf("Files = %v, %v", files, err)
	}
	if err := en.DeleteFile(ctx, it, "/etc/passwd"); err == nil {
		t.Error("apagar fora da pasta do item precisa falhar")
	}
	if err := en.DeleteFile(ctx, it, video); err != nil {
		t.Fatal(err)
	}
	if eps, _ := st.Episodes(ctx, it.ID); eps[0].Status != store.EpMissing {
		t.Error("apagar o arquivo devolve o filme para faltando")
	}
}

func TestStrictVerifyAfterDownload(t *testing.T) {
	// O nome diz DUAL, mas o arquivo só tem inglês e não há legenda em português no torrent.
	en, st, _, dir := setup(t, "eng", func(p *store.Profile) {
		p.Language = store.LangDub
		p.ProbeBefore = false
	})
	ctx := context.Background()
	it, err := en.AddItem(ctx, store.KindMovie, "tt1", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := en.AutoSearch(ctx, it); err != nil || n != 1 {
		t.Fatalf("AutoSearch = %d, %v", n, err)
	}
	grabs, _ := st.Grabs(ctx, false, 10)
	g := waitGrab(t, en, st, grabs[0].ID)
	if g.State != store.GrabFailed || !strings.Contains(g.Error, "sem áudio em português") {
		t.Fatalf("deveria recusar depois do download: %s %q", g.State, g.Error)
	}
	if blocked, _ := st.Blocked(ctx); blocked[hash] == "" {
		t.Error("o release recusado deveria ficar bloqueado")
	}
	if vids, _ := videosIn(filepath.Join(dir, "filmes")); len(vids) != 0 {
		t.Errorf("nada deveria ter sido importado: %v", vids)
	}
	if eps, _ := st.Episodes(ctx, it.ID); eps[0].Status != store.EpMissing {
		t.Error("o filme volta para faltando")
	}
	cands, _ := en.Candidates(ctx, it)
	for _, c := range cands {
		if c.InfoHash == hash && !strings.HasPrefix(c.Rejected, "bloqueado") {
			t.Errorf("release bloqueado deveria aparecer como bloqueado: %q", c.Rejected)
		}
	}
}

func TestAddMagnetIdentifies(t *testing.T) {
	en, _, _, _ := setup(t, "por", nil)
	ctx := context.Background()
	it, err := en.AddItem(ctx, store.KindMovie, "tt1", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := en.AddMagnet(ctx, "magnet:?xt=urn:btih:"+hash+"&dn=Outro.Filme.2026.1080p", 0); err == nil {
		t.Error("magnet de um título fora da biblioteca precisa pedir a escolha")
	}
	g, got, err := en.AddMagnet(ctx, torbox.Magnet(hash, release), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != it.ID || g.InfoHash != hash || g.Indexer != "magnet" {
		t.Errorf("grab = %+v item = %d", g, got.ID)
	}
	if _, _, err := en.AddMagnet(ctx, torbox.Magnet(hash, release), it.ID); err == nil {
		t.Error("o mesmo magnet não pode entrar duas vezes na fila")
	}
}

func TestInfoHash(t *testing.T) {
	info := "d6:lengthi11e4:name5:a.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae"
	torrent := []byte("d8:announce3:url4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	if got := InfoHash(torrent); got != hex.EncodeToString(sum[:]) {
		t.Errorf("InfoHash = %q", got)
	}
	if InfoHash([]byte("lixo")) != "" {
		t.Error("lixo não tem hash")
	}
}

func TestPlanSeries(t *testing.T) {
	it := &store.Item{Kind: store.KindSeries, Title: "Dark"}
	eps := []store.Episode{{Season: 1, Number: 1}, {Season: 1, Number: 2}, {Season: 1, Number: 3}}
	files := []torbox.File{
		{ID: 1, Name: "Dark.S01/Dark.S01E01.mkv"}, {ID: 2, Name: "Dark.S01/Dark.S01E02.mkv"},
		{ID: 3, Name: "Dark.S01/Dark.S01E03.mkv"}, {ID: 4, Name: "Dark.S01/Subs/Dark.S01E02.pt-BR.srt"},
		{ID: 5, Name: "Dark.S01/Dark.S01E01.sample.mkv"},
	}
	jobs := plan(it, eps, &store.Grab{Episodes: []store.Key{{S: 1, E: 2}, {S: 1, E: 3}}}, files)
	if len(jobs) != 2 || jobs[0].file.ID != 2 || len(jobs[0].subs) != 1 || jobs[1].file.ID != 3 {
		t.Fatalf("plan = %+v", jobs)
	}
	// Magnet colado sem episódios: baixa tudo o que a série conhece.
	if jobs := plan(it, eps, &store.Grab{}, files); len(jobs) != 3 {
		t.Errorf("plan sem episódios = %d jobs", len(jobs))
	}
}

func TestAiringDubGate(t *testing.T) {
	dub := store.DefaultProfile()
	dub.Language = store.LangDub
	airing := &store.Item{Kind: store.KindSeries, Status: "continuing"}
	if !airingDub(airing, dub) {
		t.Error("série em exibição com perfil dublado exige ffprobe")
	}
	if airingDub(&store.Item{Kind: store.KindSeries, Status: "ended"}, dub) || airingDub(&store.Item{Kind: store.KindMovie, Status: "continuing"}, dub) {
		t.Error("série encerrada e filme seguem a regra normal")
	}
	if airingDub(airing, store.DefaultProfile()) {
		t.Error("perfil dublado ou legendado segue a regra normal")
	}
	name := lang.Langs{Audio: []string{"pt-BR"}, AudioFrom: lang.FromName}
	probed := lang.Langs{Audio: []string{"pt-BR", "en"}, AudioFrom: lang.FromProbe}
	english := lang.Langs{Audio: []string{"en"}, AudioFrom: lang.FromProbe}
	for _, c := range []struct {
		cand rules.Candidate
		ok   bool
	}{
		{rules.Candidate{Cached: true, Langs: probed}, true},
		{rules.Candidate{Cached: true, Langs: name}, false},  // DUBLADO no nome não basta
		{rules.Candidate{Cached: false, Langs: name}, false}, // fora do cache não dá para conferir
		{rules.Candidate{Cached: true, Langs: english}, false},
	} {
		if got := dubGate(&c.cand) == ""; got != c.ok {
			t.Errorf("%+v: pode baixar = %v", c.cand.Langs, got)
		}
	}
}
