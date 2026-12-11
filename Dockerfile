FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /kumo ./cmd/kumo

FROM alpine:3.21
# ffprobe (do pacote ffmpeg) lê as faixas de áudio e legenda dos vídeos.
RUN apk add --no-cache ca-certificates tzdata ffmpeg
COPY --from=build /kumo /usr/local/bin/kumo
# Volume novo herda o dono da pasta da imagem; sem isso /config nasce como root.
RUN mkdir -p /config && chown 1000:1000 /config
USER 1000:1000
EXPOSE 8787
VOLUME /config
ENTRYPOINT ["/usr/local/bin/kumo"]
