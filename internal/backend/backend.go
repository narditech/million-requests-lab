// Package backend opens the queue and the store that the environment names.
// The API, the worker and verify share it, so the same programs run on this
// machine, on Azure and on Google Cloud. AWS Lambda has its own programs.
package backend

import (
	"context"
	"os"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/pubsub/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/narditech/million-requests-lab/internal/env"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

// Queue opens Service Bus when SERVICEBUS_NAMESPACE is set, Pub/Sub when
// PUBSUB_PROJECT is set, and Redis otherwise. In the cloud the lease is a setting
// of the queue, and the one given here is not used.
func Queue(ctx context.Context, consumer string, lease time.Duration, conns int) (queue.Queue, func(), error) {
	if ns := os.Getenv("SERVICEBUS_NAMESPACE"); ns != "" {
		cred, err := azidentity.NewDefaultAzureCredential(nil)
		if err != nil {
			return nil, nil, err
		}
		client, err := azservicebus.NewClient(ns, cred, nil)
		if err != nil {
			return nil, nil, err
		}
		q, err := queue.NewServiceBus(client, env.String("SERVICEBUS_QUEUE", "events"), env.Int("SENDERS", 4))
		if err != nil {
			return nil, nil, err
		}
		return q, func() { _ = q.Close() }, nil
	}
	if project := os.Getenv("PUBSUB_PROJECT"); project != "" {
		client, err := pubsub.NewClient(ctx, project)
		if err != nil {
			return nil, nil, err
		}
		q := queue.NewPubSub(client, env.String("PUBSUB_TOPIC", "events"), env.String("PUBSUB_SUBSCRIPTION", "events"))
		return q, func() { q.Close(); _ = client.Close() }, nil
	}
	q, err := queue.NewRedis(ctx, env.String("REDIS_ADDR", "localhost:6379"), env.String("STREAM", "events"), consumer, lease, conns)
	if err != nil {
		return nil, nil, err
	}
	return q, func() { _ = q.Close() }, nil
}

// DB is a store that can also be read back.
type DB interface {
	store.Store
	store.Scanner
}

// Store opens Cosmos DB when COSMOS_ENDPOINT is set, Firestore when
// FIRESTORE_PROJECT is set, DynamoDB when TABLE_NAME is set, and PostgreSQL
// otherwise.
func Store(ctx context.Context, conns int) (DB, func(), error) {
	if endpoint := os.Getenv("COSMOS_ENDPOINT"); endpoint != "" {
		client, err := cosmos(endpoint)
		if err != nil {
			return nil, nil, err
		}
		c, err := client.NewContainer(env.String("COSMOS_DATABASE", "lab"), env.String("COSMOS_CONTAINER", "events"))
		if err != nil {
			return nil, nil, err
		}
		return store.NewCosmos(c), func() {}, nil
	}
	if project := os.Getenv("FIRESTORE_PROJECT"); project != "" {
		client, err := firestore.NewClient(ctx, project)
		if err != nil {
			return nil, nil, err
		}
		return store.NewFirestore(client, env.String("FIRESTORE_COLLECTION", "events")), func() { _ = client.Close() }, nil
	}
	if table := os.Getenv("TABLE_NAME"); table != "" {
		cfg, err := config.LoadDefaultConfig(ctx)
		if err != nil {
			return nil, nil, err
		}
		return store.NewDynamoDB(dynamodb.NewFromConfig(cfg), table), func() {}, nil
	}
	db, err := store.NewPostgres(ctx, env.String("DATABASE_URL", "postgres://lab:lab@localhost:5432/lab"), int32(conns))
	if err != nil {
		return nil, nil, err
	}
	return db, db.Close, nil
}

func cosmos(endpoint string) (*azcosmos.Client, error) {
	opts := &azcosmos.ClientOptions{}
	// A serverless container answers 429 above its limit and says how long to
	// wait. Waiting here is better than giving the whole batch back.
	opts.Retry = policy.RetryOptions{MaxRetries: 9}
	// Only the emulator uses a key. The account in the cloud refuses keys.
	if key := os.Getenv("COSMOS_KEY"); key != "" {
		cred, err := azcosmos.NewKeyCredential(key)
		if err != nil {
			return nil, err
		}
		return azcosmos.NewClientWithKey(endpoint, cred, opts)
	}
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, err
	}
	return azcosmos.NewClient(endpoint, cred, opts)
}
