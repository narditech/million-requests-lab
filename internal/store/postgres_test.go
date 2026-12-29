package store_test

import (
	"os"
	"testing"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/store"
)

func TestPostgresContract(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	s, err := store.NewPostgres(t.Context(), url, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	contract.Store(t, s)
}
