// Package probe lê as faixas de áudio e legenda de um vídeo com o ffprobe, local ou por HTTP.
// Por HTTP o ffprobe só baixa o cabeçalho do arquivo (alguns MB), não o vídeo inteiro.
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"kumo/internal/lang"
)

type Track struct {
	Lang    string `json:"lang"`
	Title   string `json:"title,omitempty"`
	Codec   string `json:"codec"`
	Default bool   `json:"default,omitempty"`
	Forced  bool   `json:"forced,omitempty"`
}

type Info struct {
	Video    string  `json:"video"` // codec e resolução
	Audio    []Track `json:"audio"`
	Subs     []Track `json:"subs"`
	Duration float64 `json:"duration"`
}

// Langs resume as faixas como idiomas confirmados.
func (i *Info) Langs() lang.Langs {
	l := lang.Langs{AudioFrom: lang.FromProbe, SubsFrom: lang.FromProbe, Audio: []string{}, Subs: []string{}}
	add := func(dst *[]string, c string) {
		for _, x := range *dst {
			if x == c {
				return
			}
		}
		*dst = append(*dst, c)
	}
	for _, t := range i.Audio {
		add(&l.Audio, t.Lang)
	}
	for _, t := range i.Subs {
		add(&l.Subs, t.Lang)
	}
	return l
}

type Prober struct{ bin string }

func New(bin string) *Prober { return &Prober{bin: bin} }

// Available diz se o ffprobe está instalado.
func (p *Prober) Available() bool {
	_, err := exec.LookPath(p.bin)
	return err == nil
}

var ErrMissing = errors.New("ffprobe não está instalado")

// Run analisa um arquivo local ou uma URL.
func (p *Prober) Run(ctx context.Context, target string) (*Info, error) {
	if !p.Available() {
		return nil, ErrMissing
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	args := []string{"-v", "error", "-show_streams", "-show_format", "-of", "json"}
	if strings.HasPrefix(target, "http") {
		// Pouca análise: basta o cabeçalho do MKV/MP4 para saber as faixas.
		args = append(args, "-probesize", "10M", "-analyzeduration", "0", "-rw_timeout", "30000000")
	}
	out, err := exec.CommandContext(ctx, p.bin, append(args, target)...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("ffprobe: %s", lastLine(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	return Parse(out)
}

type raw struct {
	Streams []struct {
		CodecType   string            `json:"codec_type"`
		CodecName   string            `json:"codec_name"`
		Width       int               `json:"width"`
		Height      int               `json:"height"`
		Channels    int               `json:"channels"`
		Tags        map[string]string `json:"tags"`
		Disposition map[string]int    `json:"disposition"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// Parse interpreta a saída JSON do ffprobe.
func Parse(b []byte) (*Info, error) {
	var r raw
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("ffprobe: resposta inválida: %w", err)
	}
	info := &Info{Audio: []Track{}, Subs: []Track{}}
	fmt.Sscan(r.Format.Duration, &info.Duration)
	for _, s := range r.Streams {
		tag := func(k string) string {
			for kk, v := range s.Tags {
				if strings.EqualFold(kk, k) {
					return v
				}
			}
			return ""
		}
		t := Track{Lang: lang.Code(tag("language"), tag("title")), Title: tag("title"), Codec: s.CodecName,
			Default: s.Disposition["default"] == 1, Forced: s.Disposition["forced"] == 1}
		switch s.CodecType {
		case "video":
			if s.Disposition["attached_pic"] == 1 || info.Video != "" {
				continue
			}
			info.Video = fmt.Sprintf("%s %dx%d", s.CodecName, s.Width, s.Height)
		case "audio":
			if s.Channels > 0 {
				t.Codec = fmt.Sprintf("%s %dch", s.CodecName, s.Channels)
			}
			info.Audio = append(info.Audio, t)
		case "subtitle":
			info.Subs = append(info.Subs, t)
		}
	}
	return info, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
