// Package contract holds the tests that every queue and store adapter must
// pass before its numbers can be compared with the others.
package contract

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

func batch(run string, from, to int) []event.Event {
	var out []event.Event
	for i := from; i < to; i++ {
		out = append(out, event.Event{ID: event.ID(run, i), Account: "a-1", AmountCents: 100, AcceptedAt: time.Now()})
	}
	return out
}

// Store checks that an event id is stored once, whatever the delivery does.
func Store(t *testing.T, s store.Store) {
	run := fmt.Sprintf("contract-%d", time.Now().UnixNano())
	insert := func(t *testing.T, b []event.Event, want int) {
		t.Helper()
		got, err := s.Insert(t.Context(), b)
		if err != nil || got != want {
			t.Fatalf("inserted %d, err %v, want %d", got, err, want)
		}
	}
	t.Run("new events are stored", func(t *testing.T) { insert(t, batch(run, 0, 10), 10) })
	t.Run("a redelivered batch adds nothing", func(t *testing.T) { insert(t, batch(run, 0, 10), 0) })
	t.Run("a partly new batch adds only the new part", func(t *testing.T) { insert(t, batch(run, 5, 15), 5) })
	t.Run("the same id twice in one batch counts once", func(t *testing.T) {
		b := batch(run, 20, 21)
		insert(t, append(b, b...), 1)
	})
	t.Run("concurrent copies of a batch add up to one", func(t *testing.T) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		total := 0
		for range 8 {
			wg.Go(func() {
				n, err := s.Insert(t.Context(), batch(run, 100, 200))
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				total += n
				mu.Unlock()
			})
		}
		wg.Wait()
		if total != 100 {
			t.Fatalf("inserted %d, want 100", total)
		}
	})
}

// Queue checks at-least-once delivery. It needs an empty queue whose lease is
// at most a few seconds.
func Queue(t *testing.T, q queue.Queue) {
	const n = 50
	for i := range n {
		if err := q.Publish(t.Context(), fmt.Appendf(nil, "m-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// The first delivery of each message fails. All of them must come back.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	tries, done := map[string]int{}, map[string]bool{}
	err := q.Consume(ctx, 10, func(_ context.Context, msgs []queue.Message) error {
		failed := false
		for _, m := range msgs {
			tries[string(m.Body)]++
			failed = failed || tries[string(m.Body)] == 1
		}
		if failed {
			return errors.New("simulated failure")
		}
		for _, m := range msgs {
			done[string(m.Body)] = true
		}
		if len(done) == n {
			cancel()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != n {
		t.Fatalf("handled %d of %d messages", len(done), n)
	}
}
