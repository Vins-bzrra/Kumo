package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Hashlists do DMM importadas e releases já encontrados por título.
const releasesSchema = `
CREATE TABLE IF NOT EXISTS dmm_lists(path TEXT PRIMARY KEY, sha TEXT, count INTEGER, at INTEGER);
CREATE TABLE IF NOT EXISTS dmm_hashes(hash TEXT PRIMARY KEY) WITHOUT ROWID;
CREATE VIRTUAL TABLE IF NOT EXISTS dmm_fts USING fts5(norm, name UNINDEXED, hash UNINDEXED, size UNINDEXED, tokenize='unicode61');
CREATE TABLE IF NOT EXISTS found(
	imdb_id TEXT, hash TEXT, title TEXT, indexer TEXT, size INTEGER, seeders INTEGER, episodes TEXT, seen INTEGER,
	PRIMARY KEY(imdb_id, hash));
`

// DMMTorrent é uma entrada das hashlists do DMM.
type DMMTorrent struct {
	Name string
	Hash string
	Size int64
}

// DMMLists devolve path → sha das hashlists já importadas.
func (st *Store) DMMLists(ctx context.Context) (map[string]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT path, sha FROM dmm_lists`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var p, s string
		if err := rows.Scan(&p, &s); err != nil {
			return nil, err
		}
		out[p] = s
	}
	return out, rows.Err()
}

// SaveDMMList grava os torrents novos de uma hashlist e marca a lista como importada.
// norm é o nome normalizado usado na busca (o mesmo Normalize das buscas por título).
func (st *Store) SaveDMMList(ctx context.Context, path, sha string, list []DMMTorrent, norm func(string) string) (int, error) {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	added := 0
	for _, t := range list {
		res, err := tx.ExecContext(ctx, `INSERT INTO dmm_hashes(hash) VALUES(?) ON CONFLICT DO NOTHING`, t.Hash)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO dmm_fts(norm, name, hash, size) VALUES(?,?,?,?)`, norm(t.Name), t.Name, t.Hash, t.Size); err != nil {
			return 0, err
		}
		added++
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dmm_lists(path, sha, count, at) VALUES(?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET sha=excluded.sha, count=excluded.count, at=excluded.at`, path, sha, len(list), time.Now().Unix()); err != nil {
		return 0, err
	}
	return added, tx.Commit()
}

// DMMCount devolve quantos torrents e listas do DMM estão no banco.
func (st *Store) DMMCount(ctx context.Context) (torrents, lists int) {
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dmm_hashes`).Scan(&torrents)
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dmm_lists`).Scan(&lists)
	return
}

// SearchDMM procura torrents cujo nome contém o título (já normalizado) como frase.
func (st *Store) SearchDMM(ctx context.Context, title string, limit int) ([]DMMTorrent, error) {
	words := strings.Fields(title)
	if len(words) == 0 {
		return nil, nil
	}
	for i, w := range words {
		words[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	// Frase: as palavras do título em sequência, em qualquer lugar do nome.
	q := strings.Join(words, " + ")
	rows, err := st.db.QueryContext(ctx, `SELECT name, hash, size FROM dmm_fts WHERE dmm_fts MATCH ? LIMIT ?`, "norm : "+q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DMMTorrent
	for rows.Next() {
		var t DMMTorrent
		if err := rows.Scan(&t.Name, &t.Hash, &t.Size); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Found é um release que já casou com um título numa busca anterior.
type Found struct {
	Hash     string
	Title    string
	Indexer  string
	Size     int64
	Seeders  int
	Episodes []Key
	Seen     time.Time
}

// SaveFound guarda (ou renova) os releases que casaram com o item.
func (st *Store) SaveFound(ctx context.Context, imdb string, list []Found) error {
	if imdb == "" || len(list) == 0 {
		return nil
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, f := range list {
		if f.Hash == "" {
			continue
		}
		if f.Episodes == nil {
			f.Episodes = []Key{}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO found(imdb_id, hash, title, indexer, size, seeders, episodes, seen) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(imdb_id, hash) DO UPDATE SET title=excluded.title, indexer=excluded.indexer, size=excluded.size,
			seeders=excluded.seeders, episodes=excluded.episodes, seen=excluded.seen`,
			imdb, f.Hash, f.Title, f.Indexer, f.Size, f.Seeders, toJSON(f.Episodes), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FoundFor devolve os releases guardados do item, mais recentes primeiro.
func (st *Store) FoundFor(ctx context.Context, imdb string) ([]Found, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT hash, title, indexer, size, seeders, episodes, seen FROM found WHERE imdb_id=? ORDER BY seen DESC LIMIT 500`, imdb)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Found
	for rows.Next() {
		var f Found
		var eps string
		var seen int64
		if err := rows.Scan(&f.Hash, &f.Title, &f.Indexer, &f.Size, &f.Seeders, &eps, &seen); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(eps), &f.Episodes)
		f.Seen = time.Unix(seen, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}
