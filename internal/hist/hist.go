// Package hist is a small fixed-memory latency histogram.
//
// Buckets are log-linear: each power of two is split in 64, so a reported
// quantile is at most about 1.6% above the true value. Every load generator
// goroutine owns one histogram and they are merged at the end.
package hist

import (
	"math"
	"math/bits"
	"time"
)

const (
	subBits = 6
	sub     = 1 << subBits
	buckets = sub * 40
)

// Hist counts durations in microseconds. The zero value is ready to use.
type Hist struct {
	counts [buckets]uint64
	n      uint64
	max    uint64
}

func index(us uint64) int {
	if us < sub {
		return int(us)
	}
	shift := bits.Len64(us) - subBits - 1
	return min((shift+1)*sub+int(us>>shift)-sub, buckets-1)
}

// upper is the largest value that falls in bucket i.
func upper(i int) uint64 {
	if i < sub {
		return uint64(i)
	}
	shift := i/sub - 1
	return uint64(i%sub+sub+1)<<shift - 1
}

// Record adds one observation.
func (h *Hist) Record(d time.Duration) {
	us := uint64(max(d.Microseconds(), 0))
	h.counts[index(us)]++
	h.n++
	h.max = max(h.max, us)
}

// Merge adds the observations of o.
func (h *Hist) Merge(o *Hist) {
	for i, c := range o.counts {
		h.counts[i] += c
	}
	h.n += o.n
	h.max = max(h.max, o.max)
}

// Count is the number of observations.
func (h *Hist) Count() uint64 { return h.n }

// Max is the exact largest observation, in microseconds resolution.
func (h *Hist) Max() time.Duration { return time.Duration(h.max) * time.Microsecond }

// Quantile returns the value below which a fraction q of observations fall.
func (h *Hist) Quantile(q float64) time.Duration {
	if h.n == 0 {
		return 0
	}
	rank := max(uint64(math.Ceil(q*float64(h.n))), 1)
	var seen uint64
	for i, c := range h.counts {
		if seen += c; seen >= rank {
			return time.Duration(min(upper(i), h.max)) * time.Microsecond
		}
	}
	return h.Max()
}
