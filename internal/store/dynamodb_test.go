package store_test

import (
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/event"
	"github.com/narditech/million-requests-lab/internal/store"
)

// It takes the address of DynamoDB Local on purpose, and uses fake keys, so it
// can never reach a real account.
func TestDynamoDBContract(t *testing.T) {
	addr := os.Getenv("TEST_DYNAMODB_URL")
	if addr == "" {
		t.Skip("TEST_DYNAMODB_URL is not set")
	}
	cfg, err := config.LoadDefaultConfig(t.Context(), config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("fake", "fake", "")))
	if err != nil {
		t.Fatal(err)
	}
	client := dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) { o.BaseEndpoint = &addr })
	table := "contract-" + time.Now().Format("150405.000000")
	_, err = client.CreateTable(t.Context(), &dynamodb.CreateTableInput{
		TableName: &table, BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String("id"), AttributeType: types.ScalarAttributeTypeS}},
		KeySchema:            []types.KeySchemaElement{{AttributeName: aws.String("id"), KeyType: types.KeyTypeHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := store.NewDynamoDB(client, table)
	contract.Store(t, s)

	t.Run("scan reads back every row of one run", func(t *testing.T) {
		at := time.Now().Truncate(time.Microsecond)
		var batch []event.Event
		for i := range 250 {
			batch = append(batch, event.Event{ID: event.ID("scan", i), Account: "a", AmountCents: int64(i + 1), AcceptedAt: at})
		}
		if _, err := s.Insert(t.Context(), batch); err != nil {
			t.Fatal(err)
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
		if err != nil || len(seen) != 250 {
			t.Fatalf("read %d rows, %v", len(seen), err)
		}
	})
}
