package engine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kumo/internal/lang"
	"kumo/internal/parser"
	"kumo/internal/prowlarr"
	"kumo/internal/rules"
	"kumo/internal/store"
	"kumo/internal/torbox"
)

// queries monta as buscas no Prowlarr: pelo IMDb id (os indexadores que aceitam acertam em cheio)
// e pelo nome, para os que só fazem busca por texto.
func queries(it *store.Item, keys []store.Key) []prowlarr.Query {
	var out []prowlarr.Query
	seen := map[string]bool{}
	add := func(q, typ string, cat int) {
		if k := typ + "|" + strings.ToLower(q); !seen[k] && strings.TrimSpace(q) != "" {
			seen[k] = true
			out = append(out, prowlarr.Query{Q: q, Type: typ, Categories: []int{cat}})
		}
	}
	id := "{ImdbId:" + it.IMDbID + "}"
	titles := searchTitles(it, 3)
	if it.IsMovie() {
		add(id, "movie", prowlarr.CatMovies)
		for _, t := range titles {
			if it.Year > 0 {
				add(fmt.Sprintf("%s %d", t, it.Year), "search", prowlarr.CatMovies)
			} else {
				add(t, "search", prowlarr.CatMovies)
			}
		}
		return out
	}
	var seasons []int
	for _, k := range keys {
		if !slices.Contains(seasons, k.S) {
			seasons = append(seasons, k.S)
		}
	}
	if len(keys) > 0 && len(keys) <= 3 {
		for _, k := range keys {
			add(fmt.Sprintf("%s{Season:%d}{Episode:%d}", id, k.S, k.E), "tvsearch", prowlarr.CatTV)
			for _, t := range titles[:min(len(titles), 2)] {
				add(fmt.Sprintf("%s S%02dE%02d", t, k.S, k.E), "search", prowlarr.CatTV)
			}
		}
	}
	for _, s := range seasons {
		add(fmt.Sprintf("%s{Season:%d}", id, s), "tvsearch", prowlarr.CatTV)
		for _, t := range titles[:min(len(titles), 2)] {
			add(fmt.Sprintf("%s S%02d", t, s), "search", prowlarr.CatTV)
		}
	}
	add(id, "tvsearch", prowlarr.CatTV)
	for _, t := range titles {
		add(t, "search", prowlarr.CatTV)
	}
	return out
}

// searchTitles devolve até n nomes normalizados do item, sem repetir. Os nomes em português vêm logo
// depois do título (ver Engine.names), então entram mesmo com n pequeno.
func searchTitles(it *store.Item, n int) []string {
	var titles []string
	for _, t := range it.AllTitles() {
		if k := parser.Normalize(t); k != "" && !slices.Contains(titles, k) {
			titles = append(titles, k)
		}
	}
	return titles[:min(len(titles), n)]
}

func hashOf(r prowlarr.Release) string {
	if r.InfoHash != "" {
		return strings.ToLower(r.InfoHash)
	}
	return torbox.HashFromMagnet(r.MagnetURL)
}

