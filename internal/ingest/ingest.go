// Package ingest turns queue deliveries into stored events. The local worker
// and the cloud ones run this same code.
package ingest

import (
	"context"
	"log/slog"
	"sync/atomic"

	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

// Ingest stores batches and counts what happened to them.
type Ingest struct {
	Store                        store.Store
	delivered, inserted, invalid atomic.Int64
}

// Handle is a queue.Handler.
func (i *Ingest) Handle(ctx context.Context, msgs []queue.Message) error {
	events := make([]event.Event, 0, len(msgs))
	bad := 0
	for _, m := range msgs {
		e, err := event.Decode(m.Body)
		if err != nil {
			// The API validates, so this message came from somewhere else.
			// Trying again cannot fix it.
			slog.Error("invalid message dropped", "err", err)
			bad++
			continue
		}
		events = append(events, e)
	}
	// A shutdown must not cut a write that has already started.
	n, err := i.Store.Insert(context.WithoutCancel(ctx), events)
	if err != nil {
		return err
	}
	i.delivered.Add(int64(len(msgs)))
	i.inserted.Add(int64(n))
	i.invalid.Add(int64(bad))
	return nil
}

// Delivered is the number of messages handled so far.
func (i *Ingest) Delivered() int64 { return i.delivered.Load() }

// Log writes the counters.
func (i *Ingest) Log(msg string) {
	d, n, bad := i.delivered.Load(), i.inserted.Load(), i.invalid.Load()
	slog.Info(msg, "delivered", d, "inserted", n, "duplicates_ignored", d-n-bad, "invalid", bad)
}
