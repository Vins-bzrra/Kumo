package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"kumo/internal/lang"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("não encontrado")

const schema = `
CREATE TABLE IF NOT EXISTS items(
	id INTEGER PRIMARY KEY, kind TEXT, imdb_id TEXT UNIQUE, title TEXT, year INTEGER, names TEXT, aliases TEXT,
	status TEXT, overview TEXT, folder TEXT, poster TEXT, background TEXT, monitored INTEGER, profile TEXT, added INTEGER);
CREATE TABLE IF NOT EXISTS episodes(
	item_id INTEGER REFERENCES items(id) ON DELETE CASCADE, season INTEGER, number INTEGER, title TEXT, air_at INTEGER,
	status TEXT, file TEXT, grab_id INTEGER, langs TEXT, PRIMARY KEY(item_id, season, number));
CREATE TABLE IF NOT EXISTS grabs(
	id INTEGER PRIMARY KEY, item_id INTEGER REFERENCES items(id) ON DELETE CASCADE, episodes TEXT, title TEXT, indexer TEXT,
	magnet TEXT, torrent BLOB, info_hash TEXT, torbox_id INTEGER, state TEXT, progress REAL, error TEXT, note TEXT,
	created INTEGER, updated INTEGER);
CREATE TABLE IF NOT EXISTS probes(hash TEXT PRIMARY KEY, file TEXT, info TEXT, langs TEXT, at INTEGER);
CREATE TABLE IF NOT EXISTS blocklist(hash TEXT PRIMARY KEY, title TEXT, reason TEXT, at INTEGER);
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT);
`

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + releasesSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	return &Store{db: db}, nil
}

func (st *Store) Close() error { return st.db.Close() }

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

type scanner interface{ Scan(...any) error }

// ---- itens

const itemCols = `id, kind, imdb_id, title, year, names, aliases, status, overview, folder, poster, background, monitored, profile, added`

func scanItem(r scanner) (*Item, error) {
	var it Item
	var names, aliases, profile string
	var added int64
	err := r.Scan(&it.ID, &it.Kind, &it.IMDbID, &it.Title, &it.Year, &names, &aliases, &it.Status, &it.Overview,
		&it.Folder, &it.Poster, &it.Background, &it.Monitored, &profile, &added)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(names), &it.Names)
	_ = json.Unmarshal([]byte(aliases), &it.Aliases)
	if profile != "" && profile != "null" {
		it.Profile = &Profile{}
		_ = json.Unmarshal([]byte(profile), it.Profile)
	}
	it.Added = time.Unix(added, 0)
	return &it, nil
}

func (st *Store) ListItems(ctx context.Context) ([]*Item, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items ORDER BY title COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (st *Store) GetItem(ctx context.Context, id int64) (*Item, error) {
	return scanItem(st.db.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items WHERE id=?`, id))
}

func (st *Store) ItemByIMDb(ctx context.Context, imdb string) (*Item, error) {
	return scanItem(st.db.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items WHERE imdb_id=?`, imdb))
}

