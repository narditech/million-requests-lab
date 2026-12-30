package queue_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/queue"
)

// With PUBSUB_EMULATOR_HOST the client goes to the emulator, and the test makes
// its own topic. In Google Cloud, infra/gcp/lab.sh runs it against an empty one.
func TestPubSubContract(t *testing.T) {
	project, topic, sub := os.Getenv("TEST_PUBSUB_PROJECT"), os.Getenv("TEST_PUBSUB_TOPIC"), os.Getenv("TEST_PUBSUB_SUBSCRIPTION")
	emulator := os.Getenv("PUBSUB_EMULATOR_HOST") != ""
	if emulator {
		project, topic = "lab-test", fmt.Sprintf("contract-%d", time.Now().UnixNano())
		sub = topic
	} else if project == "" || topic == "" || sub == "" {
		t.Skip("neither PUBSUB_EMULATOR_HOST nor TEST_PUBSUB_* is set")
	}
	client, err := pubsub.NewClient(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if emulator {
		name := "projects/" + project + "/topics/" + topic
		if _, err := client.TopicAdminClient.CreateTopic(t.Context(), &pubsubpb.Topic{Name: name}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.SubscriptionAdminClient.CreateSubscription(t.Context(), &pubsubpb.Subscription{
			Name: "projects/" + project + "/subscriptions/" + sub, Topic: name, AckDeadlineSeconds: 10}); err != nil {
			t.Fatal(err)
		}
	}
	q := queue.NewPubSub(client, topic, sub)
	defer q.Close()
	contract.Queue(t, q)
}
