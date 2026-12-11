package engine

import (
	"context"
	"strconv"
	"strings"

	"kumo/internal/lang"
	"kumo/internal/prowlarr"
	"kumo/internal/store"
	"kumo/internal/torz"
)

// searchTorz pede ao StremThru Torz os torrents do item, com os mesmos episódios do Torrentio.
// langs traz os idiomas das faixas que o Torz informa para cada hash.
func (e *Engine) searchTorz(ctx context.Context, it *store.Item, eps []store.Episode, keys []store.Key) (out []prowlarr.Release, langs map[string]lang.Langs) {
	ctx, cancel := context.WithTimeout(ctx, torrentioTimeout)
	defer cancel()
	var lists [][]torz.Release
	if it.IsMovie() {
		list, err := e.tz.Movie(ctx, it.IMDbID)
		if err != nil {
			e.log.Warn("busca no torz", "item", it.Title, "err", err)
		}
		lists = append(lists, list)
	} else {
		for _, k := range torrentioKeys(eps, keys) {
			list, err := e.tz.Episode(ctx, it.IMDbID, k.S, k.E)
			if err != nil {
				e.log.Warn("busca no torz", "item", it.Title, "episode", k, "err", err)
				continue
			}
			lists = append(lists, list)
		}
	}
	imdb, _ := strconv.Atoi(strings.TrimPrefix(it.IMDbID, "tt"))
	langs = map[string]lang.Langs{}
	for _, list := range lists {
		for _, r := range list {
			indexer := "Torz"
			if r.Source != "" {
				indexer += " · " + r.Source
			}
			out = append(out, prowlarr.Release{Title: r.Title, Indexer: indexer, Size: r.Size, Seeders: r.Seeders, InfoHash: r.Hash, IMDbID: imdb})
			if r.Langs.AudioFrom != "" || r.Langs.SubsFrom != "" {
				langs[r.Hash] = r.Langs
			}
		}
	}
	return out, langs
}
