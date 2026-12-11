// Package web expõe a API JSON e a interface do Kumo.
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"kumo/internal/engine"
	"kumo/internal/meta"
	"kumo/internal/parser"
	"kumo/internal/prowlarr"
	"kumo/internal/rules"
	"kumo/internal/store"
)

//go:embed static
var static embed.FS

type Server struct {
	st       *store.Store
	en       *engine.Engine
	log      *slog.Logger
	password string
}

func New(st *store.Store, en *engine.Engine, log *slog.Logger, password string) *Server {
	return &Server{st: st, en: en, log: log, password: password}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	files := http.FileServerFS(sub)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// O HTML vem embutido no binário: sem isso o navegador segue mostrando a versão antiga depois de um deploy.
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})

	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/meta/search", s.metaSearch)
	mux.HandleFunc("GET /api/items", s.listItems)
	mux.HandleFunc("POST /api/items", s.addItem)
	mux.HandleFunc("GET /api/items/{id}", s.getItem)
	mux.HandleFunc("PUT /api/items/{id}", s.updateItem)
	mux.HandleFunc("DELETE /api/items/{id}", s.deleteItem)
	mux.HandleFunc("POST /api/items/{id}/refresh", s.refreshItem)
	mux.HandleFunc("POST /api/items/{id}/rescan", s.rescanItem)
	mux.HandleFunc("POST /api/items/{id}/autosearch", s.autoSearch)
	mux.HandleFunc("GET /api/items/{id}/releases", s.releases)
	mux.HandleFunc("POST /api/items/{id}/grab", s.grab)
	mux.HandleFunc("POST /api/items/{id}/episodes/{s}/{e}/missing", s.episodeMissing)
	mux.HandleFunc("GET /api/items/{id}/files", s.itemFiles)
	mux.HandleFunc("DELETE /api/items/{id}/files", s.deleteItemFiles)
	mux.HandleFunc("POST /api/items/{id}/files/probe", s.probeFile)
	mux.HandleFunc("POST /api/probe", s.probeRelease)
	mux.HandleFunc("POST /api/magnet", s.magnet)
	mux.HandleFunc("POST /api/search", s.searchAll)
	mux.HandleFunc("GET /api/queue", s.queue)
	mux.HandleFunc("DELETE /api/queue/{id}", s.removeGrab)
	mux.HandleFunc("POST /api/queue/{id}/retry", s.retryGrab)
	mux.HandleFunc("GET /api/profile", s.getProfile)
	mux.HandleFunc("PUT /api/profile", s.putProfile)
	mux.HandleFunc("POST /api/profile/test", s.testProfile)
	return s.auth(mux)
}

func (s *Server) auth(next http.Handler) http.Handler {
	if s.password == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pass, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(pass), []byte(s.password)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="kumo"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	if errors.Is(err, store.ErrNotFound) {
		code = http.StatusNotFound
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func badRequest(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
}

func pathID(r *http.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return n
}

func (s *Server) item(w http.ResponseWriter, r *http.Request) (*store.Item, bool) {
	it, err := s.st.GetItem(r.Context(), pathID(r, "id"))
	if err != nil {
		writeErr(w, err)
		return nil, false
	}
	return it, true
}

// ---- handlers

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.en.Status())
}

func (s *Server) metaSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		badRequest(w, "informe q")
		return
	}
	res, err := s.en.Meta().Search(r.Context(), r.URL.Query().Get("kind"), q)
	if err != nil {
		writeErr(w, err)
		return
	}
	if res == nil {
		res = []meta.Title{}
	}
	writeJSON(w, 200, res)
}

type itemView struct {
	*store.Item
	Stats store.Stats `json:"stats"`
}

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListItems(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	stats, err := s.st.Stats(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]itemView, 0, len(list))
	for _, it := range list {
		out = append(out, itemView{it, stats[it.ID]})
	}
	writeJSON(w, 200, out)
}

