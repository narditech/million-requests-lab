package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	field = "e"
	group = "workers"
)

// Redis is the local adapter, on Redis Streams with a consumer group.
type Redis struct {
	rdb      *redis.Client
	stream   string
	consumer string
	// lease is how long a message can stay unacknowledged with a worker that
	// may have died before another worker takes it. SQS calls it visibility
	// timeout, Service Bus lock duration and Pub/Sub ack deadline.
	lease time.Duration
}

// NewRedis connects and creates the consumer group if it is not there yet.
func NewRedis(ctx context.Context, addr, stream, consumer string, lease time.Duration, pool int) (*Redis, error) {
	rdb := redis.NewClient(&redis.Options{Addr: addr, PoolSize: pool, ReadTimeout: 10 * time.Second})
	err := rdb.XGroupCreateMkStream(ctx, stream, group, "0").Err()
	if err != nil && !strings.HasPrefix(err.Error(), "BUSYGROUP") {
		_ = rdb.Close()
		return nil, fmt.Errorf("create consumer group: %w", err)
	}
	return &Redis{rdb: rdb, stream: stream, consumer: consumer, lease: lease}, nil
}

// Close releases the connections.
func (q *Redis) Close() error { return q.rdb.Close() }

// Publish appends the message to the stream.
func (q *Redis) Publish(ctx context.Context, body []byte) error {
	return q.rdb.XAdd(ctx, &redis.XAddArgs{Stream: q.stream, Values: []any{field, body}}).Err()
}

// Depth is the number of messages not yet acknowledged and removed.
func (q *Redis) Depth(ctx context.Context) (int64, error) { return q.rdb.XLen(ctx, q.stream).Result() }

// Consume reads new messages and, once per lease, takes over the ones that
// another worker left behind.
func (q *Redis) Consume(ctx context.Context, size int, h Handler) error {
	var lastReclaim time.Time
	for ctx.Err() == nil {
		if time.Since(lastReclaim) >= q.lease {
			if err := q.reclaim(ctx, size, h); err != nil && ctx.Err() == nil {
				slog.Warn("reclaim failed", "err", err)
			}
			lastReclaim = time.Now()
		}
		res, err := q.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group: group, Consumer: q.consumer, Streams: []string{q.stream, ">"},
			Count: int64(size), Block: 500 * time.Millisecond,
		}).Result()
		switch {
		case errors.Is(err, redis.Nil), ctx.Err() != nil:
			continue
		case err != nil:
			slog.Warn("read failed", "err", err)
			sleep(ctx, 200*time.Millisecond)
			continue
		}
		q.handle(ctx, res[0].Messages, h)
	}
	return nil
}

// reclaim walks the pending list once and handles every expired message.
func (q *Redis) reclaim(ctx context.Context, size int, h Handler) error {
	cursor := "0-0"
	for {
		msgs, next, err := q.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream: q.stream, Group: group, Consumer: q.consumer,
			MinIdle: q.lease, Start: cursor, Count: int64(size),
		}).Result()
		if err != nil {
			return err
		}
		q.handle(ctx, msgs, h)
		if next == "0-0" || ctx.Err() != nil {
			return nil
		}
		cursor = next
	}
}

func (q *Redis) handle(ctx context.Context, msgs []redis.XMessage, h Handler) {
	if len(msgs) == 0 {
		return
	}
	batch := make([]Message, 0, len(msgs))
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		body, _ := m.Values[field].(string)
		batch = append(batch, Message{Body: []byte(body)})
		ids = append(ids, m.ID)
	}
	if err := h(ctx, batch); err != nil {
		slog.Warn("batch not acknowledged, it will come back", "size", len(batch), "err", err)
		sleep(ctx, 200*time.Millisecond)
		return
	}
	// Acknowledge and delete together, so the stream length is the backlog.
	// If this fails the batch is delivered again, and the store ignores it.
	// A shutdown must not cut it, or finished work would be delivered again.
	ctx = context.WithoutCancel(ctx)
	pipe := q.rdb.TxPipeline()
	pipe.XAck(ctx, q.stream, group, ids...)
	pipe.XDel(ctx, q.stream, ids...)
	if _, err := pipe.Exec(ctx); err != nil {
		slog.Warn("acknowledge failed", "size", len(ids), "err", err)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
