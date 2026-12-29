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

	"github.com/narditech/million-requests-lab/internal/backend"
	"github.com/narditech/million-requests-lab/internal/env"
	"github.com/narditech/million-requests-lab/internal/ingest"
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
	s, closeStore, err := backend.Store(ctx, parallel)
	if err != nil {
		return err
	}
	defer closeStore()

	in := &ingest.Ingest{Store: s}
	var wg sync.WaitGroup
	for i := range parallel {
		q, closeQueue, err := backend.Queue(ctx, fmt.Sprintf("%s-%d", name, i), env.Duration("LEASE", 10*time.Second), 2)
		if err != nil {
			return err
		}
		defer closeQueue()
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
