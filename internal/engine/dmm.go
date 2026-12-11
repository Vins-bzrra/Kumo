package engine

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"kumo/internal/dmm"
	"kumo/internal/parser"
	"kumo/internal/store"
)

// dmmState acompanha a importação das hashlists, para mostrar na interface.
type dmmState struct {
	running atomic.Bool
	pending atomic.Int64 // listas que faltam importar nesta rodada
}

// syncDMM importa as hashlists novas ou alteradas do repositório do DMM.
// Só lê os arquivos estáticos do GitHub; nada é pedido ao servidor do DMM.
func (e *Engine) syncDMM(ctx context.Context) {
	if !e.dmmState.running.CompareAndSwap(false, true) {
		return
	}
	defer e.dmmState.running.Store(false)
	lists, err := e.dmm.Lists(ctx)
	if err != nil {
		e.log.Warn("hashlists do DMM", "err", err)
		return
	}
	done, err := e.st.DMMLists(ctx)
	if err != nil {
		e.log.Error("hashlists do DMM", "err", err)
		return
	}
	var todo []dmm.List
	for _, l := range lists {
		if done[l.Path] != l.SHA {
			todo = append(todo, l)
		}
	}
	if len(todo) == 0 {
		return
	}
	e.dmmState.pending.Store(int64(len(todo)))
	defer e.dmmState.pending.Store(0)
	e.log.Info("importando hashlists do DMM", "listas", len(todo))

	type result struct {
		l    dmm.List
		list []dmm.Torrent
	}
	jobs := make(chan dmm.List)
	results := make(chan result)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for l := range jobs {
				list, err := e.dmm.Fetch(ctx, l.Path)
				if errors.Is(err, dmm.ErrNoData) {
					// Grava como lista vazia: não há o que importar sem chamar o servidor do DMM.
					err, list = nil, nil
				}
				if err != nil {
					e.log.Warn("hashlist do DMM", "list", l.Path, "err", err)
					e.dmmState.pending.Add(-1)
					continue
				}
				select {
				case results <- result{l, list}:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, l := range todo {
			select {
			case jobs <- l:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(results) }()

	// Um só escritor: o SQLite trabalha com uma conexão.
	added := 0
	for r := range results {
		rows := make([]store.DMMTorrent, len(r.list))
		for i, t := range r.list {
			rows[i] = store.DMMTorrent{Name: t.Name, Hash: t.Hash, Size: t.Size}
		}
		n, err := e.st.SaveDMMList(ctx, r.l.Path, r.l.SHA, rows, parser.Normalize)
		if err != nil {
			e.log.Error("gravar hashlist do DMM", "list", r.l.Path, "err", err)
			continue
		}
		added += n
		if left := e.dmmState.pending.Add(-1); left%1000 == 0 && left > 0 {
			e.log.Info("hashlists do DMM", "faltam", left, "torrents novos", added)
		}
	}
	total, _ := e.st.DMMCount(ctx)
	e.log.Info("hashlists do DMM importadas", "torrents novos", added, "total", total)
}

// dmmLimit limita quantos torrents do DMM entram por título buscado.
const dmmLimit = 300

// searchDMM procura no banco local do DMM pelos nomes do item.
func (e *Engine) searchDMM(ctx context.Context, titles []string) []store.DMMTorrent {
	var out []store.DMMTorrent
	seen := map[string]bool{}
	for _, t := range titles {
		list, err := e.st.SearchDMM(ctx, t, dmmLimit)
		if err != nil {
			e.log.Warn("busca no DMM", "title", t, "err", err)
			continue
		}
		for _, r := range list {
			if !seen[r.Hash] {
				seen[r.Hash] = true
				out = append(out, r)
			}
		}
	}
	return out
}
