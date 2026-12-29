package load

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
)

func TestSeqCoversEveryEventAndRepeatsOnlyOnPurpose(t *testing.T) {
	for _, cfg := range []Config{{Requests: 1000}, {Requests: 1000, DupEvery: 2}, {Requests: 1003, DupEvery: 50}} {
		seen := map[int]int{}
		for r := range cfg.Requests {
			seen[cfg.seq(r)]++
		}
		if len(seen) != cfg.Unique() {
			t.Fatalf("%+v: %d events, want %d", cfg, len(seen), cfg.Unique())
		}
		twice := 0
		for n := range cfg.Unique() {
			if seen[n] == 0 || seen[n] > 2 {
				t.Fatalf("%+v: event %d sent %d times", cfg, n, seen[n])
			}
			twice += seen[n] - 1
		}
		if twice != cfg.Requests-cfg.Unique() {
			t.Fatalf("%+v: %d repeats", cfg, twice)
		}
	}
}

// A server that stops for 300 ms must hurt the requests that were due during
// the stop, not only the few that were already in flight.
func TestStallIsNotHidden(t *testing.T) {
	var gate sync.RWMutex
	var stalled sync.Once
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) > 200 {
			stalled.Do(func() {
				gate.Lock()
				time.Sleep(300 * time.Millisecond)
				gate.Unlock()
			})
		}
		gate.RLock()
		defer gate.RUnlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	res, _, err := Run(t.Context(), Config{URL: srv.URL, Run: "r", Requests: 1000, Rate: 1000, Conns: 4, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.FromSchedule.P95 < 100 {
		t.Errorf("p95 from schedule = %v ms, the stall was hidden", res.FromSchedule.P95)
	}
	if res.Service.P95 > 50 {
		t.Errorf("p95 of service time = %v ms, only 4 requests were in flight", res.Service.P95)
	}
}

func TestRetriesUseTheSameIDAndAreCounted(t *testing.T) {
	var mu sync.Mutex
	tries := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 1024)
		k, _ := r.Body.Read(buf)
		e, err := event.Decode(buf[:k])
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		tries[e.ID]++
		first := tries[e.ID] == 1
		mu.Unlock()
		if first {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	res, acc, err := Run(t.Context(), Config{URL: srv.URL, Run: "r", Requests: 100, Rate: 2000, Conns: 8, Retries: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 100 || res.Failed != 0 || res.Attempts != 200 || res.Outcomes["503"] != 100 {
		t.Fatalf("unexpected result %+v", res)
	}
	for n := range 100 {
		if !acc.Has(n) {
			t.Fatalf("event %d not marked as accepted", n)
		}
	}
}

func TestSelfTest(t *testing.T) {
	cfg := Config{URL: "unused", Run: "r", Requests: 1, Rate: 100, Conns: 16, Timeout: time.Second}
	if err := SelfTest(t.Context(), cfg); err != nil {
		t.Errorf("100/s should be easy: %v", err)
	}
	cfg.Rate = 5_000_000
	cfg.Conns = 1
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := SelfTest(ctx, cfg); err == nil {
		t.Error("5,000,000/s on one connection cannot be true")
	}
}

func TestTokenIsSentAndNotSaved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	res, _, err := Run(t.Context(), Config{URL: srv.URL, Run: "r", Requests: 10, Rate: 1000, Conns: 2, Timeout: time.Second, Token: "s3cret"})
	if err != nil || res.Accepted != 10 {
		t.Fatalf("accepted %d, %v", res.Accepted, err)
	}
	if text, _ := json.Marshal(res); strings.Contains(string(text), "s3cret") {
		t.Fatal("the token is in the results")
	}
}
