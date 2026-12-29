// Package api is the HTTP edge. It runs in one of two modes, so that the same
// load can be sent to both and compared.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

// Sink takes responsibility for an event. When it returns nil the caller is
// told the event is safe.
type Sink func(ctx context.Context, e event.Event) error

// ToQueue answers after the queue has the event. A worker stores it later.
func ToQueue(q queue.Queue) Sink {
	return func(ctx context.Context, e event.Event) error {
		body, err := e.Encode()
		if err != nil {
			return err
		}
		return q.Publish(ctx, body)
	}
}

// ToStore answers after the database has the event.
func ToStore(s store.Store) Sink {
	return func(ctx context.Context, e event.Event) error {
		_, err := s.Insert(ctx, []event.Event{e})
		return err
	}
}

// RequireToken rejects callers that do not send the shared secret. An empty
// token turns the check off, which is only for a stack that nobody else can
// reach.
func RequireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := sha256.Sum256([]byte("Bearer " + token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			reply(w, http.StatusUnauthorized, "missing or wrong token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

const maxBody = 4 << 10

// Handler serves POST /v1/events and GET /healthz.
func Handler(sink Sink, timeout time.Duration) http.Handler {
	var failures atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /v1/events", func(w http.ResponseWriter, r *http.Request) {
		var e event.Event
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&e); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				reply(w, http.StatusRequestEntityTooLarge, "body is too large")
				return
			}
			reply(w, http.StatusBadRequest, "body is not a valid event")
			return
		}
		if err := e.Validate(); err != nil {
			reply(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		e.AcceptedAt = time.Now().UTC()
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		if err := sink(ctx, e); err != nil {
			// The event may or may not have been saved. The caller retries with
			// the same id, so either way it ends up stored once.
			if n := failures.Add(1); n == 1 || n%1000 == 0 {
				slog.Warn("event not accepted", "failures", n, "err", err)
			}
			w.Header().Set("Retry-After", "1")
			reply(w, http.StatusServiceUnavailable, "try again with the same id")
			return
		}
		reply(w, http.StatusAccepted, "")
	})
	return mux
}

func reply(w http.ResponseWriter, status int, problem string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if problem == "" {
		_, _ = w.Write([]byte(`{"status":"accepted"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"error": problem})
}
