package hist

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestQuantilesStayWithinBucketError(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	var a, b, all Hist
	var raw []float64
	for i := range 200_000 {
		us := math.Exp(rng.NormFloat64()*1.5 + 7) // log-normal, around 1 ms
		d := time.Duration(us) * time.Microsecond
		raw = append(raw, float64(d.Microseconds()))
		if i%2 == 0 {
			a.Record(d)
		} else {
			b.Record(d)
		}
	}
	all.Merge(&a)
	all.Merge(&b)
	slices.Sort(raw)
	if all.Count() != uint64(len(raw)) {
		t.Fatalf("count = %d, want %d", all.Count(), len(raw))
	}
	for _, q := range []float64{0.5, 0.95, 0.99, 0.999} {
		want := raw[int(math.Ceil(q*float64(len(raw))))-1]
		got := float64(all.Quantile(q).Microseconds())
		if got < want || got > want*1.017+1 {
			t.Errorf("q%v = %v, want %v to %v", q, got, want, want*1.017)
		}
	}
	if got := float64(all.Max().Microseconds()); got != raw[len(raw)-1] {
		t.Errorf("max = %v, want %v", got, raw[len(raw)-1])
	}
}

func TestBucketsAreContiguous(t *testing.T) {
	for i := range buckets - 1 {
		if index(upper(i)) != i || index(upper(i)+1) != i+1 {
			t.Fatalf("bucket %d: upper %d is not on its edge", i, upper(i))
		}
	}
}

func TestEmpty(t *testing.T) {
	var h Hist
	if h.Quantile(0.99) != 0 || h.Max() != 0 {
		t.Fatal("an empty histogram must report zero")
	}
}
