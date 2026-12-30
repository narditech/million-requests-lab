# The lab on Google Cloud

**Status:** written, and tested on this side with the emulators that Google publishes.
Nothing has run in a Google Cloud account yet, so there are no numbers here.

```mermaid
flowchart LR
  G["Cloud Run job<br/>load generator, 2 vCPU"] -->|HTTPS + token| A["Cloud Run<br/>API, 1 to 10 copies"]
  A --> Q["Pub/Sub"] --> W["Cloud Run worker pool<br/>1 copy"] --> D["Firestore<br/>one document per event id"]
  Q -.->|after 10 tries| X[dead letters]
  G -->|verify reads every document| D
```

The API, the worker, the load generator and `verify` are the same programs as in the other
versions. Only the queue and the store adapters are different.

## Run it

Use [Cloud Shell](https://cloud.google.com/shell/docs). It is already signed in, and it has Go.

```bash
infra/gcp/lab.sh plan                 # billing accounts, and what would be created. Changes nothing
export BILLING_ACCOUNT=...            # the account that pays. No default, on purpose
infra/gcp/lab.sh up                   # asks first, then creates everything
infra/gcp/lab.sh load small 10000 80  # name, requests, requests per second. Asks first
infra/gcp/lab.sh down                 # deletes the project, then checks
```

**Look at the Billing page first.** The command line shows a billing account and not
whether it is a free trial. A trial stops when its credit ends. A paid account sends a bill.

## What it creates

One project of its own with everything in it. The script finds it by a label, never uses
the project that is set in `gcloud`, and refuses to work if there is more than one.

| | |
|---|---|
| Per use | 3 Pub/Sub topics with 3 subscriptions, 1 Firestore database, 1 bucket for the results, 1 image repository |
| Per hour, above the free amount | one idle copy of the API and one of the worker |
| Only while it runs | the load generator, a job that stops by itself after 3 hours |
| No charge | 1 service account and its roles |

## Limits that decide the rate

- **Firestore.** The advice is to [raise the traffic to a new collection step by step](https://firebase.google.com/docs/firestore/best-practices#ramping_up_traffic),
  because the service splits the data as it sees the load. A run that starts at full speed on an
  empty collection measures that growth too, and the queue holds the rest. `load` says so and goes on.
- **Ids in order.** Firestore keeps documents by name and is slow when all the new ones are
  neighbors. The ids of the lab grow by one, so the adapter puts them in 16 ranges, by a hash.
- **The worker does not scale by itself.** A worker pool has a fixed number of copies.
  `infra/gcp/lab.sh workers 4` changes it.

## What is different from the other versions

- The generator is a Cloud Run job, as on Azure. On AWS it is a machine.
- One copy of the API answers many requests at a time, as on Azure. It has 1 vCPU, because
  Cloud Run asks for a whole one to do that. The copies on Azure have half.
- The API and the worker start warm. `MIN_REPLICAS=0` lets the API start cold.

## How `down` proves that nothing is left

Everything is in the project, so deleting the project is the whole cleanup. `down` first
takes the billing account off, as [Google advises](https://docs.cloud.google.com/resource-manager/docs/delete-restore-projects),
and then deletes. The project stops at once and is kept for 30 days in case the owner wants it back.
`check` fails if an active project of the lab exists, and also if it could not look.

## What was tested without an account

`infra/gcp/test-local.sh` runs in CI. It passes both adapters through the contract tests and
sends 2,000 requests through the real images, with the Pub/Sub and Firestore emulators. It
also checks the decisions of `lab.sh` with a fake `gcloud`: it creates nothing without a yes
or without a billing account, and `check` fails for a leftover and when it cannot look.

What only a real account can show: names, roles, quotas, the order in which things become
visible, scaling, latency and cost.
