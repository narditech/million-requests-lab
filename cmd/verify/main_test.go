package main

import (
	"context"
	"testing"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/load"
	"github.com/narditech/million-requests-lab/internal/store"
)

// slow has one row more at each read, up to a limit, and a read takes longer than idle.
type slow struct{ rows, limit int }

func (s *slow) Scan(_ context.Context, prefix string, fn func(store.Row) error) error {
	time.Sleep(3 * time.Millisecond)
	s.rows = min(s.rows+1, s.limit)
	now := time.Now()
	for n := range s.rows {
		if err := fn(store.Row{ID: event.ID("r", n), AmountCents: load.Amount(n), AcceptedAt: now, StoredAt: now}); err != nil {
			return err
		}
	}
	return nil
}

func TestDrain(t *testing.T) {
	const events = 5
	client := load.Result{UniqueEvents: events}
	client.Config.Run = "r"
	accepted := load.Accepted{1<<events - 1} // one bit per event
	for _, c := range []struct{ limit, lost int }{
		{events, 0}, // slow reads, but always something new
		{3, 2},      // stopped with two missing
	} {
		rep, err := drain(context.Background(), &slow{limit: c.limit}, client, accepted, time.Millisecond, 0)
		if err != nil || rep.Lost != c.lost {
			t.Errorf("limit %d: %d lost, want %d (%v)", c.limit, rep.Lost, c.lost, err)
		}
	}
}

func TestPause(t *testing.T) {
	const every, idle = 10 * time.Second, 3 * time.Minute
	for _, c := range []struct {
		lost int
		rate float64
		want time.Duration
	}{
		{100, 0, every},    // nothing stored yet
		{100, 1000, every}, // almost done
		{50_000, 1000, 55 * time.Second},
		{900_000, 100, 162 * time.Second}, // never past the moment to give up
	} {
		if got := pause(Report{Lost: c.lost, StoredPerSec: c.rate}, every, idle); got != c.want {
			t.Errorf("%d missing at %.0f/s: got %v, want %v", c.lost, c.rate, got, c.want)
		}
	}
}
