// Package queue is the only thing the API and the worker know about messaging.
// Each cloud gets one adapter, and every adapter must pass contract.Queue.
package queue

import "context"

// Message is one delivery. The same body can be delivered more than once.
type Message struct {
	Body []byte
}

// Handler processes a batch. Returning nil acknowledges the whole batch.
// Returning an error leaves it in the queue, to be delivered again.
type Handler func(ctx context.Context, batch []Message) error

// Queue is an at-least-once queue with no ordering promise.
type Queue interface {
	// Publish returns nil only after the queue has taken responsibility for the
	// message. The API answers 202 on that promise.
	Publish(ctx context.Context, body []byte) error
	// Consume delivers batches of up to size messages until ctx ends.
	Consume(ctx context.Context, size int, h Handler) error
}
