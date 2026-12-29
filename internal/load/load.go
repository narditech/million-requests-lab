// Package load is an open-loop HTTP load generator.
//
// Every request has a time at which it should be sent, fixed before the run
// starts. Latency is counted from that time, not from the moment a connection
// was free. If the server stalls, the requests that should have been sent
// during the stall are late, and their wait shows up in the percentiles. A
// closed loop would hide it (this is known as coordinated omission).
package load

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/hist"
)

// Config describes one run.
type Config struct {
	URL      string        `json:"url"`
	Run      string        `json:"run"`
	Requests int           `json:"requests"`
	Rate     float64       `json:"rate_per_second"`
	DupEvery int           `json:"dup_every"` // every n-th request repeats the previous event; 0 means never
	Conns    int           `json:"connections"`
	Retries  int           `json:"retries"`
	Timeout  time.Duration `json:"timeout_ns"`
	// Token is sent as a bearer token, and never written to the results.
	Token string `json:"-"`
	tls   *tls.Config
	// warm opens every connection before the clock starts. Only the self-test does it.
	warm bool
}

// Validate reports the first setting that makes no sense.
func (c Config) Validate() error {
	switch {
	case c.Run == "":
		return fmt.Errorf("run is empty")
	case c.Requests < 1 || c.Rate <= 0 || c.Conns < 1 || c.Timeout <= 0:
		return fmt.Errorf("requests, rate, connections and timeout must be positive")
	case c.DupEvery == 1 || c.DupEvery < 0 || c.Retries < 0:
		return fmt.Errorf("dup-every must be 0 or at least 2, and retries cannot be negative")
	}
	return nil
}

// Unique is how many different events the run sends.
func (c Config) Unique() int {
	if c.DupEvery == 0 {
		return c.Requests
	}
	return c.Requests - c.Requests/c.DupEvery
}

// seq maps a request to the event it carries.
func (c Config) seq(req int) int {
	if c.DupEvery == 0 {
		return req
	}
	if (req+1)%c.DupEvery == 0 {
		req-- // the deliberate duplicate, sent right after the original
	}
	return req - req/c.DupEvery
}

// Amount is the value of the n-th event. Verify recomputes it.
func Amount(n int) int64 { return 100 + int64(n%9900) }

// Accepted remembers which events were answered with 202.
type Accepted []uint32

// NewAccepted makes room for n events.
func NewAccepted(n int) Accepted { return make(Accepted, (n+31)/32) }

func (a Accepted) set(n int) { atomic.OrUint32(&a[n/32], 1<<(n%32)) }

// Has reports whether event n was accepted.
func (a Accepted) Has(n int) bool { return n/32 < len(a) && a[n/32]&(1<<(n%32)) != 0 }

// Latency summarizes a histogram in milliseconds.
type Latency struct {
	P50  float64 `json:"p50_ms"`
	P95  float64 `json:"p95_ms"`
	P99  float64 `json:"p99_ms"`
	P999 float64 `json:"p999_ms"`
	Max  float64 `json:"max_ms"`
}

// Summarize reads the percentiles that the lab reports.
func Summarize(h *hist.Hist) Latency {
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	return Latency{ms(h.Quantile(.5)), ms(h.Quantile(.95)), ms(h.Quantile(.99)), ms(h.Quantile(.999)), ms(h.Max())}
}

// Result is what one run measured, seen from the client.
type Result struct {
	Config       Config         `json:"config"`
	StartedAt    time.Time      `json:"started_at"`
	Seconds      float64        `json:"seconds"`
	AchievedRate float64        `json:"achieved_rate_per_second"`
	UniqueEvents int            `json:"unique_events"`
	Attempts     int64          `json:"attempts"` // requests plus retries
	Accepted     int64          `json:"accepted_requests"`
	Failed       int64          `json:"failed_requests"` // not accepted after every retry
	Outcomes     map[string]int `json:"outcomes_per_attempt"`
	// FromSchedule counts from the moment each request was due. Use this one.
	FromSchedule Latency `json:"latency_from_schedule"`
	// Service counts one attempt, from the moment it was really sent.
	Service Latency `json:"latency_service_time"`
}

