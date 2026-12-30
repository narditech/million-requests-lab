package main

import (
	"testing"
	"time"
)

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