func (s *Server) addItem(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind      string `json:"kind"`
		ID        string `json:"id"`
		Folder    string `json:"folder"`
		Monitored *bool  `json:"monitored"`
		Search    bool   `json:"search"`
		Language  string `json:"language"` // "" = perfil padrão; senão a série ganha um perfil próprio com esse idioma
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ID == "" {
		badRequest(w, "informe kind e id")
		return
	}
	if in.Language != "" && in.Language != store.LangDub && in.Language != store.LangDubOrSub && in.Language != store.LangAny {
		badRequest(w, "idioma inválido")
		return
	}
	monitored := in.Monitored == nil || *in.Monitored
	it, err := s.en.AddItem(r.Context(), in.Kind, in.ID, in.Folder, monitored)
	if errors.Is(err, engine.ErrExists) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "id": it.ID})
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if in.Language != "" {
		p := s.st.DefaultProfile(r.Context())
		if p.Language != in.Language {
			p.Language = in.Language
			it.Profile = &p
			if err := s.st.SaveItem(r.Context(), it); err != nil {
				writeErr(w, err)
				return
			}
		}
	}
	if monitored && in.Search {
		go s.searchInBackground(it)
	}
	writeJSON(w, 201, it)
}

func (s *Server) searchInBackground(it *store.Item) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if _, err := s.en.AutoSearch(ctx, it); err != nil {
		s.log.Warn("busca automática", "item", it.Title, "err", err)
	}
}

func (s *Server) searchAll(w http.ResponseWriter, r *http.Request) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		s.en.SearchAll(ctx)
	}()
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	eps, err := s.st.Episodes(r.Context(), it.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if eps == nil {
		eps = []store.Episode{}
	}
	writeJSON(w, 200, map[string]any{
		"item":           it,
		"episodes":       eps,
		"profile":        s.st.ProfileFor(r.Context(), it),
		"defaultProfile": it.Profile == nil,
	})
}

func (s *Server) updateItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	var in struct {
		Aliases      []string       `json:"aliases"`
		Folder       *string        `json:"folder"`
		Monitored    *bool          `json:"monitored"`
		Profile      *store.Profile `json:"profile"`
		ClearProfile bool           `json:"clearProfile"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		badRequest(w, err.Error())
		return
	}
	if in.Aliases != nil {
		it.Aliases = slices.DeleteFunc(in.Aliases, func(a string) bool { return a == "" })
	}
	if in.Folder != nil && *in.Folder != "" {
		it.Folder = *in.Folder
	}
	if in.Monitored != nil {
		it.Monitored = *in.Monitored
	}
	if in.Profile != nil {
		if msg := validProfile(*in.Profile); msg != "" {
			badRequest(w, msg)
			return
		}
		it.Profile = in.Profile
	}
	if in.ClearProfile {
		it.Profile = nil
	}
	if err := s.st.SaveItem(r.Context(), it); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteItem(r.Context(), pathID(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) refreshItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	if err := s.en.Refresh(r.Context(), it); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) rescanItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	n, err := s.en.ScanDisk(r.Context(), it)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]int{"found": n})
}

func (s *Server) autoSearch(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	n, err := s.en.AutoSearch(r.Context(), it)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]int{"grabbed": n})
}

// releases é a busca interativa: mostra tudo o que foi achado, inclusive o que foi recusado e por quê.
// ?season=N limita à temporada; ?season=N&episode=M, ao episódio (packs que o cobrem entram).
func (s *Server) releases(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	season, _ := strconv.Atoi(r.URL.Query().Get("season"))
	ep, _ := strconv.Atoi(r.URL.Query().Get("episode"))
	var keys []store.Key
	if season > 0 && ep > 0 {
		keys = []store.Key{{S: season, E: ep}}
	} else if season > 0 {
		eps, _ := s.st.Episodes(r.Context(), it.ID)
		for _, e := range eps {
			if e.Season == season {
				keys = append(keys, e.Key())
			}
		}
	}
	cands, err := s.en.Candidates(r.Context(), it, keys...)
	if err != nil {
		writeErr(w, err)
		return
	}
	if season > 0 {
		cands = slices.DeleteFunc(cands, func(c rules.Candidate) bool {
			return !slices.ContainsFunc(c.Episodes, func(k store.Key) bool { return k.S == season && (ep == 0 || k.E == ep) })
		})
	}
	if cands == nil {
		cands = []rules.Candidate{}
	}
	writeJSON(w, 200, cands)
}

type grabIn struct {
	engine.ReleaseRef
	Episodes []store.Key `json:"episodes"`
	Force    bool        `json:"force"` // baixa mesmo que o ffprobe tenha recusado o idioma
}

func (s *Server) grab(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	var in grabIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Title == "" {
		badRequest(w, "informe o release")
		return
	}
	if len(in.Episodes) == 0 && !it.IsMovie() {
		eps, _ := s.st.Episodes(r.Context(), it.ID)
		in.Episodes, _ = rules.NewMatcher(it, eps).Covers(parser.Parse(in.Title), 0)
		if len(in.Episodes) == 0 {
			badRequest(w, "o release não cobre nenhum episódio da série")
			return
		}
	}
	if !in.Force {
		var le engine.LangError
		if err := s.en.CheckBeforeGrab(r.Context(), it, in.ReleaseRef); errors.As(err, &le) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "langCheck": true, "langs": le.Langs})
			return
		}
	}
	g, err := s.en.Grab(r.Context(), it, in.ReleaseRef, in.Episodes)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, g)
}

// probeRelease confere o idioma de um release com o ffprobe, abrindo-o na TorBox.
func (s *Server) probeRelease(w http.ResponseWriter, r *http.Request) {
	var in engine.ReleaseRef
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		badRequest(w, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	p, err := s.en.ProbeRelease(ctx, in)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) magnet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Magnet string `json:"magnet"`
		ItemID int64  `json:"itemId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Magnet == "" {
		badRequest(w, "cole o link magnet")
		return
	}
	g, it, err := s.en.AddMagnet(r.Context(), in.Magnet, in.ItemID)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"grab": g, "item": it})
}

