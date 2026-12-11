// Package engine junta tudo: mantém a biblioteca atualizada, procura releases, envia para a TorBox e importa os arquivos.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"kumo/internal/config"
	"kumo/internal/dmm"
	"kumo/internal/lang"
	"kumo/internal/meta"
	"kumo/internal/parser"
	"kumo/internal/probe"
	"kumo/internal/prowlarr"
	"kumo/internal/qbit"
	"kumo/internal/store"
	"kumo/internal/torbox"
	"kumo/internal/torrentio"
	"kumo/internal/torz"
)

type Engine struct {
	cfg *config.Config
	st  *store.Store
	md  meta.Provider
	ptn *meta.PTNames
	px  *prowlarr.Client
	ti  *torrentio.Client
	tz  *torz.Client
	tb  *torbox.Client
	qb  *qbit.Client // definido = qBittorrent no lugar da TorBox
	pr  *probe.Prober
	dmm *dmm.Client
	log *slog.Logger

	dmmState dmmState
	searchMu sync.Mutex
	probeMu  sync.Mutex
	inflight sync.Map // grabID -> struct{}, downloads em andamento
}

func New(cfg *config.Config, st *store.Store, log *slog.Logger) *Engine {
	var md meta.Provider = meta.NewCinemeta(cfg.CinemetaURL)
	if cfg.Metadata == "tmdb" {
		md = meta.NewTMDB(cfg.TMDBKey, cfg.TMDBLang)
	}
	var qb *qbit.Client
	if cfg.Downloader == "qbittorrent" {
		qb = qbit.New(cfg.QbitURL, cfg.QbitUser, cfg.QbitPass, cfg.QbitCategory)
	}
	return &Engine{
		cfg: cfg,
		st:  st,
		md:  md,
		ptn: meta.NewPTNames(cfg.TMDBKey, cfg.WikidataURL),
		px:  prowlarr.New(cfg.ProwlarrURL, cfg.ProwlarrKey),
		ti:  torrentio.New(cfg.TorrentioURL),
		tz:  torz.New(cfg.TorzURL),
		tb:  torbox.New(cfg.TorBoxURL, cfg.TorBoxToken),
		qb:  qb,
		pr:  probe.New(cfg.FFprobe),
		dmm: dmm.New(cfg.DMMRepo),
		log: log,
	}
}

func (e *Engine) Meta() meta.Provider { return e.md }

type Status struct {
	Metadata  string `json:"metadata"`
	Client    string `json:"client"` // TorBox ou qBittorrent
	Prowlarr  bool   `json:"prowlarr"`
	Torrentio bool   `json:"torrentio"`
	Torz      bool   `json:"torz"`
	FFprobe   bool   `json:"ffprobe"`
	Series    string `json:"series"`
	Movies    string `json:"movies"`

	DMM         bool  `json:"dmm"`         // hashlists do DMM ligadas
	DMMTorrents int   `json:"dmmTorrents"` // torrents no banco local
	DMMLists    int   `json:"dmmLists"`    // hashlists importadas
	DMMPending  int64 `json:"dmmPending"`  // hashlists que faltam nesta importação
}

func (e *Engine) Status() Status {
	s := Status{Metadata: e.md.Name(), Client: e.clientName(), Prowlarr: e.px.Configured(), Torrentio: e.ti.Configured(), Torz: e.tz.Configured(), FFprobe: e.pr.Available(), Series: e.cfg.Series, Movies: e.cfg.Movies,
		DMM: e.cfg.DMM, DMMPending: e.dmmState.pending.Load()}
	if e.cfg.DMM {
		s.DMMTorrents, s.DMMLists = e.st.DMMCount(context.Background())
	}
	return s
}

// hasSource diz se existe alguma fonte de releases (Prowlarr, Torrentio, Torz ou DMM).
func (e *Engine) hasSource() bool {
	return e.px.Configured() || e.ti.Configured() || e.tz.Configured() || e.cfg.DMM
}

// Run mantém os laços de fundo até o contexto acabar.
func (e *Engine) Run(ctx context.Context) {
	if e.cfg.DMM {
		go e.every(ctx, e.cfg.DMMInterval, 10*time.Second, e.syncDMM)
	}
	go e.every(ctx, e.cfg.PollInterval, 0, e.pollGrabs)
	go e.every(ctx, e.cfg.RefreshInterval, time.Minute, e.refreshAll)
	e.every(ctx, e.cfg.SearchInterval, 2*time.Minute, e.searchAll)
}

func (e *Engine) every(ctx context.Context, d, initial time.Duration, fn func(context.Context)) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(initial):
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		fn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---- biblioteca

var reBadPath = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

func sanitize(s string) string {
	s = strings.ReplaceAll(s, ": ", " - ")
	s = strings.Join(strings.Fields(reBadPath.ReplaceAllString(s, " ")), " ")
	return strings.TrimRight(s, ". ")
}

