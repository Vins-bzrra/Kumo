package store

import (
	"time"

	"kumo/internal/lang"
	"kumo/internal/probe"
)

// Idioma exigido pelo perfil.
const (
	LangDub      = "dub"      // só com áudio em português
	LangDubOrSub = "dubOrSub" // áudio ou legenda em português
	LangAny      = "any"
)

// Profile define como os releases são escolhidos.
type Profile struct {
	Mode string `json:"mode"` // "auto" baixa sozinho; "manual" só quando você escolhe

	Language      string `json:"language"`      // dub, dubOrSub ou any
	PreferDub     bool   `json:"preferDub"`     // entre os aceitos, dublado vale mais que legendado
	ConfirmedOnly bool   `json:"confirmedOnly"` // só aceita idioma lido do arquivo (ffprobe), nunca deduzido pelo nome
	ProbeBefore   bool   `json:"probeBefore"`   // na busca automática, confere com o ffprobe na TorBox antes de baixar
	VerifyAfter   string `json:"verifyAfter"`   // depois de baixar: "strict" recusa sem português, "warn" só avisa, "off"

	Resolutions []string `json:"resolutions"` // aceitas, em ordem de preferência; vazio = qualquer
	Codec       string   `json:"codec"`       // hevc, avc, av1 ou vazio
	Source      string   `json:"source"`      // remux, bluray, web ou vazio
	AllowCam    bool     `json:"allowCam"`    // gravações de cinema (CAM, TS)
	CachedOnly  bool     `json:"cachedOnly"`  // só o que já está no cache da TorBox
	PreferPack  bool     `json:"preferPack"`  // prefere o pack da temporada inteira
	Require     []string `json:"require"`
	Exclude     []string `json:"exclude"`
	Prefer      []string `json:"prefer"`
	MinSeeders  int      `json:"minSeeders"`
	MinSizeMB   int      `json:"minSizeMB"` // por episódio (ou por filme); 0 = sem limite
	MaxSizeGB   float64  `json:"maxSizeGB"`
}

func DefaultProfile() Profile {
	return Profile{
		Mode:        "auto",
		Language:    LangDubOrSub,
		PreferDub:   true,
		ProbeBefore: true,
		VerifyAfter: "strict",
		Resolutions: []string{"1080p", "2160p", "720p"},
		MinSeeders:  1,
	}
}

const (
	KindMovie  = "movie"
	KindSeries = "series"
)

// Item é um filme ou uma série da biblioteca.
type Item struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	IMDbID     string    `json:"imdbId"`
	Title      string    `json:"title"`
	Year       int       `json:"year"`
	Names      []string  `json:"names"`   // título original e outros, vindos dos metadados
	Aliases    []string  `json:"aliases"` // nomes extras que você adiciona (ex.: título em português)
	Status     string    `json:"status"`  // continuing, ended ou vazio
	Overview   string    `json:"overview"`
	Folder     string    `json:"folder"`
	Poster     string    `json:"poster"`
	Background string    `json:"background"`
	Monitored  bool      `json:"monitored"`
	Profile    *Profile  `json:"profile"` // nil = usa o perfil padrão
	Added      time.Time `json:"added"`
}

func (i *Item) IsMovie() bool { return i.Kind == KindMovie }

// AllTitles devolve todos os nomes conhecidos do item.
func (i *Item) AllTitles() []string {
	return append(append([]string{i.Title}, i.Names...), i.Aliases...)
}

const (
	EpMissing    = "missing"
	EpGrabbed    = "grabbed"
	EpDownloaded = "downloaded"
)

// Key identifica um episódio. Filmes usam {0, 0}.
type Key struct {
	S int `json:"s"`
	E int `json:"e"`
}

var MovieKey = Key{}

type Episode struct {
	ItemID int64       `json:"itemId"`
	Season int         `json:"season"`
	Number int         `json:"number"`
	Title  string      `json:"title"`
	AirAt  int64       `json:"airAt"` // unix; 0 = já saiu, data desconhecida
	Status string      `json:"status"`
	File   string      `json:"file"`
	GrabID int64       `json:"grabId"`
	Langs  *lang.Langs `json:"langs"` // idiomas do arquivo no disco, lidos pelo ffprobe
}

func (e Episode) Key() Key                 { return Key{e.Season, e.Number} }
func (e Episode) Aired(now time.Time) bool { return e.AirAt <= now.Unix() }

const (
	GrabSubmitted   = "submitted"   // ainda não aceito pela TorBox
	GrabRemote      = "torbox"      // TorBox baixando o torrent
	GrabDownloading = "downloading" // baixando da TorBox para o disco
	GrabDone        = "done"
	GrabFailed      = "failed"
)

type Grab struct {
	ID       int64     `json:"id"`
	ItemID   int64     `json:"itemId"`
	Episodes []Key     `json:"episodes"` // vazio = tudo o que os arquivos do torrent cobrirem
	Title    string    `json:"title"`
	Indexer  string    `json:"indexer"`
	Magnet   string    `json:"-"`
	Torrent  []byte    `json:"-"` // .torrent, quando o indexador não dá magnet
	InfoHash string    `json:"infoHash"`
	TorBoxID int64     `json:"torboxId"`
	State    string    `json:"state"`
	Progress float64   `json:"progress"`
	Error    string    `json:"error"`
	Note     string    `json:"note"` // avisos que não impedem o import (ex.: sem áudio em português)
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
}

func (g *Grab) Active() bool { return g.State != GrabDone && g.State != GrabFailed }

// Probe guarda o que o ffprobe leu de um release, para não repetir a leitura.
type Probe struct {
	Hash  string      `json:"hash"`
	File  string      `json:"file"`
	Info  *probe.Info `json:"info"`
	Langs lang.Langs  `json:"langs"`
	At    time.Time   `json:"at"`
}
