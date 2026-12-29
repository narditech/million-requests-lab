package queue_test

import (
	"os"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"

	"github.com/narditech/million-requests-lab/internal/contract"
	"github.com/narditech/million-requests-lab/internal/queue"
)

// It needs a real namespace: infra/azure/lab.sh runs it inside Azure, against an
// empty queue of its own, before any load.
func TestServiceBusContract(t *testing.T) {
	ns, name := os.Getenv("TEST_SERVICEBUS_NAMESPACE"), os.Getenv("TEST_SERVICEBUS_QUEUE")
	if ns == "" || name == "" {
		t.Skip("TEST_SERVICEBUS_NAMESPACE or TEST_SERVICEBUS_QUEUE is not set")
	}
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := azservicebus.NewClient(ns, cred, nil)
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.NewServiceBus(client, name, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	contract.Queue(t, q)
}
