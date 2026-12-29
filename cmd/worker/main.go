// Command worker moves events from the queue to the store.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/narditech/million-requests-lab/internal/env"
	"github.com/narditech/million-requests-lab/internal/ingest"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("worker stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	name := env.String("WORKER_NAME", "worker")
	parallel, size := env.Int("PARALLEL", 4), env.Int("BATCH", 100)
	s, err := store.NewPostgres(ctx, env.String("DATABASE_URL", "postgres://lab:lab@localhost:5432/lab"), int32(parallel))
	if err != nil {
		return err
	}
	defer s.Close()

	in := &ingest.Ingest{Store: s}
	var wg sync.WaitGroup
	for i := range parallel {
		q, err := queue.NewRedis(ctx, env.String("REDIS_ADDR", "localhost:6379"), env.String("STREAM", "events"),
			fmt.Sprintf("%s-%d", name, i), env.Duration("LEASE", 10*time.Second), 2)
		if err != nil {
			return err
		}
		defer q.Close()
		wg.Go(func() { _ = q.Consume(ctx, size, in.Handle) })
	}
	slog.Info("worker consuming", "name", name, "parallel", parallel, "batch", size)

	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for last := int64(-1); ; {
		select {
		case <-ctx.Done():
			wg.Wait()
			in.Log("final")
			return nil
		case <-tick.C:
			if d := in.Delivered(); d != last {
				in.Log("progress")
				last = d
			}
		}
	}
}