// Candidates busca releases do item (e dos episódios em keys) e avalia cada um com o perfil.
func (e *Engine) Candidates(ctx context.Context, it *store.Item, keys ...store.Key) ([]rules.Candidate, error) {
	eps, err := e.st.Episodes(ctx, it.ID)
	if err != nil {
		return nil, err
	}
	profile := e.profileFor(ctx, it)
	m := rules.NewMatcher(it, eps)

	var found []prowlarr.Release
	seen := map[string]bool{}
	// Outros nomes da mesma hash (outra fonte, nome do arquivo): o idioma é deduzido de todos.
	otherNames := map[string][]string{}
	add := func(r prowlarr.Release) {
		k := hashOf(r)
		if k == "" {
			k = r.Title + "|" + strconv.FormatInt(r.Size, 10)
		}
		if !seen[k] {
			seen[k] = true
			found = append(found, r)
		} else if !slices.Contains(otherNames[k], r.Title) {
			otherNames[k] = append(otherNames[k], r.Title)
		}
	}

	// Quanto cada etapa levou, para o log: a busca interativa fica lenta e é bom saber onde.
	start := time.Now()
	var tProwlarr, tLocal time.Duration

	// 1. Torrentio, em paralelo com o Prowlarr: o que coleta os sites brasileiros.
	var tiFound, tzFound []prowlarr.Release
	var tiFiles map[string]string
	var tzLangs map[string]lang.Langs
	var onlineWG sync.WaitGroup
	onlineWG.Add(2)
	go func() {
		defer onlineWG.Done()
		if e.ti.Configured() {
			tiFound, tiFiles = e.searchTorrentio(ctx, it, eps, keys)
		}
	}()
	// StremThru Torz: banco de terceiros que também informa os idiomas das faixas.
	go func() {
		defer onlineWG.Done()
		if e.tz.Configured() {
			tzFound, tzLangs = e.searchTorz(ctx, it, eps, keys)
		}
	}()

	// 2. Prowlarr, ao vivo (seeders atualizados).
	var lastErr error
	if e.px.Configured() {
		// Indexador público lento não pode segurar a busca: o que não responder no prazo fica de fora.
		pctx, cancel := ctx, context.CancelFunc(func() {})
		if e.cfg.ProwlarrTimeout > 0 {
			pctx, cancel = context.WithTimeout(ctx, e.cfg.ProwlarrTimeout)
		}
		defer cancel()
		qs := queries(it, keys)
		results := make([][]prowlarr.Release, len(qs))
		errs := make([]error, len(qs))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for i, q := range qs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[i], errs[i] = e.px.Search(pctx, q)
			}()
		}
		wg.Wait()
		for i := range qs {
			if errs[i] != nil {
				lastErr = errs[i]
				e.log.Warn("busca no prowlarr", "query", qs[i].Q, "err", errs[i])
			}
			for _, r := range results[i] {
				add(r)
			}
		}
	}
	onlineWG.Wait()
	for _, r := range tiFound {
		add(r)
	}
	for _, r := range tzFound {
		add(r)
	}
	for h, f := range tiFiles {
		otherNames[h] = append(otherNames[h], f)
	}
	tProwlarr = time.Since(start)
	// 3. Banco local: o que já casou com este título em buscas anteriores.
	if prev, err := e.st.FoundFor(ctx, it.IMDbID); err != nil {
		e.log.Warn("releases guardados", "item", it.Title, "err", err)
	} else {
		for _, f := range prev {
			add(prowlarr.Release{Title: f.Title, Indexer: f.Indexer, Size: f.Size, Seeders: f.Seeders, InfoHash: f.Hash})
		}
	}
	// 4. Hashlists do DMM, também locais.
	if e.cfg.DMM {
		// Banco local: dá para buscar por todos os nomes, inclusive os apelidos que você adicionou.
		for _, t := range e.searchDMM(ctx, searchTitles(it, 12)) {
			add(prowlarr.Release{Title: t.Name, Indexer: SourceDMM, Size: t.Size, InfoHash: t.Hash})
		}
	}
	tLocal = time.Since(start) - tProwlarr
	if len(found) == 0 && lastErr != nil {
		return nil, lastErr
	}
	defer func() {
		e.log.Info("busca", "item", it.Title, "releases", len(found), "online", tProwlarr.Round(time.Millisecond),
			"local", tLocal.Round(time.Millisecond), "torbox", (time.Since(start) - tProwlarr - tLocal).Round(time.Millisecond))
	}()

	var hashes []string
	for _, r := range found {
		if h := hashOf(r); h != "" {
			hashes = append(hashes, h)
		}
	}
	var cached map[string]torbox.Cached
	if !e.usesQbit() {
		if cached, err = e.tb.CheckCached(ctx, hashes); err != nil {
			e.log.Warn("cache da torbox", "err", err)
		}
	}
	probes, _ := e.st.Probes(ctx, hashes)
	blocked, _ := e.st.Blocked(ctx)

	out := make([]rules.Candidate, 0, len(found))
	var matched []store.Found
	for _, r := range found {
		h := hashOf(r)
		r.InfoHash = h
		c := rules.Candidate{Release: r, Parsed: parser.Parse(r.Title)}
		c.Langs = c.Parsed.Langs
		for _, n := range otherNames[h] {
			c.Langs = lang.MergeNames(c.Langs, lang.FromReleaseName(n))
		}
		if tl, ok := tzLangs[h]; ok && h != "" {
			c.Langs = lang.Better(c.Langs, tl)
		}
		if cc, ok := cached[h]; ok && h != "" {
			c.Cached = true
			names := make([]string, len(cc.Files))
			for i, f := range cc.Files {
				names[i] = f.Name
			}
			c.Langs = lang.Better(c.Langs, lang.FromFileList(names))
		}
		if p := probes[h]; p != nil {
			c.Langs = lang.Better(c.Langs, p.Langs)
		}
		var why string
		c.Episodes, why = m.Covers(c.Parsed, r.IMDbID)
		if why != "" {
			c.Rejected = why
		} else {
			matched = append(matched, store.Found{Hash: h, Title: r.Title, Indexer: r.Indexer, Size: r.Size, Seeders: r.Seeders, Episodes: c.Episodes})
			if reason, ok := blocked[h]; ok && h != "" {
				c.Rejected = "bloqueado: " + reason
			}
		}
		rules.Evaluate(profile, &c)
		if c.Episodes == nil {
			c.Episodes = []store.Key{}
		}
		out = append(out, c)
	}
	if err := e.st.SaveFound(ctx, it.IMDbID, matched); err != nil {
		e.log.Warn("guardar releases", "item", it.Title, "err", err)
	}
	rules.Sort(out)
	return out, nil
}

