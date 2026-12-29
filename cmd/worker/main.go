// Command worker moves events from the queue to the store.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/narditech/million-requests-lab/internal/env"
	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("worker stopped", "err", err)
		os.Exit(1)
	}
}

type counters struct{ delivered, inserted, invalid atomic.Int64 }

func (c *counters) log(msg string) {
	d, i, bad := c.delivered.Load(), c.inserted.Load(), c.invalid.Load()
	slog.Info(msg, "delivered", d, "inserted", i, "duplicates_ignored", d-i-bad, "invalid", bad)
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

	var c counters
	handle := func(ctx context.Context, msgs []queue.Message) error {
		events := make([]event.Event, 0, len(msgs))
		bad := 0
		for _, m := range msgs {
			e, err := event.Decode(m.Body)
			if err != nil {
				// The API validates, so this is a foreign message. Retrying
				// cannot fix it. A cloud adapter would use a dead-letter queue.
				slog.Error("invalid message dropped", "err", err)
				bad++
				continue
			}
			events = append(events, e)
		}
		// A shutdown must not cut a write that has already started.
		n, err := s.Insert(context.WithoutCancel(ctx), events)
		if err != nil {
			return err
		}
		c.delivered.Add(int64(len(msgs)))
		c.inserted.Add(int64(n))
		c.invalid.Add(int64(bad))
		return nil
	}

	var wg sync.WaitGroup
	for i := range parallel {
		q, err := queue.NewRedis(ctx, env.String("REDIS_ADDR", "localhost:6379"), env.String("STREAM", "events"),
			fmt.Sprintf("%s-%d", name, i), env.Duration("LEASE", 10*time.Second), 2)
		if err != nil {
			return err
		}
		defer q.Close()
		wg.Go(func() { _ = q.Consume(ctx, size, handle) })
	}
	slog.Info("worker consuming", "name", name, "parallel", parallel, "batch", size)

	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for last := int64(-1); ; {
		select {
		case <-ctx.Done():
			wg.Wait()
			c.log("final")
			return nil
		case <-tick.C:
			if d := c.delivered.Load(); d != last {
				c.log("progress")
				last = d
			}
		}
	}
}