type client struct {
	due, service hist.Hist
	outcomes     map[string]int
	attempts     int64
	accepted     int64
	failed       int64
}

// Run sends the load and blocks until every request has a final answer.
func Run(ctx context.Context, cfg Config) (Result, Accepted, error) {
	if err := cfg.Validate(); err != nil {
		return Result{}, nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // never measure a proxy by accident
	// HTTP/2 would put every request on a few connections, and then Conns would
	// not be the limit of requests in flight.
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	transport.TLSClientConfig = cfg.tls
	transport.MaxIdleConns, transport.MaxIdleConnsPerHost, transport.MaxConnsPerHost = cfg.Conns, cfg.Conns, cfg.Conns
	hc := &http.Client{Transport: transport, Timeout: cfg.Timeout}
	defer transport.CloseIdleConnections()

	if cfg.warm {
		var opened sync.WaitGroup
		for range cfg.Conns {
			opened.Go(func() { _, _ = post(ctx, hc, cfg, nil) })
		}
		opened.Wait()
	}
	accepted := NewAccepted(cfg.Unique())
	clients := make([]*client, cfg.Conns)
	interval := float64(time.Second) / cfg.Rate
	start := time.Now().Add(200 * time.Millisecond)
	var next atomic.Int64
	var wg sync.WaitGroup
	for i := range clients {
		c := &client{outcomes: map[string]int{}}
		clients[i] = c
		wg.Go(func() {
			for ctx.Err() == nil {
				req := int(next.Add(1)) - 1
				if req >= cfg.Requests {
					return
				}
				due := start.Add(time.Duration(float64(req) * interval))
				time.Sleep(time.Until(due))
				c.send(ctx, hc, cfg, cfg.seq(req), due, accepted)
			}
		})
	}
	wg.Wait()

	res := Result{Config: cfg, StartedAt: start.UTC(), Seconds: time.Since(start).Seconds(),
		UniqueEvents: cfg.Unique(), Outcomes: map[string]int{}}
	var due, service hist.Hist
	for _, c := range clients {
		due.Merge(&c.due)
		service.Merge(&c.service)
		res.Attempts += c.attempts
		res.Accepted += c.accepted
		res.Failed += c.failed
		for k, v := range c.outcomes {
			res.Outcomes[k] += v
		}
	}
	res.AchievedRate = float64(due.Count()) / res.Seconds
	res.FromSchedule, res.Service = Summarize(&due), Summarize(&service)
	return res, accepted, ctx.Err()
}

func (c *client) send(ctx context.Context, hc *http.Client, cfg Config, n int, due time.Time, accepted Accepted) {
	body, _ := event.Event{ID: event.ID(cfg.Run, n), Account: "acct-" + strconv.Itoa(n%1000), AmountCents: Amount(n)}.Encode()
	for try := 0; ; try++ {
		sent := time.Now()
		status, err := post(ctx, hc, cfg, body)
		c.service.Record(time.Since(sent))
		c.attempts++
		switch {
		case err != nil:
			c.outcomes["network error or timeout"]++
		default:
			c.outcomes[strconv.Itoa(status)]++
		}
		if err == nil && status == http.StatusAccepted {
			accepted.set(n)
			c.accepted++
			break
		}
		retryable := err != nil || status == http.StatusTooManyRequests || status >= 500
		if !retryable || try == cfg.Retries || ctx.Err() != nil {
			c.failed++
			break
		}
		// Exponential backoff with full jitter: 0 to 100 ms, 0 to 200 ms, ...
		time.Sleep(rand.N(100 * time.Millisecond << min(try, 6)))
	}
	c.due.Record(time.Since(due))
}

func post(ctx context.Context, hc *http.Client, cfg Config, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	res, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	return res.StatusCode, err
}
