package queue_test

import (
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/queue"
)

// It takes the address of a local emulator on purpose, and uses fake keys, so
// it can never reach a real account.
func TestSQSContract(t *testing.T) {
	addr := os.Getenv("TEST_SQS_URL")
	if addr == "" {
		t.Skip("TEST_SQS_URL is not set")
	}
	cfg, err := config.LoadDefaultConfig(t.Context(), config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("fake", "fake", "")))
	if err != nil {
		t.Fatal(err)
	}
	client := sqs.NewFromConfig(cfg, func(o *sqs.Options) { o.BaseEndpoint = &addr })
	out, err := client.CreateQueue(t.Context(), &sqs.CreateQueueInput{
		QueueName:  aws.String("contract-" + time.Now().Format("150405000")),
		Attributes: map[string]string{"VisibilityTimeout": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	contract.Queue(t, queue.NewSQS(client, *out.QueueUrl))
}
