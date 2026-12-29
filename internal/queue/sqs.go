package queue

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// SQS is the AWS adapter, on a standard queue.
//
// In the cloud only Publish runs: the Lambda trigger reads the queue. Consume
// exists so that the contract tests can prove the at-least-once behavior.
type SQS struct {
	client *sqs.Client
	url    string
}

// NewSQS uses a queue that already exists.
func NewSQS(client *sqs.Client, url string) *SQS { return &SQS{client: client, url: url} }

// Publish returns nil after SQS has stored the message.
func (q *SQS) Publish(ctx context.Context, body []byte) error {
	_, err := q.client.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: &q.url, MessageBody: aws.String(string(body))})
	return err
}

// Consume implements Queue. SQS never returns more than 10 messages at once.
func (q *SQS) Consume(ctx context.Context, size int, h Handler) error {
	for ctx.Err() == nil {
		out, err := q.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl: &q.url, MaxNumberOfMessages: int32(min(size, 10)), WaitTimeSeconds: 1,
		})
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("read failed", "err", err)
				sleep(ctx, 200*time.Millisecond)
			}
			continue
		}
		if len(out.Messages) == 0 {
			continue
		}
		batch := make([]Message, 0, len(out.Messages))
		done := make([]types.DeleteMessageBatchRequestEntry, 0, len(out.Messages))
		for i, m := range out.Messages {
			batch = append(batch, Message{Body: []byte(aws.ToString(m.Body))})
			done = append(done, types.DeleteMessageBatchRequestEntry{Id: aws.String(strconv.Itoa(i)), ReceiptHandle: m.ReceiptHandle})
		}
		if err := h(ctx, batch); err != nil {
			slog.Warn("batch not acknowledged, it will come back", "size", len(batch), "err", err)
			continue
		}
		if err := q.ack(context.WithoutCancel(ctx), done); err != nil {
			slog.Warn("acknowledge failed", "size", len(done), "err", err)
		}
	}
	return nil
}

func (q *SQS) ack(ctx context.Context, done []types.DeleteMessageBatchRequestEntry) error {
	out, err := q.client.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{QueueUrl: &q.url, Entries: done})
	if err != nil {
		return err
	}
	if len(out.Failed) > 0 {
		return fmt.Errorf("%d messages were not deleted", len(out.Failed))
	}
	return nil
}
