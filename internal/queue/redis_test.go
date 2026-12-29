package queue_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/queue"
)

func TestRedisContract(t *testing.T) {
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_REDIS_ADDR is not set")
	}
	stream := fmt.Sprintf("contract-%d", time.Now().UnixNano())
	q, err := queue.NewRedis(t.Context(), addr, stream, "c-1", time.Second, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	contract.Queue(t, q)
}
