package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/narditech/million-requests-lab/internal/event"
)

// DynamoDB is the AWS adapter. The table has one string key, "id".
type DynamoDB struct {
	client *dynamodb.Client
	table  string
}

// NewDynamoDB uses a table that already exists.
func NewDynamoDB(client *dynamodb.Client, table string) *DynamoDB {
	return &DynamoDB{client: client, table: table}
}

// Insert implements Store with one conditional write per event, in parallel.
// Every write is tried even if another one fails, because the whole batch comes
// back in that case and the ones already stored are then ignored.
func (d *DynamoDB) Insert(ctx context.Context, batch []event.Event) (int, error) {
	now := time.Now()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var errs []error
	inserted := 0
	for _, e := range batch {
		wg.Go(func() {
			isNew, err := d.put(ctx, e, now)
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

func (d *DynamoDB) put(ctx context.Context, e event.Event, now time.Time) (isNew bool, err error) {
	num := func(n int64) types.AttributeValue {
		return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
	}
	_, err = d.client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           &d.table,
		ConditionExpression: aws.String("attribute_not_exists(id)"),
		Item: map[string]types.AttributeValue{
			"id":           &types.AttributeValueMemberS{Value: e.ID},
			"account":      &types.AttributeValueMemberS{Value: e.Account},
			"amount_cents": num(e.AmountCents),
			"accepted_us":  num(e.AcceptedAt.UnixMicro()),
			"stored_us":    num(now.UnixMicro()),
		},
	})
	var exists *types.ConditionalCheckFailedException
	if errors.As(err, &exists) {
		return false, nil
	}
	return err == nil, err
}

const segments = 8

// Scan implements Scanner. It reads the whole table, in parallel segments.
func (d *DynamoDB) Scan(ctx context.Context, prefix string, fn func(Row) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for s := range int32(segments) {
		wg.Go(func() {
			pages := dynamodb.NewScanPaginator(d.client, &dynamodb.ScanInput{
				TableName: &d.table, Segment: aws.Int32(s), TotalSegments: aws.Int32(segments),
				ConsistentRead:            aws.Bool(true),
				FilterExpression:          aws.String("begins_with(id, :p)"),
				ProjectionExpression:      aws.String("id, amount_cents, accepted_us, stored_us"),
				ExpressionAttributeValues: map[string]types.AttributeValue{":p": &types.AttributeValueMemberS{Value: prefix}},
			})
			for pages.HasMorePages() {
				page, err := pages.NextPage(ctx)
				if err == nil {
					mu.Lock()
					err = each(page.Items, fn)
					mu.Unlock()
				}
				if err != nil {
					cancel(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func each(items []map[string]types.AttributeValue, fn func(Row) error) error {
	for _, item := range items {
		id, ok := item["id"].(*types.AttributeValueMemberS)
		if !ok {
			return errors.New("item without id")
		}
		var n [3]int64
		for i, name := range []string{"amount_cents", "accepted_us", "stored_us"} {
			v, ok := item[name].(*types.AttributeValueMemberN)
			if !ok {
				return fmt.Errorf("item %s has no %s", id.Value, name)
			}
			var err error
			if n[i], err = strconv.ParseInt(v.Value, 10, 64); err != nil {
				return fmt.Errorf("item %s: %w", id.Value, err)
			}
		}
		if err := fn(Row{id.Value, n[0], time.UnixMicro(n[1]), time.UnixMicro(n[2])}); err != nil {
			return err
		}
	}
	return nil
}
