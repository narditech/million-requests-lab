// Command loadgen sends the load and writes what it measured.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/narditech/million-requests-lab/internal/load"
)

func main() {
	var cfg load.Config
	flag.StringVar(&cfg.URL, "url", "http://localhost:8080/v1/events", "endpoint, which must be yours")
	flag.StringVar(&cfg.Run, "run", time.Now().UTC().Format("20060102-150405"), "name of the run, a prefix of every event id")
	flag.IntVar(&cfg.Requests, "requests", 10_000, "requests to send, duplicates included")
	flag.Float64Var(&cfg.Rate, "rate", 500, "requests per second")
	flag.IntVar(&cfg.DupEvery, "dup-every", 50, "every n-th request repeats the previous event, 0 for none")
	flag.IntVar(&cfg.Conns, "connections", 256, "most requests in flight")
	flag.IntVar(&cfg.Retries, "retries", 5, "retries per request, with the same id")
	flag.DurationVar(&cfg.Timeout, "timeout", 10*time.Second, "limit for one attempt")
	selfTest := flag.Bool("selftest", true, "first check that this machine can send twice the rate")
	out := flag.String("out", "results", "directory for the output")
	flag.Parse()
	cfg.Token = os.Getenv("API_TOKEN")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *selfTest {
		if err := load.SelfTest(ctx, cfg); err != nil {
			slog.Error("self-test failed, so the run would measure the generator", "err", err)
			os.Exit(1)
		}
	}
	res, accepted, err := load.Run(ctx, cfg)
	if err != nil {
		slog.Error("run did not finish", "err", err)
		os.Exit(1)
	}
	if err := save(filepath.Join(*out, cfg.Run), res, accepted); err != nil {
		slog.Error("could not save the result", "err", err)
		os.Exit(1)
	}
	text, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(text))
}

func save(dir string, res load.Result, accepted load.Accepted) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	text, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "client.json"), append(text, '\n'), 0o644); err != nil {
		return err
	}
	bits, err := binary.Append(nil, binary.LittleEndian, []uint32(accepted))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "accepted.bin"), bits, 0o644)
}
