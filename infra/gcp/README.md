# The lab on Google Cloud

**Status:** ran in a real account on December 30, 2026 (UTC), in us-east1: 10,000, then
100,000, then 1,000,000 requests. Nothing was lost in any run, and the project was deleted after.

## A million requests in 250 seconds

One run of each size, in the same collection, one after the other, in a free trial account.

| | 10,000 at 80/s | 100,000 at 1,000/s | 1,000,000 at 4,000/s |
|---|---:|---:|---:|
| Requests accepted | 10,000 | 100,000 | 1,000,000 |
| Achieved per second | 80 | 999.8 | 3,999.3 |
| Unique events accepted and stored | 9,800 | 98,000 | 980,000 |
| Lost, stored twice, wrong amount | 0 | 0 | 0 |
| Answers 429 or 503 | 0 | 0 | 0 |
| API latency from the scheduled time, p50 | 19.5 ms | 18.2 ms | 18.4 ms |
| p95 | 28.4 ms | 34.8 ms | 35.8 ms |
| p99 | 42.5 ms | 614 ms | 137 ms |
| Slowest request | 555 ms | 1,081 ms | 1,107 ms |
| Accepted to stored, p50 | 10 ms | 8 ms | 8.9 s |
| Accepted to stored, p99 | 33 ms | 110 ms | 61.3 s |
| Accepted to stored, slowest | 0.9 s | 1.0 s | 108.6 s |
| Copies, API at most / worker fixed | 1 / 1 | 6 / 4 | 10 / 10 |

- **Small loads were stored at once.** Up to 1,000 per second, the typical event was in the
  database within 10 ms of the promise.
- **At 4,000 per second the data fell behind.** The ten workers wrote about 3,600 events per
  second from the start to the end, and 3,920 unique ones arrived. The queue grew all the time and was
  empty 24 seconds after the last request. No write failed: the worker log has no
  failed batch. The run does not tell which of the two set that speed, the fixed number of
  copies, with 100 writes at a time each, or the database.
- **The slow 1% at 1,000 per second is probably the scaling.** The run started with one copy of
  the API and ended with six. It is a guess: the run does not prove it.

Raw output: [small](../../results/gcp-small-stream), [medium](../../results/gcp-medium) and
[million](../../results/gcp-million). The address of the service was taken out of
`client.json`, and it no longer exists. In `gcp.json` the counts are per minute and the first two runs
were less than a minute apart, so a few requests of one appear in the other.

## The first run found a mistake in the adapter

The first 10,000 requests passed every check, and still something was wrong:

| 10,000 requests at 80/s | Asking for messages (`Pull`) | Open stream (`Receive`) |
|---|---:|---:|
| Lost, stored twice, wrong amount | 0 | 0 |
| API latency from the scheduled time, p50 / p99 | 22.5 / 41.5 ms | 19.5 / 42.5 ms |
| Accepted to stored, p50 | 135 ms | 10 ms |
| Accepted to stored, p95 | **16.1 s** | **13 ms** |
| Accepted to stored, p99 | 36.2 s | 33 ms |

The first adapter asked Pub/Sub for messages in short calls. Some messages stayed in the
service for up to 40 seconds with an idle worker. The contract test
passed, because it checks that nothing is lost and not how long it takes. The adapter now
keeps a stream open, which is what the client library recommends.

Raw output: [results/gcp-small](../../results/gcp-small).

## How it is built

```mermaid
flowchart LR
  G["Cloud Run job<br/>load generator, 2 vCPU"] -->|HTTPS + token| A["Cloud Run<br/>API, 1 to 10 copies"]
  A --> Q["Pub/Sub"] --> W["Cloud Run worker pool<br/>1 to 10 copies, fixed"] --> D["Firestore<br/>one document per event id"]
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
infra/gcp/lab.sh workers 10           # copies of the worker, before a larger run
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

What only the real account showed: a new project refuses every region for about a minute, a
topic is not visible to the next command, the base image of the generator did not have the
root certificates that Google uses, and the messages that waited, told above.
