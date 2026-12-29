package ingest

import (
	"context"
	"errors"
	"testing"

	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/queue"
)

type fake struct {
	got []event.Event
	err error
}

func (f *fake) Insert(_ context.Context, b []event.Event) (int, error) {
	f.got = append(f.got, b...)
	return len(b), f.err
}

var msgs = []queue.Message{
	{Body: []byte(`{"id":"r-1","account":"a","amount_cents":1}`)},
	{Body: []byte(`not json`)},
	{Body: []byte(`{"id":"r-2","account":"a","amount_cents":2}`)},
}

func TestInvalidMessageDoesNotBlockTheOthers(t *testing.T) {
	s := &fake{}
	i := &Ingest{Store: s}
	if err := i.Handle(t.Context(), msgs); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 2 || i.Delivered() != 3 || i.invalid.Load() != 1 {
		t.Fatalf("stored %d, delivered %d, invalid %d", len(s.got), i.Delivered(), i.invalid.Load())
	}
}

func TestStoreFailureKeepsTheBatchInTheQueue(t *testing.T) {
	i := &Ingest{Store: &fake{err: errors.New("down")}}
	if err := i.Handle(t.Context(), msgs); err == nil {
		t.Fatal("the error was swallowed, so the batch would be acknowledged and lost")
	}
}
