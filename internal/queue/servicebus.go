package queue

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
)

// ServiceBus is the Azure adapter, on a Service Bus queue. The lease is the lock
// duration of the queue.
type ServiceBus struct {
	client   *azservicebus.Client
	queue    string
	senders  []*azservicebus.Sender
	next     chan *azservicebus.Sender
	receiver func() (*azservicebus.Receiver, error)
}

// NewServiceBus uses a queue that already exists. Each sender is one AMQP link,
// and a link settles its messages in order, so a few of them share the load.
func NewServiceBus(client *azservicebus.Client, queue string, senders int) (*ServiceBus, error) {
	q := &ServiceBus{client: client, queue: queue, next: make(chan *azservicebus.Sender, senders)}
	q.receiver = func() (*azservicebus.Receiver, error) { return client.NewReceiverForQueue(queue, nil) }
	for range senders {
		s, err := client.NewSender(queue, nil)
		if err != nil {
			return nil, err
		}
		q.senders = append(q.senders, s)
		q.next <- s
	}
	return q, nil
}

// Close releases the connection.
func (q *ServiceBus) Close() error { return q.client.Close(context.Background()) }

// Publish returns nil after Service Bus has stored the message.
func (q *ServiceBus) Publish(ctx context.Context, body []byte) error {
	// Take turns. The link itself can carry many sends at the same time.
	s := <-q.next
	q.next <- s
	return s.SendMessage(ctx, &azservicebus.Message{Body: body}, nil)
}

// Consume implements Queue.
func (q *ServiceBus) Consume(ctx context.Context, size int, h Handler) error {
	r, err := q.receiver()
	if err != nil {
		return err
	}
	// Closing gives back at once whatever was received and not settled.
	defer func() { _ = r.Close(context.WithoutCancel(ctx)) }()
	for ctx.Err() == nil {
		msgs, err := r.ReceiveMessages(ctx, size, nil)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("read failed", "err", err)
				sleep(ctx, 200*time.Millisecond)
			}
			continue
		}
		batch := make([]Message, 0, len(msgs))
		for _, m := range msgs {
			batch = append(batch, Message{Body: m.Body})
		}
		settle := r.CompleteMessage
		if err := h(ctx, batch); err != nil {
			slog.Warn("batch not acknowledged, it will come back", "size", len(batch), "err", err)
			settle = func(ctx context.Context, m *azservicebus.ReceivedMessage, _ *azservicebus.CompleteMessageOptions) error {
				return r.AbandonMessage(ctx, m, nil)
			}
		}
		settleAll(context.WithoutCancel(ctx), msgs, settle)
	}
	return nil
}

// settleAll answers for each message, because Service Bus has no batch call for it.
// A message that could not be settled is delivered again when its lock ends.
func settleAll(ctx context.Context, msgs []*azservicebus.ReceivedMessage,
	settle func(context.Context, *azservicebus.ReceivedMessage, *azservicebus.CompleteMessageOptions) error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, m := range msgs {
		wg.Go(func() {
			if err := settle(ctx, m, nil); err != nil {
				slog.Warn("settle failed", "err", err)
			}
		})
	}
	wg.Wait()
}
