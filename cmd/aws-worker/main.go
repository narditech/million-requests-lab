// Command aws-worker stores the events of an SQS trigger in DynamoDB.
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/narditech/million-requests-lab/internal/ingest"
	"github.com/narditech/million-requests-lab/internal/queue"
	"github.com/narditech/million-requests-lab/internal/store"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	table := os.Getenv("TABLE_NAME")
	if table == "" {
		slog.Error("TABLE_NAME is required")
		os.Exit(1)
	}
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		slog.Error("no aws configuration", "err", err)
		os.Exit(1)
	}
	slog.Info("cold start", "function", "worker")
	in := &ingest.Ingest{Store: store.NewDynamoDB(dynamodb.NewFromConfig(cfg), table)}
	lambda.Start(func(ctx context.Context, e events.SQSEvent) error {
		msgs := make([]queue.Message, len(e.Records))
		for i, r := range e.Records {
			msgs[i] = queue.Message{Body: []byte(r.Body)}
		}
		// An error leaves the whole batch in the queue. What was already stored
		// is ignored when it comes back.
		return in.Handle(ctx, msgs)
	})
}