// SourceDMM é o "indexador" dos releases que vieram das hashlists do DMM.
const SourceDMM = "DMM"

// SearchAll roda a busca automática em todos os itens monitorados.
func (e *Engine) SearchAll(ctx context.Context) { e.searchAll(ctx) }

func (e *Engine) searchAll(ctx context.Context) {
	if !e.hasSource() {
		return
	}
	list, err := e.st.ListItems(ctx)
	if err != nil {
		e.log.Error("listar biblioteca", "err", err)
		return
	}
	for _, it := range list {
		if !it.Monitored {
			continue
		}
		if n, err := e.AutoSearch(ctx, it); err != nil {
			e.log.Warn("busca automática", "item", it.Title, "err", err)
		} else if n > 0 {
			e.log.Info("releases enviados para a TorBox", "item", it.Title, "count", n)
		}
	}
}

// maxProbes limita quantos releases são abertos na TorBox para conferir o idioma, por item e por busca.
// Em série em exibição que exige dublado o ffprobe é obrigatório, então dá para abrir um pouco mais.
const (
	maxProbes          = 3
	maxProbesAiringDub = 6
)

// airingDub diz se a série está em exibição e o perfil dela exige áudio em português.
func airingDub(it *store.Item, p store.Profile) bool {
	return !it.IsMovie() && it.Status == "continuing" && p.Language == store.LangDub
}

// dubGate decide se o candidato pode ser baixado quando o dublado precisa ser confirmado pelo ffprobe.
// "" = pode; senão, o motivo de esperar.
func dubGate(c *rules.Candidate) string {
	switch {
	case c.Langs.AudioFrom == lang.FromProbe && c.Langs.AudioPT():
		return ""
	case c.Langs.AudioFrom == lang.FromProbe:
		return "o ffprobe não achou áudio em português"
	case !c.Cached:
		return "fora do cache da TorBox, sem como conferir com o ffprobe"
	default:
		return "áudio ainda não conferido pelo ffprobe"
	}
}

