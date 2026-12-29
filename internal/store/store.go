// Package store is where an event stops being a message and becomes a fact.
// Each cloud gets one adapter, and every adapter must pass contract.Store.
package store

import (
	"context"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
)

// Store keeps at most one row per event id.
type Store interface {
	// Insert saves the batch and returns how many events were new. Events whose
	// id is already stored are ignored, which is what makes a redelivery harmless.
	Insert(ctx context.Context, batch []event.Event) (inserted int, err error)
}

// Row is what verify needs from each stored event.
type Row struct {
	ID          string
	AmountCents int64
	AcceptedAt  time.Time
	StoredAt    time.Time
}

// Scanner reads a run back. Rows come in any order, one call at a time.
type Scanner interface {
	Scan(ctx context.Context, prefix string, fn func(Row) error) error
}
