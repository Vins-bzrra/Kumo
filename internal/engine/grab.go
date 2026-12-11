package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kumo/internal/lang"
	"kumo/internal/parser"
	"kumo/internal/rules"
	"kumo/internal/store"
	"kumo/internal/torbox"
)

// Grab envia o release para a TorBox (ou o qBittorrent) e marca os episódios como baixando.
// keys vazio = tudo o que os arquivos do torrent cobrirem (magnet colado sem episódio no nome).
func (e *Engine) Grab(ctx context.Context, it *store.Item, ref ReleaseRef, keys []store.Key) (*store.Grab, error) {
	magnet, torrent, hash, err := e.resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	if existing, err := e.st.ActiveGrabByHash(ctx, hash); err == nil {
		return existing, fmt.Errorf("release já está na fila (#%d)", existing.ID)
	}
	if it.IsMovie() {
		keys = []store.Key{store.MovieKey}
	}
	title := ref.Title
	if title == "" {
		title = hash
	}
	g := &store.Grab{
		ItemID:   it.ID,
		Episodes: keys,
		Title:    title,
		Indexer:  ref.Indexer,
		Magnet:   magnet,
		Torrent:  torrent,
		InfoHash: hash,
		State:    store.GrabSubmitted,
	}
	if err := e.st.CreateGrab(ctx, g); err != nil {
		return nil, err
	}
	if err := e.st.MarkGrabbed(ctx, it.ID, keys, g.ID); err != nil {
		return nil, err
	}
	e.log.Info("grab", "item", it.Title, "release", title, "episodes", keys)
	e.submit(ctx, g)
	return g, nil
}

// LangError diz que o ffprobe leu o release antes de baixar e o idioma não atende o perfil.
type LangError struct {
	Why   string
	Langs lang.Langs
}

func (e LangError) Error() string { return "conferido pelo ffprobe antes de baixar: " + e.Why }

// CheckBeforeGrab confere o idioma do release com o ffprobe na TorBox antes de baixar, como a busca automática faz.
// Fora do cache não há o que ler: segue com a dedução pelo nome (provável) e a conferência depois do download.
func (e *Engine) CheckBeforeGrab(ctx context.Context, it *store.Item, ref ReleaseRef) error {
	profile := e.profileFor(ctx, it)
	if profile.Language == store.LangAny || !profile.ProbeBefore || !e.pr.Available() {
		return nil
	}
	p, err := e.ProbeRelease(ctx, ref)
	if err != nil {
		e.log.Info("idioma não conferido antes de baixar", "release", ref.Title, "err", err)
		return nil
	}
	check := profile
	check.ConfirmedOnly = false
	if why := rules.LangCheck(check, p.Langs); why != "" {
		return LangError{Why: why, Langs: p.Langs}
	}
	return nil
}

