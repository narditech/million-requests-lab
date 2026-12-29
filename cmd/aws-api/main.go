// Command aws-api is the HTTP edge as a Lambda function behind a function URL.
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/narditech/million-requests-lab/internal/api"
	"github.com/narditech/million-requests-lab/internal/lambdahttp"
	"github.com/narditech/million-requests-lab/internal/queue"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	token, url := os.Getenv("API_TOKEN"), os.Getenv("QUEUE_URL")
	if token == "" || url == "" {
		// The function URL is on the internet, so there is no open mode here.
		slog.Error("API_TOKEN and QUEUE_URL are required")
		os.Exit(1)
	}
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		slog.Error("no aws configuration", "err", err)
		os.Exit(1)
	}
	// One line per new environment, which is how cold starts are counted.
	slog.Info("cold start", "function", "api")
	sink := api.ToQueue(queue.NewSQS(sqs.NewFromConfig(cfg), url))
	lambda.Start(lambdahttp.Wrap(api.RequireToken(token, api.Handler(sink, 4*time.Second))))
}
