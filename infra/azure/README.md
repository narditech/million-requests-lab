# The lab on Azure

**Status:** ran in a real account on December 29 and 30, 2026 (UTC), in Belgium Central: 10,000,
then 100,000, then 1,000,000 requests. Nothing was lost in any run, and everything was deleted after.

## A million requests

One run of each size, in a subscription with its spending limit on. The first was
in a lab with a Basic queue namespace. The other two were in a new one, with a Premium
namespace of one unit, because Basic has a ceiling of about 500 events per second.

| | 10,000 at 80/s | 100,000 at 1,000/s | 1,000,000 at 4,000/s |
|---|---:|---:|---:|
| Requests accepted | 10,000 | 100,000 | 1,000,000 |
| Achieved per second | 80 | 999.8 | 3,673 |
| Unique events accepted and stored | 9,800 | 98,000 | 980,000 |
| Lost, stored twice, wrong amount, dead letters | 0 | 0 | 0 |
| Answers 429 or 503 | 0 | 0 | 0 |
| API latency from the scheduled time, p50 | 11.3 ms | 10.2 ms | 12.3 s |
| p95 | 18.2 ms | 25.3 ms | 21.2 s |
| p99 | 31.0 ms | 1,212 ms | 22.5 s |
| Slowest request | 1,304 ms | 2,966 ms | 22.8 s |
| Accepted to stored, p50 | 57 ms | 215 ms | 7.4 min |
| Accepted to stored, p99 | 250 ms | 1.4 s | 14.8 min |
| Copies at most, API / worker | 2 / 1 | 10 / 3 | 10 / 5 |

- **The API was slow in the million, and the queue is the likely reason.** The one unit of the
  Premium namespace went to 82% of its processor, and the API copies used at most 41% of
  theirs ([limits.json](../../results/azure-million/limits.json)). A typical answer took 99 ms after the
  request left, so the 512 connections of the generator were all busy, and it finished 22 seconds
  late. The table counts from the moment each request was due, and that is where the 12 seconds
  come from.
- **The data was later still.** The database takes 5,000 request units per second and a row
  costs five or more. It stored 840 events per second, refused 721,742 calls that the client
  repeated, and the queue was empty 14.9 minutes after the last request.
- **`verify` gave a false alarm in the million.** It reported 595,545 lost events while they were still
  in the queue: after a long pause it checked its patience before it checked for progress. It ran
  again on the same data when the queue was empty, and found every event. The order is fixed, and
  has a test.
- **At 1,000 per second, 1% of the answers took more than a second.** The API went from one
  copy to ten during those 100 seconds. That is the likely reason, and the run does not prove it.
- In `azure.json`, the counts come from Azure Monitor and are not exact: they miss some
  messages and requests of the runs.

