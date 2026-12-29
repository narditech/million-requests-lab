package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/narditech/million-requests-lab/internal/event"
)

func TestHandler(t *testing.T) {
	const ok = `{"id":"r-1","account":"a-1","amount_cents":100}`
	tests := []struct {
		name, body string
		sinkErr    error
		status     int
		stored     int
	}{
		{"accepted", ok, nil, 202, 1},
		{"sink down", ok, errors.New("down"), 503, 1},
		{"not json", `{`, nil, 400, 0},
		{"no id", `{"account":"a-1","amount_cents":100}`, nil, 422, 0},
		{"id with space", `{"id":"r 1","account":"a-1","amount_cents":100}`, nil, 422, 0},
		{"zero amount", `{"id":"r-1","account":"a-1"}`, nil, 422, 0},
		{"too big", `{"id":"` + strings.Repeat("x", maxBody) + `"}`, nil, 413, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []event.Event
			h := Handler(func(_ context.Context, e event.Event) error {
				got = append(got, e)
				return tt.sinkErr
			}, time.Second)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/events", strings.NewReader(tt.body)))
			if rec.Code != tt.status || len(got) != tt.stored {
				t.Fatalf("status %d with %d events, want %d with %d", rec.Code, len(got), tt.status, tt.stored)
			}
			if len(got) == 1 && got[0].AcceptedAt.IsZero() {
				t.Error("accepted_at was not set")
			}
		})
	}
}

func TestCallerCannotSetAcceptedAt(t *testing.T) {
	var got event.Event
	h := Handler(func(_ context.Context, e event.Event) error { got = e; return nil }, time.Second)
	body := `{"id":"r-1","account":"a-1","amount_cents":1,"accepted_at":"2001-01-01T00:00:00Z"}`
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/events", strings.NewReader(body)))
	if time.Since(got.AcceptedAt) > time.Minute {
		t.Fatalf("accepted_at = %v, want now", got.AcceptedAt)
	}
}

func TestRequireToken(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	for _, tt := range []struct {
		token, header string
		status        int
	}{
		{"", "", 202}, {"s3cret", "Bearer s3cret", 202}, {"s3cret", "Bearer other", 401}, {"s3cret", "s3cret", 401}, {"s3cret", "", 401},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/events", nil)
		req.Header.Set("Authorization", tt.header)
		rec := httptest.NewRecorder()
		RequireToken(tt.token, next).ServeHTTP(rec, req)
		if rec.Code != tt.status {
			t.Errorf("token %q, header %q: status %d, want %d", tt.token, tt.header, rec.Code, tt.status)
		}
	}
}