func (s *Server) episodeMissing(w http.ResponseWriter, r *http.Request) {
	k := store.Key{S: int(pathID(r, "s")), E: int(pathID(r, "e"))}
	if err := s.st.SetEpisodeMissing(r.Context(), pathID(r, "id"), k); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) itemFiles(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	files, err := s.en.Files(r.Context(), it)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, files)
}

// deleteItemFiles apaga um arquivo (?path=) ou, sem path, a pasta inteira do item.
func (s *Server) deleteItemFiles(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	var err error
	if p := r.URL.Query().Get("path"); p != "" {
		err = s.en.DeleteFile(r.Context(), it, p)
	} else {
		err = s.en.DeleteFolder(r.Context(), it)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) probeFile(w http.ResponseWriter, r *http.Request) {
	it, ok := s.item(w, r)
	if !ok {
		return
	}
	info, err := s.en.ProbeFile(r.Context(), it, r.URL.Query().Get("path"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (s *Server) queue(w http.ResponseWriter, r *http.Request) {
	grabs, err := s.st.Grabs(r.Context(), r.URL.Query().Get("active") == "1", 100)
	if err != nil {
		writeErr(w, err)
		return
	}
	if grabs == nil {
		grabs = []*store.Grab{}
	}
	writeJSON(w, 200, grabs)
}

func (s *Server) removeGrab(w http.ResponseWriter, r *http.Request) {
	if err := s.en.Remove(r.Context(), pathID(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) retryGrab(w http.ResponseWriter, r *http.Request) {
	if err := s.en.Retry(r.Context(), pathID(r, "id")); err != nil {
		badRequest(w, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.st.DefaultProfile(r.Context()))
}

func validProfile(p store.Profile) string {
	switch {
	case p.Mode != "auto" && p.Mode != "manual":
		return "mode deve ser auto ou manual"
	case !slices.Contains([]string{store.LangDub, store.LangDubOrSub, store.LangAny}, p.Language):
		return "language deve ser dub, dubOrSub ou any"
	case !slices.Contains([]string{"strict", "warn", "off"}, p.VerifyAfter):
		return "verifyAfter deve ser strict, warn ou off"
	}
	return ""
}

func (s *Server) putProfile(w http.ResponseWriter, r *http.Request) {
	var p store.Profile
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		badRequest(w, err.Error())
		return
	}
	if msg := validProfile(p); msg != "" {
		badRequest(w, msg)
		return
	}
	if err := s.st.SetDefaultProfile(r.Context(), p); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, p)
}

// testProfile avalia um nome de release com o perfil enviado, sem salvar nada: é a prévia da página Perfil.
func (s *Server) testProfile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title   string        `json:"title"`
		SizeGB  float64       `json:"sizeGB"`
		Seeders int           `json:"seeders"`
		Cached  bool          `json:"cached"`
		Profile store.Profile `json:"profile"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		badRequest(w, err.Error())
		return
	}
	c := rules.Candidate{
		Release: prowlarr.Release{Title: in.Title, Size: int64(in.SizeGB * (1 << 30)), Seeders: in.Seeders},
		Parsed:  parser.Parse(in.Title),
		Cached:  in.Cached,
	}
	c.Langs = c.Parsed.Langs
	c.Episodes = make([]store.Key, max(len(c.Parsed.Episodes), 1))
	rules.Evaluate(in.Profile, &c)
	writeJSON(w, 200, c)
}
