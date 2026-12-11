package config

import (
	"errors"
	"fmt"
	"os"
	"time"
)

type Config struct {
	Addr     string
	DBPath   string
	Series   string // raiz da biblioteca de séries (Jellyfin)
	Movies   string // raiz da biblioteca de filmes
	Staging  string // onde os arquivos ficam enquanto baixam
	Password string // se definido, exige basic auth na UI/API

	TorBoxURL        string
	TorBoxToken      string
	DeleteFromTorBox bool

	Downloader   string // torbox ou qbittorrent
	QbitURL      string
	QbitUser     string
	QbitPass     string
	QbitCategory string
	QbitPathMap  string // "caminho no qBittorrent=caminho no kumo", se os dois não enxergam o disco igual
	QbitDelete   bool   // apaga torrent e arquivos do qBittorrent depois de importar

	ProwlarrURL     string
	ProwlarrKey     string
	ProwlarrTimeout time.Duration // espera máxima pelo Prowlarr em cada busca; o que chegar depois fica de fora

	Metadata    string // cinemeta ou tmdb
	CinemetaURL string
	TMDBKey     string
	TMDBLang    string
	WikidataURL string // títulos em português sem chave

	FFprobe string

	TorrentioURL string // addon público do Torrentio; vazio desliga
	TorzURL      string // instância do StremThru (addon Torz); vazio desliga

	DMM     bool   // importa as hashlists públicas do DMM como fonte extra de releases
	DMMRepo string // repositório do GitHub com as hashlists

	SearchInterval  time.Duration
	DMMInterval     time.Duration
	PollInterval    time.Duration
	RefreshInterval time.Duration
}

func Load() (*Config, error) {
	c := &Config{
		Addr:             env("KUMO_ADDR", ":8787"),
		DBPath:           env("KUMO_DB", "/config/kumo.db"),
		Series:           env("KUMO_SERIES", "/series"),
		Movies:           env("KUMO_MOVIES", "/filmes"),
		Staging:          env("KUMO_STAGING", "/downloads/kumo"),
		Password:         os.Getenv("KUMO_PASSWORD"),
		TorBoxURL:        env("KUMO_TORBOX_URL", "https://api.torbox.app/v1"),
		TorBoxToken:      env("KUMO_TORBOX_TOKEN", os.Getenv("TORBOXARR_TORBOX_API_TOKEN")),
		DeleteFromTorBox: env("KUMO_TORBOX_DELETE", "true") == "true",
		Downloader:       env("KUMO_DOWNLOADER", "torbox"),
		QbitURL:          env("KUMO_QBIT_URL", "http://localhost:8080"),
		QbitUser:         os.Getenv("KUMO_QBIT_USER"),
		QbitPass:         os.Getenv("KUMO_QBIT_PASS"),
		QbitCategory:     env("KUMO_QBIT_CATEGORY", "kumo"),
		QbitPathMap:      os.Getenv("KUMO_QBIT_PATH_MAP"),
		QbitDelete:       env("KUMO_QBIT_DELETE", "true") == "true",
		ProwlarrURL:      os.Getenv("KUMO_PROWLARR_URL"),
		ProwlarrKey:      os.Getenv("KUMO_PROWLARR_KEY"),
		Metadata:         env("KUMO_METADATA", "cinemeta"),
		CinemetaURL:      env("KUMO_CINEMETA_URL", "https://v3-cinemeta.strem.io"),
		TMDBKey:          os.Getenv("KUMO_TMDB_KEY"),
		TMDBLang:         env("KUMO_TMDB_LANG", "pt-BR"),
		WikidataURL:      env("KUMO_WIKIDATA_URL", "https://www.wikidata.org/w/api.php"),
		FFprobe:          env("KUMO_FFPROBE", "ffprobe"),
		TorrentioURL:     os.Getenv("KUMO_TORRENTIO_URL"),
		TorzURL:          os.Getenv("KUMO_TORZ_URL"),
		DMM:              env("KUMO_DMM", "true") == "true",
		DMMRepo:          env("KUMO_DMM_REPO", "debridmediamanager/hashlists"),
	}
	durations := []struct {
		dst *time.Duration
		key string
		def string
	}{
		{&c.SearchInterval, "KUMO_SEARCH_INTERVAL", "1h"},
		{&c.PollInterval, "KUMO_POLL_INTERVAL", "20s"},
		{&c.RefreshInterval, "KUMO_REFRESH_INTERVAL", "12h"},
		{&c.DMMInterval, "KUMO_DMM_INTERVAL", "6h"},
		{&c.ProwlarrTimeout, "KUMO_PROWLARR_TIMEOUT", "20s"},
	}
	for _, d := range durations {
		v, err := time.ParseDuration(env(d.key, d.def))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.key, err)
		}
		*d.dst = v
	}
	// Ligado por padrão; KUMO_TORRENTIO=false desliga.
	if c.TorrentioURL == "" && env("KUMO_TORRENTIO", "true") == "true" {
		c.TorrentioURL = "https://torrentio.strem.fun"
	}
	// Ligado por padrão (instância pública do StremThru); KUMO_TORZ=false desliga.
	if c.TorzURL == "" && env("KUMO_TORZ", "true") == "true" {
		c.TorzURL = "https://stremthru.13377001.xyz"
	}
	switch c.Downloader {
	case "torbox":
		if c.TorBoxToken == "" {
			return nil, errors.New("KUMO_TORBOX_TOKEN é obrigatório (ou use KUMO_DOWNLOADER=qbittorrent)")
		}
	case "qbittorrent":
	default:
		return nil, errors.New("KUMO_DOWNLOADER deve ser torbox ou qbittorrent")
	}
	if c.Metadata == "tmdb" && c.TMDBKey == "" {
		return nil, errors.New("KUMO_METADATA=tmdb exige KUMO_TMDB_KEY")
	}
	return c, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
