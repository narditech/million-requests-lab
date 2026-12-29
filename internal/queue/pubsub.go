package queue

import (
	"context"
	"log/slog"
	"time"

	"cloud.google.com/go/pubsub/v2"
	vkit "cloud.google.com/go/pubsub/v2/apiv1"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
)

// PubSub is the Google Cloud adapter, on one topic and one subscription. The
// lease is the acknowledgement deadline of the subscription.
type PubSub struct {
	publisher    *pubsub.Publisher
	subscriber   *vkit.SubscriptionAdminClient
	subscription string // projects/<project>/subscriptions/<name>
}

// NewPubSub uses a topic and a subscription that already exist. Consume pulls
// batches itself, because the streaming client delivers one message at a time.
func NewPubSub(client *pubsub.Client, topic, subscription string) *PubSub {
	p := client.Publisher(topic)
	// Each caller waits for the answer, so a batch should not wait to be full.
	p.PublishSettings.DelayThreshold = time.Millisecond
	return &PubSub{
		publisher:    p,
		subscriber:   client.SubscriptionAdminClient,
		subscription: "projects/" + client.Project() + "/subscriptions/" + subscription,
	}
}

// Close sends what is still in memory.
func (q *PubSub) Close() { q.publisher.Stop() }

// Publish returns nil after Pub/Sub has stored the message.
func (q *PubSub) Publish(ctx context.Context, body []byte) error {
	_, err := q.publisher.Publish(ctx, &pubsub.Message{Data: body}).Get(ctx)
	return err
}

// Consume implements Queue.
func (q *PubSub) Consume(ctx context.Context, size int, h Handler) error {
	for ctx.Err() == nil {
		// The service answers when it has something, or empty after a while.
		res, err := q.subscriber.Pull(ctx, &pubsubpb.PullRequest{Subscription: q.subscription, MaxMessages: int32(size)})
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("read failed", "err", err)
				sleep(ctx, 200*time.Millisecond)
			}
			continue
		}
		if len(res.ReceivedMessages) == 0 {
			continue
		}
		batch := make([]Message, 0, len(res.ReceivedMessages))
		ids := make([]string, 0, len(res.ReceivedMessages))
		for _, m := range res.ReceivedMessages {
			batch = append(batch, Message{Body: m.Message.Data})
			ids = append(ids, m.AckId)
		}
		q.settle(ctx, ids, h(ctx, batch))
	}
	return nil
}

// settle answers for the whole batch. A deadline of zero gives it back at once.
// If the answer is lost, the messages come back when the deadline ends.
func (q *PubSub) settle(ctx context.Context, ids []string, failure error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var err error
	if failure != nil {
		slog.Warn("batch not acknowledged, it will come back", "size", len(ids), "err", failure)
		err = q.subscriber.ModifyAckDeadline(ctx, &pubsubpb.ModifyAckDeadlineRequest{Subscription: q.subscription, AckIds: ids})
	} else {
		err = q.subscriber.Acknowledge(ctx, &pubsubpb.AcknowledgeRequest{Subscription: q.subscription, AckIds: ids})
	}
	if err != nil {
		slog.Warn("settle failed", "size", len(ids), "err", err)
	}
}
