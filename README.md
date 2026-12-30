# million-requests-lab

What happens to a small payments-style API when a million requests arrive in four
minutes instead of a day, and how do you prove that nothing was lost?

This is a learning project by Francisco Nardi Filho (Nardi Tech). Events, accounts
and amounts are fictional.

**Status:** ran locally and in [AWS](infra/aws/README.md), [Azure](infra/azure/README.md) and
[Google Cloud](infra/gcp/README.md) accounts, up to a million requests in each. No accepted
event was lost or stored twice in any run. Everything was deleted after the runs. The plan
is in [docs/cloud-plan.md](docs/cloud-plan.md).

**Article:** [the same million requests on AWS, Azure and Google Cloud](https://narditech.com/articles/million-requests-lab-1-same-code-three-clouds/),
with the numbers side by side and why they are not a ranking.

## This is not Big Data

One million requests a day is about 12 per second on average, and about 60 at a peak
of five times the average. At 1 KB each it is 1 GB a day. One API and one database
handle that. The lab is about a different problem: a burst, slow or broken parts, and
retries, without losing or repeating an event.

## The pipeline

```mermaid
flowchart LR
  G["loadgen<br/>fixed send times"] -->|POST /v1/events| A[api]
  A -->|queue mode| Q["queue<br/>Redis Streams"] --> W["2 workers<br/>batches of 100"] --> D["PostgreSQL<br/>one row per event id"]
  A -->|direct mode| D
  D --> V["verify<br/>accepted = stored?"]
  G -->|accepted ids| V
```

- **202 is a promise.** The API answers only after the queue (or the database, in
  direct mode) has the event on disk.
- **The queue delivers at least once.** A worker acknowledges after the commit. If it
  dies in between, the batch comes back.
- **The event id is the primary key.** A second delivery, a retry or a deliberate
  duplicate changes nothing.
- **The load generator does not wait for the server.** Each request has a send time
  fixed in advance, and latency counts from it. When the server stalls, the delay of
  every request that was due shows up in the percentiles.
- **`verify` checks every id and amount.** It compares the events that were answered
  with 202 to the rows stored, and fails if one is missing or wrong.

## Measured locally

December 29, 2026. One virtual machine with 4 vCPUs (Intel Xeon, 2.30 GHz) and 15 GB,
running everything: generator, API, Redis, two workers and PostgreSQL, in Docker.
One run per line, not repeated. In every run, 2% of the requests are duplicates sent
on purpose. Latency is in milliseconds, from the moment the request was due.

| Scenario | Mode | Requests | Target rate/s | Achieved | p50 | p95 | p99 | Max | 503 (retried) | Lost | Stored twice |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| Peak of 1M a day | queue | 2,700 | 60 | 60 | 2.3 | 3.2 | 3.9 | 7.3 | 0 | 0 | 0 |
| Peak of 1M a day | direct | 2,700 | 60 | 60 | 2.5 | 3.5 | 4.9 | 13.8 | 0 | 0 | 0 |
| The million | queue | 1,000,000 | 4,000 | 4,000 | 1.8 | 5.2 | 9.3 | 104 | 0 | 0 | 0 |
| The million | direct | 1,000,000 | 4,000 | 4,000 | 1.2 | 5.4 | 13.2 | 144 | 0 | 0 | 0 |
| Ramp | queue | 75,000 | 5,000 | 5,000 | 2.3 | 6.7 | 29.7 | 92.4 | 0 | 0 | 0 |
| Ramp | direct | 75,000 | 5,000 | 4,998 | 2.1 | 21.8 | 94.2 | 158 | 0 | 0 | 0 |
| Ramp | queue | 120,000 | 8,000 | 7,820 | 16.3 | 307 | 344 | 361 | 0 | 0 | 0 |
| Ramp | direct | 120,000 | 8,000 | 6,225 | 2,327 | 4,096 | 4,260 | 4,285 | 0 | 0 | 0 |
| Database frozen for 10 s | queue | 60,000 | 2,000 | 2,000 | 1.3 | 3.7 | 8.2 | 56.9 | 0 | 0 | 0 |
| Database frozen for 10 s | direct | 60,000 | 2,000 | 2,000 | 3.8 | 9,437 | 10,224 | 10,352 | 506 | 0 | 0 |
| One worker killed | queue | 60,000 | 3,000 | 3,000 | 1.6 | 4.5 | 8.7 | 68.6 | 0 | 0 | 0 |

Time from 202 to the row being stored: with the database frozen, up to 10.2 s in queue mode. With a worker killed, 99.9% within 19 ms and up to 14.1 s for the batches it was holding, which come back after a 10 s lease.

**What this shows**

- The day's peak is no effort. A million requests at 4,000 per second also fit in one
  machine, with or without a queue.
- The queue did not make a healthy system meaningfully faster at 4,000 per second. It
  helped past the limit of direct writes, and when the database stopped.
- With the database frozen for 10 s, direct mode made callers wait up to 10 s and
  answered 503 to some attempts. In queue mode callers noticed nothing, and the rows
  were written late.

**What this does not show**

- Capacity. The generator competes with the server for the same 4 vCPUs, so the limit
  near 8,000 per second belongs to this machine as a whole.
- Network. Everything is on one host.
- Any cloud. These numbers are local. The runs in the [clouds](#in-the-clouds) are
  reported apart.
- A failure of Redis or of the whole machine. Neither was tested.

Raw output is in [results/](results).

## In the clouds

December 29 and 30, 2026 (UTC). 1,000,000 requests sent at 4,000 per second, one run in each.
In all of them 980,000 unique events were accepted and stored, and the other 20,000 requests
were duplicates sent on purpose. The generator ran in the same region as the API.

| | AWS | Azure | Google Cloud |
|---|---:|---:|---:|
| Lost, stored twice, wrong amount | 0 | 0 | 0 |
| Achieved per second | 4,000 | 3,673 | 3,999 |
| API latency from the scheduled time, p50 | 15.7 ms | 12.3 s | 18.4 ms |
| API latency, p99 | 32.5 ms | 22.5 s | 137 ms |
| Accepted to stored, p50 | 0.4 s | 7.4 min | 8.9 s |
| Accepted to stored, p99 | 2.1 s | 14.8 min | 61 s |
| What it waited for | almost nothing | one unit of queue, then serverless Cosmos DB | ten fixed workers |

**This is not a ranking.** Everything below the first line is mostly settings: the size of a queue, the
capacity mode of a database, a fixed number of copies, a limit of the account. The regions
and the prices are not the same, and each size ran once. The guides have the runs of 10,000 and
100,000, the settings and what went wrong: [AWS](infra/aws/README.md),
[Azure](infra/azure/README.md), [Google Cloud](infra/gcp/README.md).

## Oracle Cloud

The plan maps the Oracle services that would play each part, and has no load test and
no numbers for them. Oracle's cloud agreement does not allow performing or disclosing
benchmarks, and requires written approval for performance tests. The clause is in
[docs/cloud-plan.md](docs/cloud-plan.md#why-oracle-cloud-has-no-numbers).

## Run it

Requirements: Go 1.26, Docker with Compose, and jq.

```bash
scripts/run.sh queue 60000 3000                     # mode, requests, requests per second
scripts/run.sh direct 60000 3000
FAULT=freeze-db scripts/run.sh queue 60000 2000     # PostgreSQL stops answering for 10 s
FAULT=kill-worker scripts/run.sh queue 60000 3000   # SIGKILL to one worker
scripts/run.sh queue 1000000 4000                   # the million, a little over 4 minutes
docker compose down --volumes
```

Each run starts from an empty database and writes `results/<name>/`. Point the
generator only at a system that is yours.

## Tests

```bash
go test -race ./...

# The adapter contracts need the services, or an emulator for the AWS ones:
docker compose up --detach --wait redis postgres
docker run -d -p 127.0.0.1:8000:8000 amazon/dynamodb-local -jar DynamoDBLocal.jar -inMemory
docker run -d -p 127.0.0.1:9324:9324 softwaremill/elasticmq-native
TEST_REDIS_ADDR=127.0.0.1:6379 TEST_DATABASE_URL=postgres://lab:lab@127.0.0.1:5432/lab \
TEST_DYNAMODB_URL=http://127.0.0.1:8000 TEST_SQS_URL=http://127.0.0.1:9324 go test -count=1 ./...
```

## Layout

```text
cmd/api         HTTP edge, in queue or direct mode
cmd/worker      queue to database
cmd/loadgen     open-loop load generator
cmd/verify      promised against stored
cmd/aws-*       the API and the worker as Lambda functions
internal/queue  queue interface, with Redis, SQS, Service Bus and Pub/Sub adapters
internal/store  store interface, with PostgreSQL, DynamoDB, Cosmos DB and Firestore adapters
internal/backend  picks the queue and the store from the environment
internal/ingest what a worker does with a batch, anywhere
internal/contract  tests that every adapter must pass, cloud ones included
internal/load   request schedule, retries and results
internal/hist   latency histogram
infra/aws/      AWS template, scripts and emulator test
infra/azure/    Azure template, scripts and local test, which includes Cosmos DB
infra/gcp/      Google Cloud scripts and emulator test
docs/article/   article about the lab, also on narditech.com
docs/           cloud plan
```

## Left out on purpose

In the local version: a dead-letter queue, dashboards and autoscaling. The API checks a
token only when `API_TOKEN` is set, so do not expose the local stack to the internet.