func (st *Store) SaveItem(ctx context.Context, it *Item) error {
	profile := ""
	if it.Profile != nil {
		profile = toJSON(it.Profile)
	}
	if it.ID == 0 {
		it.Added = time.Now()
		res, err := st.db.ExecContext(ctx, `INSERT INTO items(kind, imdb_id, title, year, names, aliases, status, overview, folder, poster, background, monitored, profile, added)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			it.Kind, it.IMDbID, it.Title, it.Year, toJSON(it.Names), toJSON(it.Aliases), it.Status, it.Overview, it.Folder,
			it.Poster, it.Background, it.Monitored, profile, it.Added.Unix())
		if err != nil {
			return err
		}
		it.ID, err = res.LastInsertId()
		return err
	}
	_, err := st.db.ExecContext(ctx, `UPDATE items SET title=?, year=?, names=?, aliases=?, status=?, overview=?, folder=?, poster=?, background=?, monitored=?, profile=? WHERE id=?`,
		it.Title, it.Year, toJSON(it.Names), toJSON(it.Aliases), it.Status, it.Overview, it.Folder, it.Poster, it.Background,
		it.Monitored, profile, it.ID)
	return err
}

func (st *Store) DeleteItem(ctx context.Context, id int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM items WHERE id=?`, id)
	return err
}

type Stats struct {
	Aired      int   `json:"aired"`
	Downloaded int   `json:"downloaded"`
	Grabbed    int   `json:"grabbed"`
	Total      int   `json:"total"`
	NextAirAt  int64 `json:"nextAirAt"` // próximo episódio a sair; 0 = nenhum
}

func (st *Store) Stats(ctx context.Context) (map[int64]Stats, error) {
	now := time.Now().Unix()
	rows, err := st.db.QueryContext(ctx, `SELECT item_id, SUM(air_at <= ?), SUM(status='downloaded'), SUM(status='grabbed'), COUNT(*),
		COALESCE(MIN(CASE WHEN air_at > ? THEN air_at END), 0) FROM episodes GROUP BY item_id`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Stats{}
	for rows.Next() {
		var id int64
		var s Stats
		if err := rows.Scan(&id, &s.Aired, &s.Downloaded, &s.Grabbed, &s.Total, &s.NextAirAt); err != nil {
			return nil, err
		}
		out[id] = s
	}
	return out, rows.Err()
}

// ---- episódios

// EpisodeInfo é o que os metadados dizem de um episódio.
type EpisodeInfo struct {
	Title string
	AirAt int64
}

// SyncEpisodes cria os episódios novos e atualiza nome e data dos existentes.
func (st *Store) SyncEpisodes(ctx context.Context, itemID int64, eps map[Key]EpisodeInfo) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, info := range eps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO episodes(item_id, season, number, title, air_at, status, file, grab_id, langs) VALUES(?,?,?,?,?,?,'',0,'')
			ON CONFLICT(item_id, season, number) DO UPDATE SET title=excluded.title, air_at=excluded.air_at`,
			itemID, k.S, k.E, info.Title, info.AirAt, EpMissing); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (st *Store) Episodes(ctx context.Context, itemID int64) ([]Episode, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT item_id, season, number, title, air_at, status, file, grab_id, langs FROM episodes
		WHERE item_id=? ORDER BY season, number`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Episode
	for rows.Next() {
		var e Episode
		var langs string
		if err := rows.Scan(&e.ItemID, &e.Season, &e.Number, &e.Title, &e.AirAt, &e.Status, &e.File, &e.GrabID, &langs); err != nil {
			return nil, err
		}
		if langs != "" && langs != "null" {
			e.Langs = &lang.Langs{}
			_ = json.Unmarshal([]byte(langs), e.Langs)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (st *Store) MarkGrabbed(ctx context.Context, itemID int64, keys []Key, grabID int64) error {
	for _, k := range keys {
		if _, err := st.db.ExecContext(ctx, `UPDATE episodes SET status=?, grab_id=? WHERE item_id=? AND season=? AND number=? AND status!=?`,
			EpGrabbed, grabID, itemID, k.S, k.E, EpDownloaded); err != nil {
			return err
		}
	}
	return nil
}

func (st *Store) SetEpisodeFile(ctx context.Context, itemID int64, k Key, file string, langs *lang.Langs) error {
	l := ""
	if langs != nil {
		l = toJSON(langs)
	}
	_, err := st.db.ExecContext(ctx, `UPDATE episodes SET status=?, file=?, langs=CASE WHEN ?='' THEN langs ELSE ? END WHERE item_id=? AND season=? AND number=?`,
		EpDownloaded, file, l, l, itemID, k.S, k.E)
	return err
}

// SetFileLangs grava os idiomas lidos de um arquivo em todos os episódios ligados a ele.
func (st *Store) SetFileLangs(ctx context.Context, itemID int64, file string, langs lang.Langs) error {
	_, err := st.db.ExecContext(ctx, `UPDATE episodes SET langs=? WHERE item_id=? AND file=?`, toJSON(langs), itemID, file)
	return err
}

// ReleaseGrab devolve para "missing" os episódios de um grab que não chegaram ao disco.
func (st *Store) ReleaseGrab(ctx context.Context, grabID int64) error {
	_, err := st.db.ExecContext(ctx, `UPDATE episodes SET status=?, grab_id=0 WHERE grab_id=? AND status=?`, EpMissing, grabID, EpGrabbed)
	return err
}

func (st *Store) SetEpisodeMissing(ctx context.Context, itemID int64, k Key) error {
	_, err := st.db.ExecContext(ctx, `UPDATE episodes SET status=?, file='', grab_id=0, langs='' WHERE item_id=? AND season=? AND number=?`,
		EpMissing, itemID, k.S, k.E)
	return err
}

// ---- grabs

const grabCols = `id, item_id, episodes, title, indexer, magnet, torrent, info_hash, torbox_id, state, progress, error, note, created, updated`

func scanGrab(r scanner) (*Grab, error) {
	var g Grab
	var eps string
	var created, updated int64
	err := r.Scan(&g.ID, &g.ItemID, &eps, &g.Title, &g.Indexer, &g.Magnet, &g.Torrent, &g.InfoHash, &g.TorBoxID,
		&g.State, &g.Progress, &g.Error, &g.Note, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(eps), &g.Episodes)
	g.Created, g.Updated = time.Unix(created, 0), time.Unix(updated, 0)
	return &g, nil
}

func (st *Store) CreateGrab(ctx context.Context, g *Grab) error {
	now := time.Now()
	g.Created, g.Updated = now, now
	if g.Episodes == nil {
		g.Episodes = []Key{}
	}
	res, err := st.db.ExecContext(ctx, `INSERT INTO grabs(item_id, episodes, title, indexer, magnet, torrent, info_hash, torbox_id, state, progress, error, note, created, updated)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.ItemID, toJSON(g.Episodes), g.Title, g.Indexer, g.Magnet, g.Torrent, g.InfoHash, g.TorBoxID, g.State, g.Progress, g.Error, g.Note,
		now.Unix(), now.Unix())
	if err != nil {
		return err
	}
	g.ID, err = res.LastInsertId()
	return err
}

func (st *Store) UpdateGrab(ctx context.Context, g *Grab) error {
	g.Updated = time.Now()
	_, err := st.db.ExecContext(ctx, `UPDATE grabs SET episodes=?, info_hash=?, torbox_id=?, state=?, progress=?, error=?, note=?, created=?, updated=? WHERE id=?`,
		toJSON(g.Episodes), g.InfoHash, g.TorBoxID, g.State, g.Progress, g.Error, g.Note, g.Created.Unix(), g.Updated.Unix(), g.ID)
	return err
}

func (st *Store) GetGrab(ctx context.Context, id int64) (*Grab, error) {
	return scanGrab(st.db.QueryRowContext(ctx, `SELECT `+grabCols+` FROM grabs WHERE id=?`, id))
}

func (st *Store) Grabs(ctx context.Context, activeOnly bool, limit int) ([]*Grab, error) {
	q := `SELECT ` + grabCols + ` FROM grabs`
	if activeOnly {
		q += ` WHERE state NOT IN ('done','failed')`
	}
	q += ` ORDER BY id DESC LIMIT ?`
	rows, err := st.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Grab
	for rows.Next() {
		g, err := scanGrab(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (st *Store) ActiveGrabByHash(ctx context.Context, hash string) (*Grab, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	return scanGrab(st.db.QueryRowContext(ctx, `SELECT `+grabCols+` FROM grabs WHERE info_hash=? AND state NOT IN ('done','failed') LIMIT 1`, hash))
}

func (st *Store) DeleteGrab(ctx context.Context, id int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM grabs WHERE id=?`, id)
	return err
}

// ---- leituras do ffprobe e releases recusados

func (st *Store) SaveProbe(ctx context.Context, p *Probe) error {
	p.At = time.Now()
	_, err := st.db.ExecContext(ctx, `INSERT INTO probes(hash, file, info, langs, at) VALUES(?,?,?,?,?)
		ON CONFLICT(hash) DO UPDATE SET file=excluded.file, info=excluded.info, langs=excluded.langs, at=excluded.at`,
		p.Hash, p.File, toJSON(p.Info), toJSON(p.Langs), p.At.Unix())
	return err
}

// Probes devolve as leituras já feitas para estes hashes.
func (st *Store) Probes(ctx context.Context, hashes []string) (map[string]*Probe, error) {
	out := map[string]*Probe{}
	for _, h := range hashes {
		var p Probe
		var info, langs string
		var at int64
		err := st.db.QueryRowContext(ctx, `SELECT hash, file, info, langs, at FROM probes WHERE hash=?`, h).Scan(&p.Hash, &p.File, &info, &langs, &at)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return out, err
		}
		_ = json.Unmarshal([]byte(info), &p.Info)
		_ = json.Unmarshal([]byte(langs), &p.Langs)
		p.At = time.Unix(at, 0)
		out[h] = &p
	}
	return out, nil
}

func (st *Store) Block(ctx context.Context, hash, title, reason string) error {
	if hash == "" {
		return nil
	}
	_, err := st.db.ExecContext(ctx, `INSERT INTO blocklist(hash, title, reason, at) VALUES(?,?,?,?) ON CONFLICT(hash) DO UPDATE SET reason=excluded.reason`,
		hash, title, reason, time.Now().Unix())
	return err
}

// Blocked devolve o motivo do bloqueio de cada hash bloqueado.
func (st *Store) Blocked(ctx context.Context) (map[string]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT hash, reason FROM blocklist`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var h, r string
		if err := rows.Scan(&h, &r); err != nil {
			return nil, err
		}
		out[h] = r
	}
	return out, rows.Err()
}

// ---- configurações

func (st *Store) DefaultProfile(ctx context.Context) Profile {
	var v string
	if err := st.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='profile'`).Scan(&v); err != nil {
		return DefaultProfile()
	}
	p := DefaultProfile()
	_ = json.Unmarshal([]byte(v), &p)
	return p
}

func (st *Store) SetDefaultProfile(ctx context.Context, p Profile) error {
	_, err := st.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES('profile', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, toJSON(p))
	return err
}

// ProfileFor devolve o perfil do item ou o padrão.
func (st *Store) ProfileFor(ctx context.Context, it *Item) Profile {
	if it.Profile != nil {
		return *it.Profile
	}
	return st.DefaultProfile(ctx)
}
