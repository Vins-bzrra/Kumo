<div align="center">

# ☁️ Kumo

**Filmes e séries em português, do lançamento à sua biblioteca, sem você levantar um dedo.**

Um gerenciador de mídia leve, feito para quem quer conteúdo **dublado ou legendado em PT-BR** chegando sozinho no Jellyfin, Plex ou Emby.

`Go` · `SQLite` · `um único binário` · `interface web` · `Docker` · `GPL-3.0`

</div>

---

## ✨ O que é o Kumo

Kumo (雲, "nuvem" em japonês) acompanha os filmes e as séries que você escolheu, procura os lançamentos em várias fontes, escolhe o melhor release segundo as **suas** regras e entrega o arquivo já renomeado e organizado na pasta da sua biblioteca.

A diferença está no idioma. Em vez de confiar só no nome do release, o Kumo **abre o arquivo com o ffprobe e lê as faixas de áudio e legenda de verdade**. Se você pediu dublado e veio só em inglês, ele recusa, bloqueia aquele release e vai atrás de outro.

### Destaques

- 🇧🇷 **Pensado para o público brasileiro**: entende `DUBLADO`, `NACIONAL`, `DUAL`, `1ª Temporada`, `Completa` e busca também pelo título brasileiro.
- 🎧 **Idioma conferido no arquivo**, não adivinhado pelo nome.
- 🔎 **Várias fontes de busca, prontas para usar**: Torrentio, StremThru Torz e as hashlists públicas do Debrid Media Manager, além do seu Prowlarr, se você tiver um.
- ⚡ **Dois jeitos de baixar**: pela [TorBox](https://torbox.app) (debrid, com cache instantâneo) ou pelo seu próprio [qBittorrent](https://www.qbittorrent.org).
- 📺 **Séries em exibição**: monitora os episódios novos assim que vão ao ar.
- 🎛️ **Perfis de qualidade**: resolução, codec, origem, tamanho, termos obrigatórios, preferidos e proibidos.
- 🧲 **Magnet colado à mão**: o Kumo descobre de qual título é e cuida do resto.
- 📁 **Organização no padrão do Jellyfin**, com as legendas `.srt` ao lado do vídeo.

## 🙏 Inspiração: Sonarr

O Kumo não nasceu do nada. Ele segue as ideias do **[Sonarr](https://github.com/Sonarr/Sonarr)**, o projeto de código aberto que popularizou essa forma de cuidar de uma biblioteca: monitorar séries, buscar episódios nos indexadores, aplicar perfis de qualidade e importar tudo organizado, sem intervenção manual. Junto com o Radarr, o Prowlarr e o resto da família *arr, ele é a base de muitos servidores de mídia caseiros pelo mundo.

O Kumo é uma releitura **enxuta e escrita do zero em Go**, focada no português e em serviços de debrid. Se você precisa de algo mais completo, com anos de estrada e uma comunidade enorme, **vale muito conhecer o Sonarr**: o projeto é maduro, bem documentado e merece uma estrela.

## ⚙️ Como funciona

1. **Adicionar**: busca no Cinemeta (público, sem chave) ou no TMDB. Todo título é guardado pelo **IMDb id**, que é o que identifica o filme ou a série nos indexadores. Séries guardam todas as temporadas e episódios com a data de exibição.
2. **Busca** (a cada hora, nos itens monitorados), em várias fontes. As três primeiras funcionam **sem configurar nada**; o Prowlarr é opcional:
   - **Torrentio**: o addon público do Stremio, que reúne vários sites de torrent, inclusive brasileiros. Busca pelo IMDb id.
   - **StremThru Torz**: outro catálogo público de torrents por IMDb id, numa instância pública do StremThru.
   - **Hashlists do DMM**, locais: o Kumo importa as listas públicas do [repositório do DMM](https://github.com/debridmediamanager/hashlists) para o SQLite (busca por texto, FTS5) e atualiza a cada 6 h, só com as listas novas. Nada é pedido ao servidor do DMM; listas que só apontam para ele (`hashlist#id=…`) são ignoradas. São releases quase sempre internacionais e sem seeders: valem pelo cache da TorBox, e pouco ajudam com o qBittorrent.
   - **Prowlarr** (opcional), ao vivo: pelo IMDb id (`{ImdbId:tt…}{Season:1}{Episode:2}`) e pelo nome, em todos os indexadores cadastrados nele. Vale a pena para usar indexadores que as fontes acima não cobrem (trackers privados, sites brasileiros específicos) e para ter **seeders atualizados**, já que os números do Torrentio e do Torz podem estar velhos e as hashlists do DMM nem os trazem. Com o qBittorrent, que depende de seeders, ele faz mais diferença.
   - **Banco local**: todo release que já casou com o título fica guardado por IMDb id e episódios. A busca seguinte já começa com eles, mesmo com o indexador fora do ar.

   Cada release é interpretado (`internal/parser`): título, ano, `S01E02`, `S01E01-E03`, `1x02`, `S01`, `S01-S03`, `1ª Temporada`, `Completa`, resolução, codec, origem, HDR.
3. **Casamento** (`internal/rules`): o IMDb id informado pelo indexador vence o nome; sem ele, o título precisa bater com algum nome do item (sem acento e sem pontuação). Filmes conferem o ano (±1).
4. **Cache** (só com a TorBox): o Kumo pergunta à TorBox quais releases já estão em cache. Esses baixam na hora, ignoram seeders e valem mais pontos. Com o qBittorrent não há cache: todo release depende de seeders.
5. **Idioma** (`internal/lang`, `internal/probe`), do mais para o menos confiável:
   - **ffprobe antes de baixar** (só com a TorBox; confirmado, verde): o Kumo abre o release em cache na TorBox e lê as faixas de áudio e legenda do arquivo pela rede (só o cabeçalho, poucos MB). O resultado fica guardado pelo hash. Na busca automática isso acontece sozinho (até 3 por busca); na busca interativa, pelo botão **Conferir** e também ao clicar em **Baixar**: se o ffprobe recusar o idioma, o Kumo pergunta antes de baixar. Fora do cache não há o que ler antes, e vale o nome (provável).
   - **arquivos do torrent** (confirmado para legenda): um `.srt` com `pt-BR`, `por` ou `Portuguese` no nome.
   - **nome do release** (provável, amarelo): `DUBLADO`, `NACIONAL`, `DUAL` → áudio em português; `LEGENDADO`, `PT-BR` solto → legenda. É heurística: `DUAL` quase sempre é português + original em releases brasileiros, mas nada garante.
   - **depois do download** (TorBox e qBittorrent): o arquivo baixado sempre é lido pelo ffprobe. Com o qBittorrent, essa é a conferência que garante o idioma. No modo "Recusar sem português", um arquivo sem o idioma exigido não é importado, o release é bloqueado e a próxima busca procura outro.
6. **Perfil**: exigir dublado, dublado ou legendado, ou qualquer idioma; preferir dublado; só idioma confirmado; resoluções aceitas em ordem; codec e origem preferidos; CAM/TS recusados; tamanho por arquivo; termos obrigatórios, preferidos e proibidos. Existe um perfil padrão, e cada item pode ter o seu.
7. **Download → biblioteca**: o release vai para o cliente escolhido. Com a **TorBox**, o Kumo baixa da nuvem só os vídeos pedidos (com retomada); com o **qBittorrent**, espera o torrent terminar e pega os arquivos direto do disco (hardlink, sem ocupar espaço a mais). Junto vão as legendas `.srt` em português e inglês, e tudo é movido para:
   - `/filmes/Título (Ano) [imdbid-tt…]/Título (Ano) [1080p DUB].mkv` (+ `.pt-BR.srt`)
   - `/series/Título (Ano) [imdbid-tt…]/Season 01/Título (Ano) - S01E02 [1080p].mkv`
8. **Magnet direto**: "Colar magnet" manda o link para a TorBox ou para o qBittorrent. Sem escolher o título, o Kumo tenta identificar pelo nome do magnet (`dn`) entre os itens da biblioteca.
9. **Arquivos**: reler a pasta, ler as faixas de um arquivo com o ffprobe, apagar um arquivo ou a pasta inteira (só dentro da pasta do item).

## 🚀 Começando

Com Docker é o caminho mais curto:

1. Edite os caminhos em `volumes` do [`docker-compose.yml`](docker-compose.yml) para as pastas da sua máquina.
2. Crie um `kumo.env` ao lado dele com as suas chaves (esse arquivo já está no `.gitignore`):
   ```env
   KUMO_TORBOX_TOKEN=seu-token
   ```
   Para usar o qBittorrent, descomente as linhas `KUMO_DOWNLOADER` e `KUMO_QBIT_*` no compose e coloque `KUMO_QBIT_PASS` no `kumo.env` no lugar do token da TorBox.
3. Suba o Kumo:
   ```bash
   docker compose up -d --build
   ```
4. Abra o Kumo em `http://localhost:8787`, adicione um filme ou uma série e pronto. As buscas já usam Torrentio, Torz e as hashlists do DMM.

**Opcional: Prowlarr.** Se quiser seus próprios indexadores, suba também o Prowlarr, que fica no profile `prowlarr` do compose (`docker compose --profile prowlarr up -d`), abra `http://localhost:9696`, cadastre os indexadores e coloque a API Key (Settings → General) no `kumo.env` como `KUMO_PROWLARR_KEY=...`. Depois, `docker compose up -d kumo`. Sem a chave, o Kumo ignora o Prowlarr.

## Configuração (variáveis de ambiente)

| Variável | Padrão | |
|---|---|---|
| `KUMO_DOWNLOADER` | `torbox` | `torbox` ou `qbittorrent` (veja abaixo) |
| `KUMO_TORBOX_TOKEN` | `TORBOXARR_TORBOX_API_TOKEN` | token da API TorBox (obrigatório com `KUMO_DOWNLOADER=torbox`) |
| `KUMO_QBIT_URL` | `http://localhost:8080` | WebUI do qBittorrent |
| `KUMO_QBIT_USER` / `KUMO_QBIT_PASS` | — | login da WebUI (vazio se ela libera sem senha para a rede local) |
| `KUMO_QBIT_CATEGORY` | `kumo` | categoria dos torrents enviados pelo Kumo |
| `KUMO_QBIT_PATH_MAP` | — | `caminho no qBittorrent=caminho no Kumo`, quando os dois montam a pasta de downloads em lugares diferentes (ex.: `/downloads=/mnt/qbit`) |
| `KUMO_QBIT_DELETE` | `true` | apaga o torrent **e os arquivos** do qBittorrent depois de importar; `false` continua semeando |
| `KUMO_TORRENTIO` / `KUMO_TORRENTIO_URL` | `true` / instância pública | `false` desliga o Torrentio; a URL troca a instância |
| `KUMO_TORZ` / `KUMO_TORZ_URL` | `true` / instância pública do StremThru | `false` desliga o Torz; a URL aponta para outra instância do StremThru |
| `KUMO_PROWLARR_URL` / `KUMO_PROWLARR_KEY` | — | opcional: Prowlarr e a API Key dele (Settings → General). Sem os dois, o Prowlarr fica de fora |
| `KUMO_PROWLARR_TIMEOUT` | `20s` | espera máxima pelo Prowlarr em cada busca |
| `KUMO_SERIES` / `KUMO_MOVIES` | `/series` / `/filmes` | raízes das bibliotecas |
| `KUMO_STAGING` | `/downloads/kumo` | downloads em andamento (mesmo disco da biblioteca = move instantâneo) |
| `KUMO_METADATA` | `cinemeta` | `tmdb` usa o TMDB (títulos em português); exige `KUMO_TMDB_KEY` |
| `KUMO_TMDB_KEY` / `KUMO_TMDB_LANG` | — / `pt-BR` | API Key curta ou Read Access Token. Mesmo com `KUMO_METADATA=cinemeta`, a chave é usada para buscar o **título brasileiro** e os alternativos do Brasil, que é como os releases nacionais são nomeados ("Jogos.Vorazes.A.Esperança.O.Final…"). Sem ela, só o Wikidata, que muitas vezes traz o nome de Portugal |
| `KUMO_WIKIDATA_URL` | API do Wikidata | títulos em português sem chave |
| `KUMO_FFPROBE` | `ffprobe` | já vem na imagem Docker |
| `KUMO_DB` | `/config/kumo.db` | |
| `KUMO_ADDR` | `:8787` | |
| `KUMO_PASSWORD` | — | se definido, pede senha (basic auth) |
| `KUMO_SEARCH_INTERVAL` / `POLL_INTERVAL` / `REFRESH_INTERVAL` | `1h` / `20s` / `12h` | |
| `KUMO_TORBOX_DELETE` | `true` | apaga o torrent da TorBox depois de importar |
| `KUMO_DMM` / `KUMO_DMM_INTERVAL` | `true` / `6h` | importa as hashlists do DMM e de quanto em quanto tempo procura listas novas |
| `KUMO_DMM_REPO` | `debridmediamanager/hashlists` | repositório do GitHub com as hashlists |

### Usando o qBittorrent no lugar da TorBox

Com `KUMO_DOWNLOADER=qbittorrent` o Kumo manda os torrents para a WebUI do qBittorrent (categoria `kumo`) e, quando terminam, pega os arquivos direto do disco: cria um hardlink no staging (ou copia, se for outro disco), confere com o ffprobe e importa. O Kumo precisa **enxergar a pasta de downloads do qBittorrent**; se os caminhos diferem entre os containers, use `KUMO_QBIT_PATH_MAP`. Para o import ser instantâneo, deixe downloads, staging e biblioteca no mesmo disco.

O que muda em relação à TorBox:
- **Sem cache**: todo release depende de seeders (vale o "Mínimo de seeders" do perfil) e as opções "Só o que está em cache" e "Conferir antes de baixar" somem.
- **Idioma só depois do download**: o ffprobe roda no arquivo baixado. Se o idioma não bate, o release é recusado, bloqueado e apagado, e a próxima busca tenta outro. Em série em exibição com perfil **Dublado**, essa conferência é sempre estrita (no lugar da espera por confirmação que a TorBox permite).

## 🛠️ Desenvolvimento

Não precisa ter Go instalado; os testes rodam num container:

```bash
docker run --rm -v "$PWD":/src -v gomod:/go/pkg/mod -w /src golang:1.24 go test ./...
```

## 💛 Agradecimentos

- [Sonarr](https://github.com/Sonarr/Sonarr) e a família *arr, pela ideia e pelo caminho aberto.
- [Prowlarr](https://github.com/Prowlarr/Prowlarr), que reúne os indexadores.
- [Debrid Media Manager](https://github.com/debridmediamanager/debrid-media-manager), pelas hashlists públicas.
- [Torrentio](https://torrentio.strem.fun) e [StremThru](https://github.com/MunifTanjim/stremthru), pelas fontes extras.
- [Cinemeta](https://v3-cinemeta.strem.io), [TMDB](https://www.themoviedb.org) e [Wikidata](https://www.wikidata.org), pelos metadados.
- [FFmpeg](https://ffmpeg.org), cujo ffprobe lê o idioma dos arquivos.

## 📜 Licença

O Kumo é software livre, distribuído sob a [GNU General Public License v3.0](LICENSE), a mesma licença do Sonarr. Você pode usar, estudar, modificar e redistribuir o código à vontade. Se distribuir uma versão modificada, ela também precisa ser publicada com o código aberto e sob a GPL-3.0.

> O Kumo só automatiza a busca e a organização. Use-o com conteúdo que você tem o direito de baixar.
