package store_test

import (
	"os"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/store"
)

// It takes the address of the Cosmos DB emulator on purpose, and uses the public
// key that every emulator has, so it can never reach a real account.
func TestCosmosContract(t *testing.T) {
	addr := os.Getenv("TEST_COSMOS_URL")
	if addr == "" {
		t.Skip("TEST_COSMOS_URL is not set")
	}
	key, err := azcosmos.NewKeyCredential("C2y6yDjf5/R+ob0N8A7Cgv30VRDJIWEHLM+4QDU5DE2nQ9nDuVTqobD4b8mGGyPMbIZnqyMsEcaGQy67XIw/Jw==")
	if err != nil {
		t.Fatal(err)
	}
	client, err := azcosmos.NewClientWithKey(addr, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "contract-" + time.Now().Format("150405000000")
	if _, err := client.CreateDatabase(t.Context(), azcosmos.DatabaseProperties{ID: name}, nil); err != nil {
		t.Fatal(err)
	}
	db, err := client.NewDatabase(name)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.CreateContainer(t.Context(), azcosmos.ContainerProperties{
		ID: "events", PartitionKeyDefinition: azcosmos.PartitionKeyDefinition{Paths: []string{"/id"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if other := os.Getenv("COSMOS_CREATE"); other != "" {
		createLab(t, client, other)
	}
	container, err := db.NewContainer("events")
	if err != nil {
		t.Fatal(err)
	}
	s := store.NewCosmos(container)
	contract.Store(t, s)

	t.Run("scan reads back every row of one run", func(t *testing.T) {
		at := time.Now().Truncate(time.Microsecond)
		var batch []event.Event
		for i := range 2500 { // more than one page
			batch = append(batch, event.Event{ID: event.ID("scan", i), Account: "a", AmountCents: int64(i + 1), AcceptedAt: at})
		}
		for len(batch) > 0 {
			n := min(100, len(batch))
			if _, err := s.Insert(t.Context(), batch[:n]); err != nil {
				t.Fatal(err)
			}
			batch = batch[n:]
		}
		seen := map[int]bool{}
		err := s.Scan(t.Context(), "scan-", func(r store.Row) error {
			n, err := event.Seq("scan", r.ID)
			if err != nil || r.AmountCents != int64(n+1) || !r.AcceptedAt.Equal(at) || r.StoredAt.Before(at) {
				t.Errorf("bad row %+v, %v", r, err)
			}
			seen[n] = true
			return nil
		})
		if err != nil || len(seen) != 2500 {
			t.Fatalf("read %d rows, %v", len(seen), err)
		}
	})
}

// createLab makes the database that infra/azure/test-local.sh uses next.
func createLab(t *testing.T, client *azcosmos.Client, name string) {
	t.Helper()
	if _, err := client.CreateDatabase(t.Context(), azcosmos.DatabaseProperties{ID: name}, nil); err != nil {
		t.Fatal(err)
	}
	db, err := client.NewDatabase(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateContainer(t.Context(), azcosmos.ContainerProperties{ID: "events",
		PartitionKeyDefinition: azcosmos.PartitionKeyDefinition{Paths: []string{"/id"}},
		IndexingPolicy: &azcosmos.IndexingPolicy{Automatic: true, IndexingMode: azcosmos.IndexingModeConsistent,
			ExcludedPaths: []azcosmos.ExcludedPath{{Path: "/*"}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
}
