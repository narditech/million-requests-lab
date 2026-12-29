// Package store is where an event stops being a message and becomes a fact.
// Each cloud gets one adapter, and every adapter must pass contract.Store.
package store

import (
	"context"

	"github.com/narditech/million-requests-lab/internal/event"
)

// Store keeps at most one row per event id.
type Store interface {
	// Insert saves the batch and returns how many events were new. Events whose
	// id is already stored are ignored, which is what makes a redelivery harmless.
	Insert(ctx context.Context, batch []event.Event) (inserted int, err error)
}
