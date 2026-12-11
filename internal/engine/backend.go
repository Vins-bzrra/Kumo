package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"kumo/internal/store"
	"kumo/internal/torbox"
)

// Este arquivo esconde do resto do engine qual cliente baixa os torrents: TorBox (debrid, com cache e
// ffprobe antes de baixar) ou qBittorrent (local; o idioma só é conferido depois do download).

// remoteTorrent é o torrent visto pelo engine, venha da TorBox ou do qBittorrent.
type remoteTorrent struct {
	id       int64  // TorBox; 0 no qBittorrent
	hash     string // qBittorrent
	state    string
	progress float64
	ready    bool
	failed   bool
	files    []torbox.File // no qBittorrent, ID = índice do arquivo e Name = caminho relativo ao save_path
	savePath string
}

func (e *Engine) usesQbit() bool { return e.qb != nil }

// clientName é o nome do cliente para mensagens de erro e logs.
func (e *Engine) clientName() string {
	if e.usesQbit() {
		return "qBittorrent"
	}
	return "TorBox"
}

// profileFor ajusta o perfil ao cliente: sem cache nem ffprobe antes de baixar no qBittorrent,
// então "só em cache" e "conferir antes" não se aplicam, e a conferência depois do download vira a garantia.
func (e *Engine) profileFor(ctx context.Context, it *store.Item) store.Profile {
	p := e.st.ProfileFor(ctx, it)
	if e.usesQbit() {
		p.CachedOnly, p.ProbeBefore = false, false
		if airingDub(it, p) {
			p.VerifyAfter = "strict"
		}
	}
	return p
}

// addRemote envia o torrent ao cliente. Na TorBox devolve o id (0 se ficou na fila).
func (e *Engine) addRemote(ctx context.Context, magnet string, torrent []byte, title string) (id int64, hash string, err error) {
	if e.usesQbit() {
		return 0, "", e.qb.Add(ctx, magnet, torrent, title)
	}
	if len(torrent) > 0 {
		return e.tb.CreateFile(ctx, torrent, title)
	}
	return e.tb.Create(ctx, magnet, title)
}

func (e *Engine) remote(ctx context.Context, g *store.Grab) (*remoteTorrent, error) {
	if e.usesQbit() {
		t, err := e.qb.Get(ctx, g.InfoHash)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, errors.New("o torrent não está no qBittorrent")
		}
		rt := &remoteTorrent{hash: t.Hash, state: t.State, progress: t.Progress, ready: t.Ready(), failed: t.Failed(), savePath: t.SavePath}
		if rt.ready {
			files, err := e.qb.Files(ctx, t.Hash)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				rt.files = append(rt.files, torbox.File{ID: f.Index, Name: f.Name, Size: f.Size})
			}
		}
		return rt, nil
	}
	var t *torbox.Torrent
	var err error
	if g.TorBoxID != 0 {
		t, err = e.tb.Get(ctx, g.TorBoxID)
	} else if t, err = e.tb.FindByHash(ctx, g.InfoHash); err == nil && t == nil {
		err = errors.New("ainda na fila da TorBox")
	}
	if err != nil {
		return nil, err
	}
	return &remoteTorrent{id: t.ID, hash: t.Hash, state: t.DownloadState, progress: t.Progress, ready: t.Ready(), failed: t.Failed(), files: t.Files}, nil
}

// fetchFile traz um arquivo do torrent para dst: baixa da TorBox ou liga/copia do disco do qBittorrent.
func (e *Engine) fetchFile(ctx context.Context, t *remoteTorrent, f torbox.File, dst string, progress func(int64)) error {
	if !e.usesQbit() {
		return e.fetchWithRetry(ctx, t.id, f.ID, dst, progress)
	}
	src := filepath.Join(e.localPath(t.savePath), filepath.FromSlash(f.Name))
	_ = os.Remove(dst)
	// Hardlink: instantâneo e não ocupa espaço; o qBittorrent pode continuar semeando o original.
	if err := os.Link(src, dst); err == nil {
		progress(f.Size)
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("arquivo do qBittorrent inacessível (confira KUMO_QBIT_PATH_MAP): %w", err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, &countingReader{r: in, fn: progress}); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// localPath traduz o caminho visto pelo qBittorrent para o visto pelo kumo (KUMO_QBIT_PATH_MAP=remoto=local).
func (e *Engine) localPath(p string) string {
	from, to, ok := strings.Cut(e.cfg.QbitPathMap, "=")
	if !ok || from == "" {
		return p
	}
	if rest, ok := strings.CutPrefix(p, strings.TrimRight(from, "/")); ok && (rest == "" || rest[0] == '/') {
		return strings.TrimRight(to, "/") + rest
	}
	return p
}

// deleteRemote apaga o torrent do cliente. force ignora a configuração (cancelamento ou release recusado).
func (e *Engine) deleteRemote(ctx context.Context, id int64, hash string, force bool) {
	var err error
	if e.usesQbit() {
		if hash == "" || (!force && !e.cfg.QbitDelete) {
			return
		}
		err = e.qb.Delete(ctx, hash, true)
	} else {
		if id == 0 || (!force && !e.cfg.DeleteFromTorBox) {
			return
		}
		err = e.tb.Delete(ctx, id)
	}
	if err != nil {
		e.log.Warn("remover do "+e.clientName(), "torrent", hash, "err", err)
	}
}