Raw output: [small](../../results/azure-small), [medium](../../results/azure-medium) and
[million](../../results/azure-million). The address of the app was taken out of `client.json`,
and it no longer exists. See also the [differences](#what-is-different-from-the-aws-version)
before reading this next to another cloud.

```mermaid
flowchart LR
  G["Container Apps job<br/>load generator, 2 vCPU"] -->|HTTPS + token| A["Container Apps<br/>API, 1 to 10 copies"]
  A --> Q["Service Bus queue<br/>Basic or Premium"] --> W["Container Apps<br/>worker, 1 to 5 copies"] --> D["Cosmos DB serverless<br/>one row per event id"]
  Q -.->|after 10 tries| X[dead letters]
  G -->|verify reads every row| D
```

The API, the worker, the load generator and `verify` are the same programs as in the local
version. Only the queue and the store adapters are different. The programs use a managed
identity: there is no password or connection string for the queue or for the database.

## Run it

Use [Cloud Shell](https://learn.microsoft.com/azure/cloud-shell/features) with Bash. It is
already signed in, and it has Go. It has no Docker daemon, so the script builds the images
with [crane](https://github.com/google/go-containerregistry): one layer with the programs
on top of a small Microsoft base.

```bash
infra/azure/lab.sh plan                 # subscription, spending limit, regions. Changes nothing
infra/azure/lab.sh up                   # asks first, then creates everything
infra/azure/lab.sh load small 10000 80  # name, requests, requests per second. Asks first
infra/azure/lab.sh down                 # deletes everything, then checks
```

`BUS_TIER=Premium` before `up` creates the queue namespace for more than 450 requests per
second. It is one reserved unit, paid by the hour while it exists.

`LOCATION` picks the region. A subscription can accept only a few, and `plan` prints
the list of yours. Being on that list is not enough. On December 29, 2026, for this
subscription:

| Region | Cosmos DB | Container Apps |
|---|---|---|
| North Central US, Canada Central | refused, no capacity | accepted |
| Germany West Central | accepted | refused |
| Belgium Central (the default), Brazil South | accepted | accepted by the validation, and used in Belgium |

If `up` fails halfway, run `down` before another region. The subscription takes only one
Container Apps environment per region, and deleting one took about 25 minutes once.

**The script refuses a subscription without a spending limit**, because that one can send
you a bill. `ALLOW_CHARGES=1` turns the refusal off.

`up` ends by running the contract test of the queue adapter inside Azure, against an empty
queue, before any load. `lab.sh contract` repeats only that test.

## What it creates

One resource group with everything in it:

| | |
|---|---|
| Per use | 1 Service Bus namespace (Basic, or Premium by the hour) with 2 queues, 1 Cosmos DB account (serverless), 1 file share for the results |
| Per hour | 1 container registry (Basic), and one idle copy of the API and of the worker |
| Only while it runs | the load generator, a job that stops by itself after 3 hours |
| No charge | 1 Container Apps environment, 1 managed identity and its roles |

It also registers up to seven resource providers in the subscription, which is free and stays.

## What a million requests cost

| | Quantity | List price |
|---|---:|---:|
| Service Bus Basic, about $0.05 per million [operations](https://azure.microsoft.com/en-us/pricing/details/service-bus/) | 3M: send, receive and complete | about $0.15 |
| Cosmos DB, [$0.25 per million request units](https://learn.microsoft.com/en-us/azure/cosmos-db/understand-your-bill) | from [5](https://learn.microsoft.com/en-us/azure/cosmos-db/key-value-store-cost) per row, plus the reads of `verify` | from $1.25 |
| Container Apps | below the [free amount](https://learn.microsoft.com/en-us/azure/container-apps/billing) of 180,000 vCPU-seconds a month | $0 |
| Container registry Basic, about $0.17 a day | 1 day | about $0.17 |

The two prices marked "about" are not from the official page, which showed none when it
was read on December 29, 2026. Check them against the first bill.

## Limits that decide the rate

- **Service Bus.** A shared namespace has [1,000 credits per second](https://learn.microsoft.com/azure/service-bus-messaging/service-bus-throttling),
  one per message sent and one per message received. That is about 500 events per second in
  and out, and `load` refuses more than 450 on Basic. The page gives this number for the Standard
  tier, and the lab assumes the same for Basic. One Premium unit took about
  3,700 per second, at 82% of its processor.
- **Cosmos DB.** A serverless container takes [5,000 request units per second](https://learn.microsoft.com/en-us/azure/cosmos-db/serverless-1tb),
  which is at most 1,000 rows. This was the ceiling of the million.
- **Container Apps.** The [quotas](https://learn.microsoft.com/azure/container-apps/quotas)
  depend on the subscription. The ceilings here add up to 9.5 vCPUs with the generator.

## What is different from the AWS version

- The generator shares the Container Apps environment with the API. On AWS it is a separate
  machine. Some subscriptions accept only one environment, so a second one is not an option.
- One copy of the API answers many requests at a time. A Lambda function answers one.
- The API and the worker start warm. `MIN_REPLICAS=0 infra/azure/lab.sh up` measures cold starts.
- The region is not the same, and neither is the price list: Belgium here, Ohio there.

## How `down` proves that nothing is left

It deletes the resource group and then asks each service directly: groups, tagged
resources, registries, namespaces, databases, storage accounts, environments, apps, jobs
and identities. It ends with an error if it finds something, and also if one of the
questions fails.

## What was tested without an account

`infra/azure/test-local.sh` runs in CI. It builds the real images, sends 2,000 requests
through them and verifies each one, with the Cosmos DB emulator as the database and **Redis
in the place of Service Bus**. It also checks the decisions of `lab.sh` with a fake `az`:
it refuses a subscription that can charge, creates nothing without a yes, and `check`
fails for a leftover and when it cannot look.

| Tested here | Only in a real account, and done in the runs |
|---|---|
| Cosmos DB adapter, against the emulator | Service Bus adapter. `up` tests it first |
| The template compiles | The template deploys: names, roles, quotas and region |
| Images, API, worker, generator and `verify` together | Latency, scaling and the ceilings |
| | Still open: cold starts and the bill |
