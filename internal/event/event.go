// Package event defines the payload that every part of the lab agrees on.
package event

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Event is one fictional card purchase. ID is also the idempotency key.
type Event struct {
	ID          string `json:"id"`
	Account     string `json:"account"`
	AmountCents int64  `json:"amount_cents"`
	// AcceptedAt is set by the API, never by the caller.
	AcceptedAt time.Time `json:"accepted_at,omitzero"`
}

const maxIDLen = 64

// Validate reports the first problem that makes the event unusable.
func (e Event) Validate() error {
	switch {
	case e.ID == "" || len(e.ID) > maxIDLen:
		return errors.New("id must have 1 to 64 characters")
	case strings.ContainsFunc(e.ID, func(r rune) bool { return r <= ' ' || r > '~' }):
		return errors.New("id must be printable ASCII without spaces")
	case e.Account == "" || len(e.Account) > maxIDLen:
		return errors.New("account must have 1 to 64 characters")
	case e.AmountCents <= 0:
		return errors.New("amount_cents must be positive")
	}
	return nil
}

// Encode returns the JSON form used on the wire and in the queue.
func (e Event) Encode() ([]byte, error) { return json.Marshal(e) }

// Decode parses and validates an event taken from the queue.
func Decode(b []byte) (Event, error) {
	var e Event
	if err := json.Unmarshal(b, &e); err != nil {
		return Event{}, fmt.Errorf("decode event: %w", err)
	}
	return e, e.Validate()
}

// ID builds the id of the n-th event of a run. Verify relies on this shape to
// say exactly which events are missing.
func ID(run string, n int) string { return fmt.Sprintf("%s-%09d", run, n) }

// Seq is the inverse of ID.
func Seq(run, id string) (int, error) {
	rest, ok := strings.CutPrefix(id, run+"-")
	if !ok {
		return 0, fmt.Errorf("id %q does not belong to run %q", id, run)
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("id %q has no valid sequence", id)
	}
	return n, nil
}