// AutoSearch baixa sozinho o que falta, respeitando o perfil. Devolve quantos releases foram enviados.
func (e *Engine) AutoSearch(ctx context.Context, it *store.Item) (int, error) {
	e.searchMu.Lock()
	defer e.searchMu.Unlock()
	profile := e.profileFor(ctx, it)
	if profile.Mode != "auto" {
		return 0, nil
	}
	eps, err := e.st.Episodes(ctx, it.ID)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	need := map[store.Key]bool{}
	for _, ep := range eps {
		if ep.Status == store.EpMissing && ep.Aired(now) {
			need[ep.Key()] = true
		}
	}
	if len(need) == 0 {
		return 0, nil
	}
	var byKey []store.Key
	for k := range need {
		byKey = append(byKey, k)
	}
	slices.SortFunc(byKey, func(a, b store.Key) int { return (a.S*10000 + a.E) - (b.S*10000 + b.E) })
	cands, err := e.Candidates(ctx, it, byKey...)
	if err != nil {
		return 0, err
	}
	grabbed, probes := 0, 0
	// Série em exibição com perfil "só dublado": episódio novo só baixa com áudio PT lido pelo ffprobe.
	strict := airingDub(it, profile)
	limit := maxProbes
	if strict {
		limit = maxProbesAiringDub
	}
	for i := range cands {
		c := &cands[i]
		if len(need) == 0 {
			break
		}
		if c.Rejected != "" && !c.LangPending {
			continue
		}
		var covered []store.Key
		for _, k := range c.Episodes {
			if need[k] {
				covered = append(covered, k)
			}
		}
		// Não baixa um pack enorme por causa de um episódio só.
		if len(covered) == 0 || (len(c.Episodes) > 1 && len(covered) < max(2, len(c.Episodes)/2)) {
			continue
		}
		// Idioma ainda não lido do arquivo: confere com o ffprobe na TorBox antes de baixar.
		unread := profile.Language != store.LangAny && c.Cached && c.Langs.AudioFrom != lang.FromProbe
		if unread && (profile.ProbeBefore || strict) && probes < limit && e.pr.Available() {
			probes++
			p, err := e.ProbeRelease(ctx, refOf(c))
			if err != nil {
				e.log.Warn("conferir idioma", "release", c.Title, "err", err)
			} else {
				c.Langs = lang.Better(c.Langs, p.Langs)
				c.Rejected, c.Reasons, c.LangPending = "", nil, false
				rules.Evaluate(profile, c)
			}
		}
		if c.Rejected != "" {
			continue
		}
		// No qBittorrent não há como ler antes: baixa e o ffprobe confere depois (modo estrito, recusa e bloqueia).
		if strict && !e.usesQbit() {
			if why := dubGate(c); why != "" {
				e.log.Info("dublado não confirmado, fica para a próxima busca", "item", it.Title, "release", c.Title, "motivo", why)
				continue
			}
		}
		if _, err := e.Grab(ctx, it, refOf(c), covered); err != nil {
			e.log.Warn("enviar para a TorBox", "release", c.Title, "err", err)
			continue
		}
		grabbed++
		for _, k := range covered {
			delete(need, k)
		}
	}
	return grabbed, nil
}

// ReleaseRef é o mínimo para baixar um release: veio do Prowlarr, de um magnet colado ou da busca interativa.
type ReleaseRef struct {
	Title       string `json:"title"`
	Indexer     string `json:"indexer"`
	InfoHash    string `json:"infoHash"`
	MagnetURL   string `json:"magnetUrl"`
	DownloadURL string `json:"downloadUrl"`
}

func refOf(c *rules.Candidate) ReleaseRef {
	return ReleaseRef{Title: c.Title, Indexer: c.Indexer, InfoHash: c.InfoHash, MagnetURL: c.MagnetURL, DownloadURL: c.DownloadURL}
}

// resolve transforma a referência em magnet ou .torrent, e descobre o hash.
func (e *Engine) resolve(ctx context.Context, ref ReleaseRef) (magnet string, torrent []byte, hash string, err error) {
	hash = strings.ToLower(ref.InfoHash)
	switch {
	case strings.HasPrefix(ref.MagnetURL, "magnet:"):
		magnet = ref.MagnetURL
	case hash != "":
		magnet = torbox.Magnet(hash, ref.Title)
	case ref.MagnetURL != "":
		magnet, torrent, err = e.px.Resolve(ctx, ref.MagnetURL)
	case ref.DownloadURL != "":
		magnet, torrent, err = e.px.Resolve(ctx, ref.DownloadURL)
	default:
		err = errors.New("release sem magnet nem link de download")
	}
	if err != nil {
		return "", nil, "", err
	}
	if hash == "" && magnet != "" {
		hash = torbox.HashFromMagnet(magnet)
	}
	if hash == "" && torrent != nil {
		hash = InfoHash(torrent)
	}
	return magnet, torrent, hash, nil
}

