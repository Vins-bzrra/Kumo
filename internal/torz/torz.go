// Package torz consulta o addon StremThru Torz: um banco de torrents montado pelos usuários do StremThru
// (mais as hashlists do DMM e alguns indexadores). Além dos torrents, ele informa os idiomas das faixas de
// áudio e legenda lidos dos arquivos, em bandeiras.
//
// A consulta usa a loja "p2p", sem token: nenhuma credencial vai para a instância de terceiros.
package torz

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"kumo/internal/lang"
)

// Release é um torrent devolvido pelo Torz. O Torz não dá o nome do torrent, só o do arquivo de vídeo.
type Release struct {
	Title   string // nome do arquivo de vídeo
	Hash    string
	Size    int64 // do arquivo de vídeo
	Seeders int
	Source  string // grupo ou indexador de origem, quando informado
	Langs   lang.Langs
}

type Client struct {
	base string
	hc   *http.Client
}

// config é a configuração do addon na URL: loja p2p, sem token.
var config = base64.StdEncoding.EncodeToString([]byte(`{"stores":[{"c":"p2p","t":""}]}`))

func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), hc: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) Configured() bool { return c.base != "" }

func (c *Client) Movie(ctx context.Context, imdb string) ([]Release, error) {
	return c.streams(ctx, "/stream/movie/"+imdb+".json")
}

func (c *Client) Episode(ctx context.Context, imdb string, season, episode int) ([]Release, error) {
	return c.streams(ctx, fmt.Sprintf("/stream/series/%s:%d:%d.json", imdb, season, episode))
}

var (
	reHash    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reSeeders = regexp.MustCompile(`👤\s*(\d+)`)
	reSource  = regexp.MustCompile(`(?:⚙️|🔍)\s*([^\n⚙🔍]+)`)
	reFlag    = regexp.MustCompile(`[\x{1F1E6}-\x{1F1FF}]{2}`)
)

func (c *Client) streams(ctx context.Context, path string) ([]Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/stremio/torz/"+config+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kumo")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("torz: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("torz: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("torz: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Streams []stream `json:"streams"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("torz: resposta inválida: %w", err)
	}
	var list []Release
	for _, s := range out.Streams {
		if r, ok := s.release(); ok {
			list = append(list, r)
		}
	}
	return list, nil
}

type stream struct {
	InfoHash      string `json:"infoHash"`
	Description   string `json:"description"`
	BehaviorHints struct {
		Filename  string `json:"filename"`
		VideoSize int64  `json:"videoSize"`
	} `json:"behaviorHints"`
}

func (s stream) release() (Release, bool) {
	hash := strings.ToLower(strings.TrimSpace(s.InfoHash))
	name := strings.TrimSpace(s.BehaviorHints.Filename)
	if !reHash.MatchString(hash) || name == "" {
		return Release{}, false
	}
	r := Release{Title: name, Hash: hash, Size: s.BehaviorHints.VideoSize, Langs: Langs(s.Description)}
	if m := reSeeders.FindStringSubmatch(s.Description); m != nil {
		r.Seeders, _ = strconv.Atoi(m[1])
	}
	var src []string
	for _, m := range reSource.FindAllStringSubmatch(s.Description, -1) {
		if v := strings.TrimSpace(m[1]); v != "" {
			src = append(src, v)
		}
	}
	r.Source = strings.Join(src, " · ")
	return r, true
}

// flags traduz as bandeiras do Torz. Só português importa para o perfil; o resto vira "outro".
var flags = map[string]string{"🇧🇷": "pt-BR", "🇵🇹": "pt", "🇬🇧": "en", "🇺🇸": "en", "🇪🇸": "es", "🇲🇽": "es",
	"🇫🇷": "fr", "🇩🇪": "de", "🇮🇹": "it", "🇯🇵": "ja"}

// Langs lê as linhas "🎙️ bandeiras" (áudio) e "💬 bandeiras" (legendas) da descrição.
func Langs(desc string) lang.Langs {
	var l lang.Langs
	for _, line := range strings.Split(desc, "\n") {
		line = strings.TrimSpace(line)
		var dst *[]string
		switch {
		case strings.HasPrefix(line, "🎙"):
			dst, l.AudioFrom = &l.Audio, lang.FromTorz
		case strings.HasPrefix(line, "💬"):
			dst, l.SubsFrom = &l.Subs, lang.FromTorz
		default:
			continue
		}
		// Legendas da Amazon trazem dezenas de bandeiras: guarda cada idioma uma vez só, e os
		// desconhecidos viram um único "outro" no fim, para não poluir a tela.
		other := false
		for _, f := range reFlag.FindAllString(line, -1) {
			code, ok := flags[f]
			if !ok {
				other = true
			} else if !slices.Contains(*dst, code) {
				*dst = append(*dst, code)
			}
		}
		if other {
			*dst = append(*dst, "outro")
		}
	}
	return l
}
