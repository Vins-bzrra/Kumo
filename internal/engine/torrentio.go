package engine

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"kumo/internal/prowlarr"
	"kumo/internal/store"
	"kumo/internal/torrentio"
)

// torrentioTimeout limita a espera pelo Torrentio em cada busca.
const torrentioTimeout = 20 * time.Second

// searchTorrentio pede ao Torrentio os torrents do item. Filmes: uma consulta. Séries: até 3 episódios
// (os pedidos ou, sem pedido, o primeiro de cada temporada); packs da temporada vêm junto.
// Os releases já chegam com o IMDb id do item, então casam mesmo com o nome em outra língua.
// files traz o nome do arquivo de vídeo de cada hash, que às vezes diz o idioma que o nome do torrent não diz.
func (e *Engine) searchTorrentio(ctx context.Context, it *store.Item, eps []store.Episode, keys []store.Key) (out []prowlarr.Release, files map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, torrentioTimeout)
	defer cancel()
	var lists [][]torrentio.Release
	if it.IsMovie() {
		list, err := e.ti.Movie(ctx, it.IMDbID)
		if err != nil {
			e.log.Warn("busca no torrentio", "item", it.Title, "err", err)
		}
		lists = append(lists, list)
	} else {
		for _, k := range torrentioKeys(eps, keys) {
			list, err := e.ti.Episode(ctx, it.IMDbID, k.S, k.E)
			if err != nil {
				e.log.Warn("busca no torrentio", "item", it.Title, "episode", k, "err", err)
				continue
			}
			lists = append(lists, list)
		}
	}
	imdb, _ := strconv.Atoi(strings.TrimPrefix(it.IMDbID, "tt"))
	files = map[string]string{}
	for _, list := range lists {
		for _, r := range list {
			indexer := "Torrentio"
			if r.Source != "" {
				indexer += " · " + r.Source
			}
			out = append(out, prowlarr.Release{Title: r.Title, Indexer: indexer, Size: r.Size, Seeders: r.Seeders, InfoHash: r.Hash, IMDbID: imdb})
			if r.File != "" {
				files[r.Hash] = r.File
			}
		}
	}
	return out, files
}

// torrentioKeys escolhe os episódios consultados: os pedidos (até 3) ou o primeiro de cada temporada (até 3).
func torrentioKeys(eps []store.Episode, keys []store.Key) []store.Key {
	if len(keys) > 0 {
		return keys[:min(len(keys), 3)]
	}
	var out []store.Key
	for _, ep := range eps {
		if ep.Season > 0 && !slices.ContainsFunc(out, func(k store.Key) bool { return k.S == ep.Season }) {
			out = append(out, ep.Key())
		}
	}
	return out[:min(len(out), 3)]
}