// displayName é "Título (Ano)", usado nos nomes de arquivo.
func displayName(title string, year int) string {
	if year > 0 {
		return sanitize(fmt.Sprintf("%s (%d)", title, year))
	}
	return sanitize(title)
}

// DefaultFolder segue o padrão do Jellyfin: "Título (Ano) [imdbid-tt123]" acerta a identificação na hora.
func DefaultFolder(title string, year int, imdb string) string {
	return displayName(title, year) + " [imdbid-" + imdb + "]"
}

func (e *Engine) root(it *store.Item) string {
	if it.IsMovie() {
		return e.cfg.Movies
	}
	return e.cfg.Series
}

func (e *Engine) dir(it *store.Item) string { return filepath.Join(e.root(it), it.Folder) }

// unknownFuture marca episódios anunciados sem data: não entram na busca até a data aparecer.
const unknownFuture = 32503680000 // ano 3000

func episodesOf(it *store.Item, t *meta.Title) map[store.Key]store.EpisodeInfo {
	out := map[store.Key]store.EpisodeInfo{}
	if it.IsMovie() {
		out[store.MovieKey] = store.EpisodeInfo{Title: it.Title, AirAt: t.Released}
		return out
	}
	for _, v := range t.Videos {
		at := v.Released
		if at == 0 && t.Status != "ended" {
			at = unknownFuture
		}
		out[store.Key{S: v.Season, E: v.Episode}] = store.EpisodeInfo{Title: v.Name, AirAt: at}
	}
	return out
}

var ErrExists = errors.New("já está na biblioteca")

func (e *Engine) AddItem(ctx context.Context, kind, id, folder string, monitored bool) (*store.Item, error) {
	if kind != store.KindMovie && kind != store.KindSeries {
		return nil, errors.New("tipo deve ser movie ou series")
	}
	t, err := e.md.Get(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	if old, err := e.st.ItemByIMDb(ctx, t.ID); err == nil {
		return old, ErrExists
	}
	if folder == "" {
		folder = DefaultFolder(t.Name, t.Year, t.ID)
	}
	it := &store.Item{Kind: kind, IMDbID: t.ID, Title: t.Name, Year: t.Year, Status: t.Status,
		Overview: t.Description, Folder: sanitize(folder), Poster: t.Poster, Background: t.Background, Monitored: monitored}
	it.Names = e.names(ctx, it, t.Names)
	if err := e.st.SaveItem(ctx, it); err != nil {
		return nil, err
	}
	if err := e.st.SyncEpisodes(ctx, it.ID, episodesOf(it, t)); err != nil {
		return nil, err
	}
	if _, err := e.ScanDisk(ctx, it); err != nil {
		e.log.Warn("falha ao ler a pasta", "item", it.Title, "err", err)
	}
	return it, nil
}

func (e *Engine) Refresh(ctx context.Context, it *store.Item) error {
	t, err := e.md.Get(ctx, it.Kind, it.IMDbID)
	if err != nil {
		return err
	}
	it.Title, it.Status, it.Overview = t.Name, t.Status, t.Description
	if t.Year > 0 {
		it.Year = t.Year
	}
	if t.Poster != "" {
		it.Poster, it.Background = t.Poster, t.Background
	}
	it.Names = e.names(ctx, it, append(t.Names, it.Names...))
	if err := e.st.SaveItem(ctx, it); err != nil {
		return err
	}
	return e.st.SyncEpisodes(ctx, it.ID, episodesOf(it, t))
}

// names monta os outros nomes do item: os em português primeiro (são os dos releases brasileiros),
// depois os dos metadados. Sem resposta das fontes, mantém os nomes que já tinha.
func (e *Engine) names(ctx context.Context, it *store.Item, others []string) []string {
	pt, err := e.ptn.Get(ctx, it.Kind, it.IMDbID)
	if err != nil {
		e.log.Warn("títulos em português", "item", it.Title, "err", err)
	}
	var out []string
	for _, n := range append(pt, others...) {
		n = strings.TrimSpace(n)
		if n != "" && !strings.EqualFold(n, it.Title) && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, n) }) {
			out = append(out, n)
		}
	}
	return out
}

func (e *Engine) refreshAll(ctx context.Context) {
	list, err := e.st.ListItems(ctx)
	if err != nil {
		e.log.Error("listar biblioteca", "err", err)
		return
	}
	for _, it := range list {
		if it.Status == "ended" && !it.IsMovie() {
			continue
		}
		if err := e.Refresh(ctx, it); err != nil {
			e.log.Warn("atualizar metadados", "item", it.Title, "err", err)
		}
		sleep(ctx, 2*time.Second)
	}
}

// ---- disco

