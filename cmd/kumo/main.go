package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"kumo/internal/config"
	"kumo/internal/engine"
	"kumo/internal/store"
	"kumo/internal/web"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("encerrando", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	for _, dir := range []string{filepath.Dir(cfg.DBPath), cfg.Staging} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	en := engine.New(cfg, st, log)
	go en.Run(ctx)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           web.New(st, en, log, cfg.Password).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	status := en.Status()
	log.Info("kumo ouvindo", "addr", cfg.Addr, "series", cfg.Series, "filmes", cfg.Movies,
		"metadados", status.Metadata, "prowlarr", status.Prowlarr, "ffprobe", status.FFprobe)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
