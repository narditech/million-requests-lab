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
	"github.com/narditech/million-requests-lab/internal/env"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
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
		q, err := queue.NewRedis(ctx, env.String("REDIS_ADDR", "localhost:6379"), env.String("STREAM", "events"), "api", time.Minute, conns)
		if err != nil {
			return err
		}
		defer q.Close()
		sink = api.ToQueue(q)
	case "direct":
		s, err := store.NewPostgres(ctx, env.String("DATABASE_URL", "postgres://lab:lab@localhost:5432/lab"), int32(conns))
		if err != nil {
			return err
		}
		defer s.Close()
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