func videosIn(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if !d.IsDir() && parser.IsVideo(d.Name()) && !parser.IsSample(path) {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}

func fileSize(path string) int64 {
	if fi, err := os.Stat(path); err == nil {
		return fi.Size()
	}
	return 0
}

// ScanDisk marca como baixado o que já existe na pasta do item.
func (e *Engine) ScanDisk(ctx context.Context, it *store.Item) (int, error) {
	files, err := videosIn(e.dir(it))
	if err != nil {
		return 0, err
	}
	eps, err := e.st.Episodes(ctx, it.ID)
	if err != nil {
		return 0, err
	}
	known := map[store.Key]store.Episode{}
	for _, ep := range eps {
		known[ep.Key()] = ep
	}
	found := 0
	if it.IsMovie() {
		if len(files) == 0 {
			return 0, nil
		}
		slices.SortFunc(files, func(a, b string) int { return int(fileSize(b) - fileSize(a)) })
		if known[store.MovieKey].File == files[0] {
			return 1, nil
		}
		return 1, e.st.SetEpisodeFile(ctx, it.ID, store.MovieKey, files[0], nil)
	}
	for _, f := range files {
		r := parser.Parse(filepath.Base(f))
		if len(r.Seasons) == 0 {
			continue
		}
		for _, n := range r.Episodes {
			k := store.Key{S: r.Seasons[0], E: n}
			ep, ok := known[k]
			if !ok {
				continue
			}
			found++
			if ep.File != f {
				if err := e.st.SetEpisodeFile(ctx, it.ID, k, f, nil); err != nil {
					return found, err
				}
			}
		}
	}
	return found, nil
}

// inFolder garante que só mexemos em coisas dentro da pasta do item na biblioteca.
func (e *Engine) inFolder(it *store.Item, path string) bool {
	if strings.TrimSpace(it.Folder) == "" {
		return false
	}
	rel, err := filepath.Rel(e.dir(it), filepath.Clean(path))
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

// DiskFile é um arquivo dentro da pasta do item.
type DiskFile struct {
	Path     string      `json:"path"`
	Name     string      `json:"name"` // relativo à pasta do item
	Size     int64       `json:"size"`
	Episodes []store.Key `json:"episodes"` // episódios que o Kumo ligou a este arquivo
	Langs    *lang.Langs `json:"langs"`
}

// Files lista tudo o que está na pasta do item no disco.
func (e *Engine) Files(ctx context.Context, it *store.Item) ([]DiskFile, error) {
	byFile := map[string][]store.Key{}
	langs := map[string]*lang.Langs{}
	if eps, err := e.st.Episodes(ctx, it.ID); err == nil {
		for _, ep := range eps {
			if ep.File != "" {
				byFile[ep.File] = append(byFile[ep.File], ep.Key())
				langs[ep.File] = ep.Langs
			}
		}
	}
	dir := e.dir(it)
	out := []DiskFile{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		out = append(out, DiskFile{Path: path, Name: rel, Size: info.Size(), Episodes: byFile[path], Langs: langs[path]})
		return nil
	})
	return out, err
}

// ProbeFile lê as faixas de um arquivo da pasta e guarda os idiomas nos episódios ligados a ele.
func (e *Engine) ProbeFile(ctx context.Context, it *store.Item, path string) (*probe.Info, error) {
	if !e.inFolder(it, path) {
		return nil, fmt.Errorf("%s está fora da pasta do item", path)
	}
	info, err := e.pr.Run(ctx, filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	if err := e.st.SetFileLangs(ctx, it.ID, filepath.Clean(path), info.Langs()); err != nil {
		return nil, err
	}
	return info, nil
}

// DeleteFile apaga um arquivo da pasta do item; os episódios ligados a ele voltam a faltar.
func (e *Engine) DeleteFile(ctx context.Context, it *store.Item, path string) error {
	if !e.inFolder(it, path) {
		return fmt.Errorf("%s está fora da pasta do item", path)
	}
	path = filepath.Clean(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	eps, err := e.st.Episodes(ctx, it.ID)
	if err != nil {
		return err
	}
	for _, ep := range eps {
		if ep.File == path {
			if err := e.st.SetEpisodeMissing(ctx, it.ID, ep.Key()); err != nil {
				return err
			}
		}
	}
	e.log.Info("arquivo apagado", "item", it.Title, "file", path)
	return nil
}

// DeleteFolder apaga a pasta inteira do item na biblioteca e marca tudo como faltando.
func (e *Engine) DeleteFolder(ctx context.Context, it *store.Item) error {
	dir := e.dir(it)
	rel, err := filepath.Rel(e.root(it), dir)
	if strings.TrimSpace(it.Folder) == "" || err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return errors.New("pasta do item inválida")
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	eps, err := e.st.Episodes(ctx, it.ID)
	if err != nil {
		return err
	}
	for _, ep := range eps {
		if ep.File != "" || ep.Status == store.EpDownloaded {
			if err := e.st.SetEpisodeMissing(ctx, it.ID, ep.Key()); err != nil {
				return err
			}
		}
	}
	e.log.Info("pasta apagada", "item", it.Title, "dir", dir)
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
