# The lab on AWS

**Status:** ran in a real account on December 29, 2026, in us-east-2: 10,000, then 100,000,
then 1,000,000 requests. Nothing was lost in any run, and everything was deleted after.

## A million requests in 250 seconds

One run of each size, in the same table, one after the other. The account is on the Free
plan and had a Lambda concurrency limit of 1,000.

| | 10,000 at 80/s | 100,000 at 1,000/s | 1,000,000 at 4,000/s |
|---|---:|---:|---:|
| Requests accepted | 10,000 | 100,000 | 1,000,000 |
| Achieved per second | 80 | 999.8 | 3,999.6 |
| Unique events accepted and stored | 9,800 | 98,000 | 980,000 |
| Lost, stored twice, wrong amount, dead letters | 0 | 0 | 0 |
| Answers 429 | 0 | 0 | 0 |
| API latency from the scheduled time, p50 | 15.1 ms | 15.9 ms | 15.7 ms |
| p95 | 21.8 ms | 22.8 ms | 22.0 ms |
| p99 | 36.4 ms | 45.1 ms | 32.5 ms |
| Slowest request | 380 ms | 631 ms | 410 ms |
| Accepted to stored, p50 | 39 ms | 50 ms | 406 ms |
| Accepted to stored, p99 | 88 ms | 1.1 s | 2.1 s |
| Accepted to stored, slowest | 0.4 s | 1.8 s | 61.5 s |
| Functions at the same time, API / worker | 5 / 4 | 443 / 11 | 484 / 101 |
| Cold starts, API / worker | 4 / 3 | 446 / 11 | 76 / 94 |
| Batches that failed and came back | 0 | 0 | 61 |

- **Callers did not feel the size.** From 80 to 4,000 requests per second, the typical
  answer stayed between 15 and 16 ms.
- **The data got later.** At 4,000 per second the worker reached its limit of 100 functions,
  and a write took 0.4 s to happen instead of 0.04 s. The queue was empty 35 seconds after
  the last request.
- **DynamoDB refused some writes, and that is why there is a queue.** 61 batches of 10
  had at least one write that failed four times: 43 with an internal error of the service, and
  18 because the new table was at its throughput limit. Nobody saw it. The queue gave
  the messages back after 60 seconds, which is the slowest event of the table above, and
  the event id made the repetition harmless.

Raw output: [small](../../results/aws-small-limit-1000), [medium](../../results/aws-medium) and
[million](../../results/aws-million). The function URL was taken out of `client.json`, and it
no longer exists.

## First run: 10,000 requests with a limit of 10

The first run, a few hours before, was in the same account while its Lambda concurrency
limit was **10**. That caps the API and the worker together at 100 requests per second.

| 10,000 requests at 80/s | Limit of 10 | Limit of 1,000 |
|---|---:|---:|
| Answers 429, all accepted on a retry | 152 | 0 |
| API latency from the scheduled time, p50 / p99 | 17.7 / 68.6 ms | 15.1 / 36.4 ms |
| Accepted to stored, p50 | **13.4 s** | **0.039 s** |
| Accepted to stored, p99 | 34.1 s | 0.088 s |
| Lost, stored twice, wrong amount | 0 | 0 |

Same code, same region, same load. Callers were fast both times, and with the low limit the
data was late by more than 13 seconds. The worker was not busy: 1,009 calls of 9 ms on
average are under 10 seconds of work in more than two minutes. It was throttled 40 times,
because it shares the limit with the API, and the queue trigger backed off. The guess
after the first run was that the limit was the cause, and the second run supports it.

Raw output: [results/aws-small](../../results/aws-small).

```mermaid
flowchart LR
  G["EC2, load generator<br/>no way in"] -->|HTTPS + token| U[function URL] --> A["Lambda api<br/>arm64, 512 MB"]
  A --> Q[SQS] -->|batches of 10| W["Lambda worker"] --> D["DynamoDB<br/>one row per event id"]
  Q -.->|after 10 tries| X[dead letters]
  G -->|verify reads every row| D
```

The API, the worker logic, the load generator and `verify` are the same code as in the
local version. Only the queue and the store adapters are different.

It uses CloudFormation because the state stays in AWS. If a CloudShell session is lost
halfway, the stack can still be deleted.

## Run it

