package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"kumo/internal/qbit"
	"kumo/internal/store"
)

// fakeQbit imita a API do qBittorrent: o torrent já aparece completo em /data (mapeado para local).
type fakeQbit struct {
	added, deleted int
}

func (q *fakeQbit) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/auth/login", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "Ok.") })
	mux.HandleFunc("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("category") != "kumo" {
			t.Errorf("add sem categoria: %v", err)
		}
		q.added++
		fmt.Fprint(w, "Ok.")
	})
	mux.HandleFunc("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		if q.added == 0 {
			fmt.Fprint(w, "[]")
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"hash": hash, "name": release, "state": "uploading", "progress": 1, "save_path": "/data/"}})
	})
	mux.HandleFunc("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"index": 0, "name": "Coyote/" + release + ".mkv", "size": 11},
			{"index": 1, "name": "Coyote/Subs/Coyote.pt-BR.srt", "size": 5},
		})
	})
	mux.HandleFunc("/api/v2/torrents/delete", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("deleteFiles") != "true" {
			t.Error("delete deveria apagar os arquivos")
		}
		q.deleted++
	})
	return mux
}

func setupQbit(t *testing.T, audioLang string, profile func(*store.Profile)) (*Engine, *store.Store, *fakeQbit, string) {
	en, st, _, dir := setup(t, audioLang, func(p *store.Profile) {
		p.MinSeeders = 0
		if profile != nil {
			profile(p)
		}
	})
	q := &fakeQbit{}
	srv := httptest.NewServer(q.handler(t))
	t.Cleanup(srv.Close)
	data := filepath.Join(dir, "qbit")
	for name, body := range map[string]string{"Coyote/" + release + ".mkv": "videobytes!", "Coyote/Subs/Coyote.pt-BR.srt": "subs!"} {
		p := filepath.Join(data, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	en.cfg.Downloader, en.cfg.QbitPathMap, en.cfg.QbitDelete = "qbittorrent", "/data="+data, true
	en.qb = qbit.New(srv.URL, "admin", "x", "kumo")
	return en, st, q, dir
}

func TestQbitMovieEndToEnd(t *testing.T) {
	en, st, q, dir := setupQbit(t, "por", nil)
	ctx := context.Background()
	it, err := en.AddItem(ctx, store.KindMovie, "tt1", "", true)
	if err != nil {
		t.Fatal(err)
	}
	cands, err := en.Candidates(ctx, it)
	if err != nil {
		t.Fatal(err)
	}
	if cands[0].InfoHash != hash || cands[0].Cached {
		t.Fatalf("sem TorBox nada fica em cache: %+v", cands[0])
	}
	if n, err := en.AutoSearch(ctx, it); err != nil || n != 1 {
		t.Fatalf("AutoSearch = %d, %v", n, err)
	}
	if ps, _ := st.Probes(ctx, []string{hash}); ps[hash] != nil {
		t.Error("com o qBittorrent não há ffprobe antes de baixar")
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
	if _, err := os.Stat(filepath.Join(dir, "filmes", it.Folder, "Coyote vs. Acme (2026) [1080p DUB].pt-BR.srt")); err != nil {
		t.Errorf("legenda não importada: %v", err)
	}
	if q.added != 1 || q.deleted != 1 {
		t.Errorf("added=%d deleted=%d", q.added, q.deleted)
	}
}

func TestQbitRejectsWrongLanguageAfterDownload(t *testing.T) {
	en, st, q, _ := setupQbit(t, "eng", func(p *store.Profile) {
		p.Language, p.VerifyAfter = store.LangDub, "strict"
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
	if g.State != store.GrabFailed {
		t.Fatalf("deveria recusar o áudio em inglês: %s", g.State)
	}
	if blocked, _ := st.Blocked(ctx); blocked[hash] == "" {
		t.Error("o release recusado deveria ficar bloqueado")
	}
	if q.deleted != 1 {
		t.Errorf("o torrent recusado deveria sair do qBittorrent (deleted=%d)", q.deleted)
	}
}
