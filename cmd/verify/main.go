// Command verify compares what the client was promised with what was stored.
// It fails if an accepted event is missing or has the wrong value.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/narditech/million-requests-lab/internal/backend"
	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/hist"
	"github.com/narditech/million-requests-lab/internal/load"
	"github.com/narditech/million-requests-lab/internal/store"
)

// Report is the server side of a run.
type Report struct {
	Run         string `json:"run"`
	Accepted    int    `json:"accepted_events"`
	Stored      int    `json:"stored_events"`
	Lost        int    `json:"accepted_but_not_stored"`
	Unpromised  int    `json:"stored_but_never_accepted"` // a timeout hid the answer; harmless
	StoredTwice int    `json:"stored_twice"`
	WrongAmount int    `json:"wrong_amount"`
	// Delay is the time from the 202 to the row being written.
	Delay load.Latency `json:"accepted_to_stored"`
	// DrainSeconds is how long storage kept working after the last 202.
	DrainSeconds float64 `json:"drain_seconds"`
	StoredPerSec float64 `json:"stored_per_second"`
}

func (r Report) ok() bool { return r.Lost == 0 && r.StoredTwice == 0 && r.WrongAmount == 0 }

func main() {
	dir := flag.String("dir", "", "directory of the run, such as results/my-run")
	idle := flag.Duration("idle", 30*time.Second, "give up when nothing new is stored for this long")
	every := flag.Duration("every", 2*time.Second, "shortest pause between reads; each one reads every row of the run")
	flag.Parse()
	rep, err := run(context.Background(), *dir, *idle, *every)
	if err != nil {
		slog.Error("verify failed", "err", err)
		os.Exit(2)
	}
	text, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(text))
	if err := os.WriteFile(filepath.Join(*dir, "server.json"), append(text, '\n'), 0o644); err != nil {
		slog.Error("could not save the report", "err", err)
		os.Exit(2)
	}
	if !rep.ok() {
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string, idle, every time.Duration) (Report, error) {
	text, err := os.ReadFile(filepath.Join(dir, "client.json"))
	if err != nil {
		return Report{}, err
	}
	var client load.Result
	if err := json.Unmarshal(text, &client); err != nil {
		return Report{}, err
	}
	bits, err := os.ReadFile(filepath.Join(dir, "accepted.bin"))
	if err != nil {
		return Report{}, err
	}
	accepted := load.NewAccepted(client.UniqueEvents)
	if err := binary.Read(bytes.NewReader(bits), binary.LittleEndian, []uint32(accepted)); err != nil {
		return Report{}, fmt.Errorf("read accepted.bin: %w", err)
	}

	db, closeDB, err := backend.Store(ctx, 2)
	if err != nil {
		return Report{}, err
	}
	defer closeDB()
	return drain(ctx, db, client, accepted, idle, every)
}

// drain polls until nothing is missing, or until storage has stopped moving.
func drain(ctx context.Context, db store.Scanner, client load.Result, accepted load.Accepted, idle, every time.Duration) (Report, error) {
	last, since := -1, time.Now()
	for {
		rep, err := compare(ctx, db, client, accepted)
		if err != nil {
			return Report{}, err
		}
		if rep.Lost == 0 {
			return rep, nil
		}
		// Look for progress before giving up: the pause and the read can take
		// longer than idle while events are still being stored.
		if rep.Stored != last {
			slog.Info("waiting for the queue to drain", "missing", rep.Lost)
			last, since = rep.Stored, time.Now()
		} else if time.Since(since) > idle {
			return rep, nil
		}
		time.Sleep(pause(rep, every, idle))
	}
}

// pause waits until the rest should be stored, at the rate seen so far. A read of
// every row costs money in most clouds, so a long queue is not read again and again.
func pause(rep Report, every, idle time.Duration) time.Duration {
	if rep.StoredPerSec <= 0 {
		return every
	}
	rest := time.Duration(1.1 * float64(rep.Lost) / rep.StoredPerSec * float64(time.Second))
	return max(every, min(rest, idle*9/10))
}

func compare(ctx context.Context, db store.Scanner, client load.Result, accepted load.Accepted) (Report, error) {
	rep := Report{Run: client.Config.Run}
	seen := make([]bool, client.UniqueEvents)
	var delay hist.Hist
	var firstStored, lastStored, lastAccepted time.Time
	err := db.Scan(ctx, client.Config.Run+"-", func(r store.Row) error {
		n, err := event.Seq(client.Config.Run, r.ID)
		if err != nil {
			return err
		}
		if n >= len(seen) {
			return fmt.Errorf("event %s was never sent", r.ID)
		}
		rep.Stored++
		if seen[n] {
			rep.StoredTwice++
		}
		seen[n] = true
		if r.AmountCents != load.Amount(n) {
			rep.WrongAmount++
		}
		delay.Record(r.StoredAt.Sub(r.AcceptedAt))
		if firstStored.IsZero() || r.StoredAt.Before(firstStored) {
			firstStored = r.StoredAt
		}
		if r.StoredAt.After(lastStored) {
			lastStored = r.StoredAt
		}
		if r.AcceptedAt.After(lastAccepted) {
			lastAccepted = r.AcceptedAt
		}
		return nil
	})
	if err != nil {
		return rep, err
	}
	for n, stored := range seen {
		switch promised := accepted.Has(n); {
		case promised && stored:
			rep.Accepted++
		case promised:
			rep.Accepted++
			rep.Lost++
		case stored:
			rep.Unpromised++
		}
	}
	rep.Delay = load.Summarize(&delay)
	rep.DrainSeconds = max(lastStored.Sub(lastAccepted).Seconds(), 0)
	if d := lastStored.Sub(firstStored).Seconds(); d > 0 {
		rep.StoredPerSec = float64(rep.Stored) / d
	}
	return rep, nil
}