Use [CloudShell](https://docs.aws.amazon.com/cloudshell/latest/userguide/welcome.html). It
is already signed in, so no key is created or copied. Some new accounts accept only one
region: open CloudShell there and set `AWS_REGION` to it. The default is us-east-1. Without
Go, `up` builds in Docker first, which took 7 minutes in CloudShell.

```bash
infra/aws/lab.sh plan                     # account plan, credits and limits. Changes nothing
infra/aws/lab.sh up                       # asks first, then creates everything
infra/aws/lab.sh load small 10000 80      # name, requests, requests per second. Asks first
infra/aws/lab.sh load medium 100000 1000
infra/aws/lab.sh load million 1000000 4000
infra/aws/lab.sh down                     # deletes everything, then checks
```

Go up one step only when the previous one lost nothing. `ALERT_EMAIL=you@example.com
infra/aws/lab.sh up` also creates a 5 USD budget alert. Billing data is hours late, so
the alert is a notice and not a brake.

Do not use `aws configure` or a shared account for this. `down` deletes the bucket and
the table with everything in them.

## What it creates

| | |
|---|---|
| Per use | 2 SQS queues, 1 on-demand DynamoDB table, 2 Lambda functions with a function URL, 2 log groups kept for a day |
| Per hour | 1 `c7i-flex.large` with a disk and a public IPv4 address ([$0.005 per hour](https://aws.amazon.com/vpc/pricing/)) |
| No charge | 1 VPC with its subnet, gateway and routes, 3 IAM roles and 1 instance profile |
| Outside the stack | 1 S3 bucket for the binaries and the results |

## What a million requests cost

List prices in us-east-1, read on December 29, 2026:

| | Quantity | List price | After the monthly free amount |
|---|---:|---:|---:|
| [Lambda](https://aws.amazon.com/lambda/pricing/) requests, $0.20 per million | 1.1M | $0.22 | $0.02 |
| Lambda compute, $0.0000166667 per GB-second at most | about 12,000 GB-s if a call takes 20 ms | $0.20 | $0 |
| SQS, [$0.40 per million](https://docs.aws.amazon.com/solutions/latest/data-transfer-hub/cost.html) | 1.2M | $0.48 | $0.08 |
| [DynamoDB](https://aws.amazon.com/dynamodb/pricing/) writes, $0.625 per million | 1M | $0.63 | $0.63 |
| **Total** | | **$1.52** | **$0.73** |

The instance is not in the total. The EC2 price page did not show the price of
`c7i-flex.large` when it was read, so look at it in the console before `up`. The machine
is on the [free tier list](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-free-tier-usage.html).

On the [Free account plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier-plans.html)
this spends credits and is not billed. On the Paid plan, whatever the credits do not
cover is billed.

## Limits that decide the rate

- **Lambda.** An account can receive [10 requests per second for each unit of its
  concurrency limit](https://docs.aws.amazon.com/lambda/latest/dg/lambda-concurrency.html).
  With the usual 1,000 that is 10,000. New accounts
  [start lower](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html),
  and that page does not say how much. `load` refuses a rate that the account cannot take,
  because the result would be a wall of 429 and say nothing about the service. This
  account started with 10, which is 100 requests per second. The two larger steps need
  more. The request in Service Quotas, from 10 to 1,000, was answered in under four hours.
- **DynamoDB.** A new on-demand table takes
  [4,000 writes per second](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/on-demand-capacity-mode.html).
  Above that the queue grows until the table adapts. The million was sent at exactly that
  rate, and a few writes were already refused.

## How `down` proves that nothing is left

It deletes the stack and the bucket, and then asks each service directly: stacks,
buckets, functions, queues, tables, log groups, instances, disks, networks, roles
and profiles. It ends with an error if it finds something, and also if one of
the questions fails. `lab.sh check` repeats only that part, in one region.

As a last resort, the EC2 machine terminates itself after 3 hours. It is the only part
that costs money while idle in any meaningful way.

## What the emulator shows, and what only a real account can

`infra/aws/test-local.sh` runs everything against LocalStack 4.9 with fake keys: it
creates the stack, sends 300 events through the function URL, SQS and the worker to
DynamoDB, verifies each one, deletes everything, and makes sure that the check fails
for a running lab, for one forgotten table and when it cannot look.

The runs covered the right column, except cost: billing data comes a day later.

| Shown by the emulator | Only in a real account |
|---|---|
| The template creates and deletes every resource | IAM permissions. The emulator does not enforce them |
| 401 without the token, 202 with it | Systems Manager reaching the EC2 machine, and its start-up script |
| Duplicates ignored and nothing lost, end to end | arm64 binaries. The emulator test runs them as amd64 |
| `down` cleans up, and `check` notices leftovers | Latency, cold starts, throttling, quotas and cost |

The SQS and DynamoDB adapters also pass the same contract tests as the local ones,
against ElasticMQ and DynamoDB Local, in CI.
