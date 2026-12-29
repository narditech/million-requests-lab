package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/narditech/million-requests-lab/internal/event"
)

// Cosmos is the Azure adapter, on Cosmos DB for NoSQL. The container is
// partitioned by /id, so "one row per id" holds in the whole container.
type Cosmos struct{ container *azcosmos.ContainerClient }

// NewCosmos uses a container that already exists.
func NewCosmos(container *azcosmos.ContainerClient) *Cosmos { return &Cosmos{container: container} }

type item struct {
	ID          string `json:"id"`
	Account     string `json:"account,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	AcceptedUS  int64  `json:"accepted_us"`
	StoredUS    int64  `json:"stored_us"`
}

// Insert implements Store with one create per event, in parallel. Like the
// DynamoDB adapter, it tries every write even if another one fails.
func (c *Cosmos) Insert(ctx context.Context, batch []event.Event) (int, error) {
	now := time.Now()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var errs []error
	inserted := 0
	for _, e := range batch {
		wg.Go(func() {
			isNew, err := c.create(ctx, e, now)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			} else if isNew {
				inserted++
			}
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		return inserted, fmt.Errorf("%d of %d writes failed, first: %w", len(errs), len(batch), errs[0])
	}
	return inserted, nil
}

func (c *Cosmos) create(ctx context.Context, e event.Event, now time.Time) (isNew bool, err error) {
	body, err := json.Marshal(item{e.ID, e.Account, e.AmountCents, e.AcceptedAt.UnixMicro(), now.UnixMicro()})
	if err != nil {
		return false, err
	}
	_, err = c.container.CreateItem(ctx, azcosmos.NewPartitionKeyString(e.ID), body, nil)
	var res *azcore.ResponseError
	if errors.As(err, &res) && res.StatusCode == http.StatusConflict {
		return false, nil
	}
	return err == nil, err
}

// Scan implements Scanner. It reads the whole container.
func (c *Cosmos) Scan(ctx context.Context, prefix string, fn func(Row) error) error {
	pages := c.container.NewQueryItemsPager(
		"SELECT c.id, c.amount_cents, c.accepted_us, c.stored_us FROM c WHERE STARTSWITH(c.id, @p)",
		azcosmos.NewPartitionKey(), // empty: every partition
		&azcosmos.QueryOptions{PageSizeHint: 1000, QueryParameters: []azcosmos.QueryParameter{{Name: "@p", Value: prefix}}})
	for pages.More() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, raw := range page.Items {
			var i item
			if err := json.Unmarshal(raw, &i); err != nil {
				return err
			}
			if err := fn(Row{i.ID, i.AmountCents, time.UnixMicro(i.AcceptedUS), time.UnixMicro(i.StoredUS)}); err != nil {
				return err
			}
		}
	}
	return nil
}