// ProbeRelease abre o release na TorBox (instantâneo se estiver em cache), lê as faixas do maior vídeo
// com o ffprobe pela rede e remove o torrent de novo. O resultado fica guardado pelo hash.
func (e *Engine) ProbeRelease(ctx context.Context, ref ReleaseRef) (*store.Probe, error) {
	if !e.pr.Available() {
		return nil, errors.New("ffprobe não está instalado")
	}
	if e.usesQbit() {
		return nil, errors.New("com o qBittorrent o idioma só é conferido depois do download")
	}
	e.probeMu.Lock()
	defer e.probeMu.Unlock()
	magnet, torrent, hash, err := e.resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	if ps, _ := e.st.Probes(ctx, []string{hash}); ps[hash] != nil && time.Since(ps[hash].At) < 30*24*time.Hour {
		return ps[hash], nil
	}
	var id int64
	if torrent != nil {
		id, _, err = e.tb.CreateFile(ctx, torrent, ref.Title)
	} else {
		id, _, err = e.tb.Create(ctx, magnet, ref.Title)
	}
	if err != nil {
		if t, ferr := e.tb.FindByHash(ctx, hash); ferr == nil && t != nil {
			id, err = t.ID, nil
		}
	}
	if err != nil {
		return nil, err
	}
	// Se um download deste mesmo release estiver em andamento, o torrent é dele: não apaga.
	_, busyErr := e.st.ActiveGrabByHash(ctx, hash)
	cleanup := func(t int64) {
		if busyErr != nil && t != 0 {
			if err := e.tb.Delete(context.WithoutCancel(ctx), t); err != nil {
				e.log.Warn("remover da TorBox", "torrent", t, "err", err)
			}
		}
	}
	var t *torbox.Torrent
	for try := 0; try < 15; try++ {
		if id != 0 {
			t, err = e.tb.Get(ctx, id)
		} else {
			t, err = e.tb.FindByHash(ctx, hash)
		}
		if err == nil && t != nil && (t.Ready() || t.Failed()) {
			break
		}
		sleep(ctx, 2*time.Second)
	}
	if t == nil {
		return nil, errors.New("a TorBox não aceitou o torrent")
	}
	defer cleanup(t.ID)
	if !t.Ready() {
		return nil, errors.New("não está pronto na TorBox (fora do cache?); o idioma só é conferido depois do download")
	}
	var best *torbox.File
	var names []string
	for i := range t.Files {
		f := &t.Files[i]
		names = append(names, f.Name)
		if parser.IsVideo(f.Name) && !parser.IsSample(f.Name) && (best == nil || f.Size > best.Size) {
			best = f
		}
	}
	if best == nil {
		return nil, errors.New("o torrent não tem vídeo")
	}
	link, err := e.tb.Link(ctx, t.ID, best.ID)
	if err != nil {
		return nil, err
	}
	info, err := e.pr.Run(ctx, link)
	if err != nil {
		return nil, err
	}
	langs := info.Langs()
	for _, s := range lang.FromFileList(names).Subs {
		if !slices.Contains(langs.Subs, s) {
			langs.Subs = append(langs.Subs, s)
		}
	}
	p := &store.Probe{Hash: hash, File: filepath.Base(best.Name), Info: info, Langs: langs}
	if err := e.st.SaveProbe(ctx, p); err != nil {
		return nil, err
	}
	e.log.Info("idioma conferido", "release", ref.Title, "audio", langs.Audio, "subs", langs.Subs)
	return p, nil
}

// InfoHash calcula o info hash de um arquivo .torrent (SHA-1 do dicionário "info" em bencode).
func InfoHash(torrent []byte) string {
	if len(torrent) == 0 || torrent[0] != 'd' {
		return ""
	}
	i := 1
	for i < len(torrent) && torrent[i] != 'e' {
		key, next, ok := bstring(torrent, i)
		if !ok {
			return ""
		}
		end, ok := bskip(torrent, next)
		if !ok {
			return ""
		}
		if bytes.Equal(key, []byte("info")) {
			sum := sha1.Sum(torrent[next:end])
			return hex.EncodeToString(sum[:])
		}
		i = end
	}
	return ""
}

func bstring(b []byte, i int) ([]byte, int, bool) {
	j := bytes.IndexByte(b[i:], ':')
	if j < 0 {
		return nil, 0, false
	}
	n, err := strconv.Atoi(string(b[i : i+j]))
	start := i + j + 1
	if err != nil || n < 0 || start+n > len(b) {
		return nil, 0, false
	}
	return b[start : start+n], start + n, true
}

// bskip devolve o índice logo depois do valor bencode que começa em i.
func bskip(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return 0, false
	}
	switch c := b[i]; {
	case c == 'i':
		j := bytes.IndexByte(b[i:], 'e')
		if j < 0 {
			return 0, false
		}
		return i + j + 1, true
	case c == 'l' || c == 'd':
		i++
		for i < len(b) && b[i] != 'e' {
			var ok bool
			if i, ok = bskip(b, i); !ok {
				return 0, false
			}
		}
		return i + 1, i < len(b)
	case c >= '0' && c <= '9':
		_, next, ok := bstring(b, i)
		return next, ok
	}
	return 0, false
}
