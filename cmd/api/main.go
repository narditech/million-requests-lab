// Command api accepts events over HTTP.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/narditech/million-requests-lab/internal/api"
	"github.com/narditech/million-requests-lab/internal/backend"
	"github.com/narditech/million-requests-lab/internal/env"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mode := env.String("MODE", "queue")
	conns := env.Int("CONNS", 32)
	var sink api.Sink
	switch mode {
	case "queue":
		q, closeQueue, err := backend.Queue(ctx, "api", time.Minute, conns)
		if err != nil {
			return err
		}
		defer closeQueue()
		sink = api.ToQueue(q)
	case "direct":
		s, closeStore, err := backend.Store(ctx, conns)
		if err != nil {
			return err
		}
		defer closeStore()
		sink = api.ToStore(s)
	default:
		return errors.New("MODE must be queue or direct")
	}

	srv := &http.Server{
		Addr:              env.String("LISTEN", ":8080"),
		Handler:           api.RequireToken(os.Getenv("API_TOKEN"), api.Handler(sink, env.Duration("SINK_TIMEOUT", 5*time.Second))),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(grace)
	}()
	slog.Info("api listening", "addr", srv.Addr, "mode", mode, "conns", conns)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
