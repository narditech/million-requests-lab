package store

import (
	"context"
	"fmt"
	"hash/crc32"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/narditech/million-requests-lab/internal/event"
)

// Firestore is the Google Cloud adapter. The document name comes from the event
// id, so there is at most one document per event.
type Firestore struct {
	client     *firestore.Client
	collection *firestore.CollectionRef
}

// NewFirestore uses a collection, which exists as soon as it has a document.
func NewFirestore(client *firestore.Client, collection string) *Firestore {
	return &Firestore{client: client, collection: client.Collection(collection)}
}

type document struct {
	Account     string `firestore:"account"`
	AmountCents int64  `firestore:"amount_cents"`
	AcceptedUS  int64  `firestore:"accepted_us"`
	StoredUS    int64  `firestore:"stored_us"`
}

// Firestore keeps names in order and splits busy ranges slowly, and event ids
// grow. The first digit of a hash spreads them over this many ranges.
const ranges = 16

func docName(id string) string { return rangePrefix(crc32.ChecksumIEEE([]byte(id))%ranges) + id }

func rangePrefix(n uint32) string { return fmt.Sprintf("%x-", n) }

// Insert implements Store with one create per event, in parallel. Like the other
// cloud adapters, it tries every write even if another one fails.
func (f *Firestore) Insert(ctx context.Context, batch []event.Event) (int, error) {
	now := time.Now().UnixMicro()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var errs []error
	inserted := 0
	for _, e := range batch {
		wg.Go(func() {
			_, err := f.collection.Doc(docName(e.ID)).Create(ctx, document{e.Account, e.AmountCents, e.AcceptedAt.UnixMicro(), now})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				inserted++
			case status.Code(err) != codes.AlreadyExists:
				errs = append(errs, err)
			}
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		return inserted, fmt.Errorf("%d of %d writes failed, first: %w", len(errs), len(batch), errs[0])
	}
	return inserted, nil
}

// Scan implements Scanner. It reads one range after the other.
func (f *Firestore) Scan(ctx context.Context, prefix string, fn func(Row) error) error {
	for n := range uint32(ranges) {
		if err := f.scanRange(ctx, rangePrefix(n), prefix, fn); err != nil {
			return err
		}
	}
	return nil
}

func (f *Firestore) scanRange(ctx context.Context, inRange, prefix string, fn func(Row) error) error {
	const page = 5000 // one long query would be cut by the service
	q := f.collection.OrderBy(firestore.DocumentID, firestore.Asc).EndBefore(inRange + prefix + "\uf8ff").Limit(page)
	next := q.StartAt(inRange + prefix)
	for {
		snaps, err := next.Documents(ctx).GetAll()
		if err != nil {
			return err
		}
		for _, snap := range snaps {
			var d document
			if err := snap.DataTo(&d); err != nil {
				return err
			}
			id := strings.TrimPrefix(snap.Ref.ID, inRange)
			if err := fn(Row{id, d.AmountCents, time.UnixMicro(d.AcceptedUS), time.UnixMicro(d.StoredUS)}); err != nil {
				return err
			}
		}
		if len(snaps) < page {
			return nil
		}
		next = q.StartAfter(snaps[len(snaps)-1].Ref.ID)
	}
}