// AddMagnet baixa um magnet colado à mão. Sem itemID, tenta descobrir o título pelo nome do magnet.
func (e *Engine) AddMagnet(ctx context.Context, magnet string, itemID int64) (*store.Grab, *store.Item, error) {
	magnet = strings.TrimSpace(magnet)
	hash := torbox.HashFromMagnet(magnet)
	if !strings.HasPrefix(magnet, "magnet:") || hash == "" {
		return nil, nil, errors.New("link magnet inválido")
	}
	name := torbox.NameFromMagnet(magnet)
	r := parser.Parse(name)
	var it *store.Item
	var keys []store.Key
	if itemID != 0 {
		var err error
		if it, err = e.st.GetItem(ctx, itemID); err != nil {
			return nil, nil, err
		}
		eps, _ := e.st.Episodes(ctx, it.ID)
		keys, _ = rules.NewMatcher(it, eps).Covers(withTitle(r, it.Title), 0)
	} else {
		if name == "" {
			return nil, nil, errors.New("o magnet não tem nome (dn); escolha o título na lista")
		}
		list, err := e.st.ListItems(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, cand := range list {
			eps, _ := e.st.Episodes(ctx, cand.ID)
			if k, why := rules.NewMatcher(cand, eps).Covers(r, 0); why == "" {
				it, keys = cand, k
				break
			}
		}
		if it == nil {
			return nil, nil, fmt.Errorf("não identifiquei de qual título é \"%s\"; escolha na lista", name)
		}
	}
	g, err := e.Grab(ctx, it, ReleaseRef{Title: name, MagnetURL: magnet, Indexer: "magnet"}, keys)
	return g, it, err
}

// withTitle troca o título lido do nome pelo do item: o usuário já disse de qual título é o magnet.
func withTitle(r parser.Release, title string) parser.Release {
	r.Title = title
	r.Year = 0
	return r
}

func (e *Engine) submit(ctx context.Context, g *store.Grab) {
	id, hash, err := e.addRemote(ctx, g.Magnet, g.Torrent, g.Title)
	if err != nil {
		g.Error = err.Error()
		if time.Since(g.Created) > time.Hour {
			e.fail(ctx, g, e.clientName()+" recusou o torrent: "+err.Error())
			return
		}
		_ = e.st.UpdateGrab(ctx, g)
		return
	}
	g.TorBoxID, g.State, g.Error = id, store.GrabRemote, ""
	if hash != "" {
		g.InfoHash = hash
	}
	_ = e.st.UpdateGrab(ctx, g)
}

func (e *Engine) fail(ctx context.Context, g *store.Grab, msg string) {
	e.log.Warn("grab falhou", "grab", g.ID, "release", g.Title, "err", msg)
	g.State, g.Error = store.GrabFailed, msg
	_ = e.st.UpdateGrab(ctx, g)
	_ = e.st.ReleaseGrab(ctx, g.ID)
}

func (e *Engine) pollGrabs(ctx context.Context) {
	grabs, err := e.st.Grabs(ctx, true, 200)
	if err != nil {
		e.log.Error("listar grabs", "err", err)
		return
	}
	for _, g := range grabs {
		if _, busy := e.inflight.Load(g.ID); busy {
			continue
		}
		switch g.State {
		case store.GrabSubmitted:
			e.submit(ctx, g)
		case store.GrabRemote, store.GrabDownloading:
			e.checkRemote(ctx, g)
		}
	}
}

func (e *Engine) checkRemote(ctx context.Context, g *store.Grab) {
	t, err := e.remote(ctx, g)
	if err != nil {
		g.Error = err.Error()
		_ = e.st.UpdateGrab(ctx, g)
		return
	}
	g.TorBoxID, g.Error = t.id, ""
	switch {
	case t.failed:
		e.fail(ctx, g, e.clientName()+": "+t.state)
	case t.ready:
		g.State, g.Progress = store.GrabDownloading, 0
		_ = e.st.UpdateGrab(ctx, g)
		e.inflight.Store(g.ID, struct{}{})
		go func() {
			defer e.inflight.Delete(g.ID)
			if err := e.download(ctx, g, t); err != nil && ctx.Err() == nil {
				e.fail(ctx, g, err.Error())
			}
		}()
	default:
		g.Progress = t.progress
		_ = e.st.UpdateGrab(ctx, g)
	}
}

type job struct {
	file torbox.File
	keys []store.Key
	subs []torbox.File
}

// plan decide quais arquivos do torrent baixar e a quais episódios cada um corresponde.
func plan(it *store.Item, eps []store.Episode, g *store.Grab, files []torbox.File) []job {
	var videos, subs []torbox.File
	for _, f := range files {
		switch {
		case parser.IsVideo(f.Name) && !parser.IsSample(f.Name):
			videos = append(videos, f)
		case lang.IsSubtitle(f.Name) && lang.SubtitleFileLang(f.Name) != "":
			subs = append(subs, f)
		}
	}
	if len(videos) == 0 {
		return nil
	}
	if it.IsMovie() {
		best := videos[0]
		for _, v := range videos {
			if v.Size > best.Size {
				best = v
			}
		}
		return []job{{file: best, keys: []store.Key{store.MovieKey}, subs: subs}}
	}
	known := map[store.Key]bool{}
	for _, ep := range eps {
		known[ep.Key()] = true
	}
	wanted := func(k store.Key) bool {
		if len(g.Episodes) == 0 {
			return known[k]
		}
		return slices.Contains(g.Episodes, k)
	}
	keysOf := func(name string) []store.Key {
		r := parser.Parse(filepath.Base(name))
		if len(r.Seasons) == 0 || len(r.Episodes) == 0 {
			return nil
		}
		var out []store.Key
		for _, n := range r.Episodes {
			out = append(out, store.Key{S: r.Seasons[0], E: n})
		}
		return out
	}
	var jobs []job
	for _, v := range videos {
		keys := keysOf(v.Name)
		if len(keys) == 0 && len(videos) == 1 && len(g.Episodes) == 1 {
			keys = g.Episodes
		}
		var want []store.Key
		for _, k := range keys {
			if wanted(k) {
				want = append(want, k)
			}
		}
		if len(want) == 0 {
			continue
		}
		j := job{file: v, keys: want}
		for _, s := range subs {
			sk := keysOf(s.Name)
			if (len(sk) > 0 && slices.Contains(want, sk[0])) || (len(sk) == 0 && len(videos) == 1) {
				j.subs = append(j.subs, s)
			}
		}
		jobs = append(jobs, j)
	}
	return jobs
}

// errRejected é a recusa depois do download: o arquivo não tem o idioma exigido.
type errRejected struct{ why string }

func (e errRejected) Error() string {
	return "recusado depois do download: " + e.why + " (release bloqueado; a busca automática procura outro)"
}

func (e *Engine) download(ctx context.Context, g *store.Grab, t *remoteTorrent) error {
	it, err := e.st.GetItem(ctx, g.ItemID)
	if err != nil {
		return err
	}
	eps, err := e.st.Episodes(ctx, it.ID)
	if err != nil {
		return err
	}
	profile := e.profileFor(ctx, it)
	jobs := plan(it, eps, g, t.files)
	if len(jobs) == 0 {
		return fmt.Errorf("nenhum vídeo do torrent corresponde a %s", keysLabel(g.Episodes))
	}
	var total int64
	for _, j := range jobs {
		total += j.file.Size
	}
	staging := filepath.Join(e.cfg.Staging, fmt.Sprint(g.ID))
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	var done int64
	lastSave := time.Now()
	progress := func(n int64) {
		done += n
		if time.Since(lastSave) > 2*time.Second && total > 0 {
			g.Progress = float64(done) / float64(total)
			_ = e.st.UpdateGrab(ctx, g)
			lastSave = time.Now()
		}
	}
	var notes []string
	for _, j := range jobs {
		tmp := filepath.Join(staging, fmt.Sprintf("%d.part", j.file.ID))
		if err := e.fetchFile(ctx, t, j.file, tmp, progress); err != nil {
			return fmt.Errorf("baixar %s: %w", filepath.Base(j.file.Name), err)
		}
		langs, note, err := e.verify(ctx, profile, j, tmp)
		if err != nil {
			var rej errRejected
			if errors.As(err, &rej) {
				_ = e.st.Block(ctx, g.InfoHash, g.Title, rej.why)
				_ = os.RemoveAll(staging)
				e.deleteRemote(ctx, t.id, t.hash, e.usesQbit())
			}
			return err
		}
		if note != "" && !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
		dest, err := e.importFile(ctx, it, j, tmp, langs)
		if err != nil {
			return fmt.Errorf("importar %s: %w", filepath.Base(j.file.Name), err)
		}
		for i, s := range j.subs {
			if err := e.importSub(ctx, t, s, dest, staging, i); err != nil {
				notes = append(notes, "legenda "+filepath.Base(s.Name)+": "+err.Error())
			}
		}
	}
	g.State, g.Progress, g.Error, g.Note = store.GrabDone, 1, "", strings.Join(notes, "; ")
	_ = e.st.UpdateGrab(ctx, g)
	_ = e.st.ReleaseGrab(ctx, g.ID)
	_ = os.RemoveAll(staging)
	e.deleteRemote(ctx, t.id, t.hash, false)
	e.log.Info("importado", "item", it.Title, "release", g.Title, "episodes", g.Episodes)
	return nil
}

// verify lê as faixas do arquivo baixado e aplica o perfil: é a única checagem de idioma 100% confiável.
func (e *Engine) verify(ctx context.Context, p store.Profile, j job, path string) (*lang.Langs, string, error) {
	if p.VerifyAfter == "off" {
		return nil, "", nil
	}
	info, err := e.pr.Run(ctx, path)
	if err != nil {
		return nil, "idioma não conferido: " + err.Error(), nil
	}
	l := info.Langs()
	for _, s := range j.subs {
		if c := lang.SubtitleFileLang(s.Name); c != "" && !slices.Contains(l.Subs, c) {
			l.Subs = append(l.Subs, c)
		}
	}
	strict := p
	strict.ConfirmedOnly = false
	why := rules.LangCheck(strict, l)
	switch {
	case why == "":
		return &l, "", nil
	case p.VerifyAfter == "strict":
		return nil, "", errRejected{why}
	default:
		return &l, "aviso: " + why, nil
	}
}

func (e *Engine) importFile(ctx context.Context, it *store.Item, j job, tmp string, langs *lang.Langs) (string, error) {
	r := parser.Parse(filepath.Base(j.file.Name))
	var tags []string
	if r.Resolution != "" {
		tags = append(tags, r.Resolution)
	}
	tags = append(tags, r.HDR...)
	if langs != nil && langs.AudioPT() {
		tags = append(tags, "DUB")
	}
	base := displayName(it.Title, it.Year)
	dir := e.dir(it)
	name := base
	if !it.IsMovie() {
		k := j.keys[0]
		name += fmt.Sprintf(" - S%02dE%02d", k.S, k.E)
		if len(j.keys) > 1 {
			name += fmt.Sprintf("-E%02d", j.keys[len(j.keys)-1].E)
		}
		dir = filepath.Join(dir, fmt.Sprintf("Season %02d", k.S))
	}
	if len(tags) > 0 {
		name += " [" + strings.Join(tags, " ") + "]"
	}
	dest := filepath.Join(dir, sanitize(name)+strings.ToLower(filepath.Ext(j.file.Name)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// Substitui arquivos antigos dos mesmos episódios (upgrade ou re-download).
	if eps, err := e.st.Episodes(ctx, it.ID); err == nil {
		for _, ep := range eps {
			if slices.Contains(j.keys, ep.Key()) && ep.File != "" && ep.File != dest && e.inFolder(it, ep.File) {
				_ = os.Remove(ep.File)
			}
		}
	}
	if err := move(tmp, dest); err != nil {
		return "", err
	}
	for _, k := range j.keys {
		if err := e.st.SetEpisodeFile(ctx, it.ID, k, dest, langs); err != nil {
			return "", err
		}
	}
	return dest, nil
}

// importSub baixa a legenda e a coloca ao lado do vídeo, com o idioma no nome ("Filme.pt-BR.srt"), como o Jellyfin espera.
func (e *Engine) importSub(ctx context.Context, t *remoteTorrent, s torbox.File, video, staging string, n int) error {
	tmp := filepath.Join(staging, fmt.Sprintf("%d.sub", s.ID))
	if err := e.fetchFile(ctx, t, s, tmp, func(int64) {}); err != nil {
		return err
	}
	code := lang.SubtitleFileLang(s.Name)
	if strings.Contains(strings.ToLower(s.Name), "forced") {
		code += ".forced"
	}
	base := strings.TrimSuffix(video, filepath.Ext(video)) + "." + code
	dest := base + strings.ToLower(filepath.Ext(s.Name))
	if n > 0 {
		if _, err := os.Stat(dest); err == nil {
			dest = fmt.Sprintf("%s.%d%s", base, n+1, strings.ToLower(filepath.Ext(s.Name)))
		}
	}
	return move(tmp, dest)
}

func keysLabel(keys []store.Key) string {
	if len(keys) == 0 {
		return "nenhum episódio da série"
	}
	if len(keys) == 1 && keys[0] == store.MovieKey {
		return "o filme"
	}
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("S%02dE%02d", k.S, k.E))
	}
	return strings.Join(parts, ", ")
}

// Remove cancela um grab: apaga do cliente, libera os episódios e limpa o staging.
func (e *Engine) Remove(ctx context.Context, id int64) error {
	g, err := e.st.GetGrab(ctx, id)
	if err != nil {
		return err
	}
	if g.Active() {
		e.deleteRemote(ctx, g.TorBoxID, g.InfoHash, true)
	}
	_ = e.st.ReleaseGrab(ctx, g.ID)
	_ = os.RemoveAll(filepath.Join(e.cfg.Staging, fmt.Sprint(g.ID)))
	return e.st.DeleteGrab(ctx, g.ID)
}

// Retry recoloca um grab que falhou na fila.
func (e *Engine) Retry(ctx context.Context, id int64) error {
	g, err := e.st.GetGrab(ctx, id)
	if err != nil {
		return err
	}
	if g.State != store.GrabFailed {
		return errors.New("só downloads com falha podem ser repetidos")
	}
	// Reenvia do zero: o torrent pode ter sido removido da TorBox quando falhou.
	g.State, g.Error, g.Progress, g.Created, g.TorBoxID = store.GrabSubmitted, "", 0, time.Now(), 0
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		return err
	}
	return e.st.MarkGrabbed(ctx, g.ItemID, g.Episodes, g.ID)
}
