package queue

import (
	"context"
	"log/slog"
	"time"

	"cloud.google.com/go/pubsub/v2"
)

// PubSub is the Google Cloud adapter, on one topic and one subscription. The
// lease is the acknowledgement deadline, which the client extends while a batch
// is being handled.
type PubSub struct {
	client       *pubsub.Client
	publisher    *pubsub.Publisher
	subscription string
}

// NewPubSub uses a topic and a subscription that already exist.
func NewPubSub(client *pubsub.Client, topic, subscription string) *PubSub {
	p := client.Publisher(topic)
	// Each caller waits for the answer, so a batch should not wait to be full.
	p.PublishSettings.DelayThreshold = time.Millisecond
	return &PubSub{client: client, publisher: p, subscription: subscription}
}

// Close sends what is still in memory.
func (q *PubSub) Close() { q.publisher.Stop() }

// Publish returns nil after Pub/Sub has stored the message.
func (q *PubSub) Publish(ctx context.Context, body []byte) error {
	_, err := q.publisher.Publish(ctx, &pubsub.Message{Data: body}).Get(ctx)
	return err
}

type delivery struct {
	body   []byte
	result chan error
}

// Consume implements Queue. The service pushes messages over an open stream, one
// by one, and they are put together in batches here. An earlier version asked for
// batches with Pull, and with few requests open at a time some messages waited
// half a minute.
func (q *PubSub) Consume(ctx context.Context, size int, h Handler) error {
	sub := q.client.Subscriber(q.subscription)
	sub.ReceiveSettings.NumGoroutines = 1
	sub.ReceiveSettings.MaxOutstandingMessages = 2 * size // one batch in hand, one ready
	arrived := make(chan delivery)
	stopped := make(chan struct{})
	defer func() { <-stopped }()
	go func() {
		defer close(stopped)
		for ctx.Err() == nil {
			err := sub.Receive(ctx, func(ctx context.Context, m *pubsub.Message) {
				d := delivery{m.Data, make(chan error, 1)}
				select {
				case arrived <- d:
				case <-ctx.Done():
					m.Nack()
					return
				}
				if <-d.result != nil {
					m.Nack() // gives it back at once
					return
				}
				m.Ack()
			})
			if err != nil && ctx.Err() == nil {
				slog.Warn("read failed", "err", err)
				sleep(ctx, 200*time.Millisecond)
			}
		}
	}()
	for {
		batch := collect(ctx, arrived, size)
		if len(batch) == 0 {
			return nil
		}
		bodies := make([]Message, len(batch))
		for i, d := range batch {
			bodies[i].Body = d.body
		}
		err := h(ctx, bodies)
		if err != nil {
			slog.Warn("batch not acknowledged, it will come back", "size", len(batch), "err", err)
		}
		for _, d := range batch {
			d.result <- err
		}
	}
}

// collect waits for one message and then takes the ones right behind it. It
// returns nothing when ctx ends.
func collect(ctx context.Context, arrived <-chan delivery, size int) []delivery {
	var batch []delivery
	select {
	case d := <-arrived:
		batch = append(batch, d)
	case <-ctx.Done():
		return nil
	}
	enough := time.NewTimer(2 * time.Millisecond)
	defer enough.Stop()
	for len(batch) < size {
		select {
		case d := <-arrived:
			batch = append(batch, d)
		case <-enough.C:
			return batch
		}
	}
	return batch
}
