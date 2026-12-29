package store_test

import (
	"os"
	"testing"
	"time"

	"cloud.google.com/go/firestore"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/store"
)

// The client goes to the emulator and sends no credentials when
// FIRESTORE_EMULATOR_HOST is set, so this test never reaches a real account.
func TestFirestoreContract(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is not set")
	}
	client, err := firestore.NewClient(t.Context(), "lab-test")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	s := store.NewFirestore(client, "contract-"+time.Now().Format("150405.000000"))
	contract.Store(t, s)

	t.Run("scan reads back every row of one run", func(t *testing.T) {
		at := time.Now().Truncate(time.Microsecond)
		var batch []event.Event
		for i := range 1500 {
			batch = append(batch, event.Event{ID: event.ID("scan", i), Account: "a", AmountCents: int64(i + 1), AcceptedAt: at})
		}
		batch = append(batch, event.Event{ID: event.ID("scan2", 1), Account: "a", AmountCents: 1, AcceptedAt: at})
		if n, err := s.Insert(t.Context(), batch); err != nil || n != len(batch) {
			t.Fatalf("inserted %d, err %v", n, err)
		}
		seen := map[string]bool{}
		err := s.Scan(t.Context(), "scan-", func(r store.Row) error {
			seq, err := event.Seq("scan", r.ID)
			if err != nil || r.AmountCents != int64(seq+1) || !r.AcceptedAt.Equal(at) || r.StoredAt.Before(at) || seen[r.ID] {
				t.Fatalf("wrong row %+v, err %v", r, err)
			}
			seen[r.ID] = true
			return nil
		})
		if err != nil || len(seen) != 1500 {
			t.Fatalf("read %d rows, err %v", len(seen), err)
		}
	})
}
