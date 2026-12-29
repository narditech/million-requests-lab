# The lab on AWS

**Status:** written and tested against an emulator on December 29, 2026. It has never
been deployed to a real account, so there are no AWS numbers yet.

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

In [CloudShell](https://docs.aws.amazon.com/cloudshell/latest/userguide/welcome.html),
in us-east-1. It is already signed in, so no key is created or copied.

```bash
infra/aws/lab.sh plan                     # account plan, credits and limits. Changes nothing
infra/aws/lab.sh up                       # asks first, then creates everything
infra/aws/lab.sh load small 10000 100     # name, requests, requests per second. Asks first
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
  and AWS does not say how much. `load` refuses a rate that the account cannot take,
  because the result would be a wall of 429 and say nothing about the service.
- **DynamoDB.** A new on-demand table takes
  [4,000 writes per second](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/on-demand-capacity-mode.html).
  Above that the queue grows until the table adapts.

## How `down` proves that nothing is left

It deletes the stack and the bucket, and then asks each service directly: stacks,
buckets, functions, queues, tables, log groups, instances, disks, networks, roles
and profiles. It ends with an error if it finds something, and also if one of
the questions fails. `lab.sh check` repeats only that part, in one region.

As a last resort, the EC2 machine terminates itself after 3 hours. It is the only part
that costs money while idle in any meaningful way.

## What was tested, and what only a real account can show

`infra/aws/test-local.sh` runs everything against LocalStack 4.9 with fake keys: it
creates the stack, sends 300 events through the function URL, SQS and the worker to
DynamoDB, verifies each one, deletes everything, and makes sure that the check fails
for a running lab, for one forgotten table and when it cannot look.

| Shown by the emulator | Only in a real account |
|---|---|
| The template creates and deletes every resource | IAM permissions. The emulator does not enforce them |
| 401 without the token, 202 with it | Systems Manager reaching the EC2 machine, and its start-up script |
| Duplicates ignored and nothing lost, end to end | arm64 binaries. The emulator test runs them as amd64 |
| `down` cleans up, and `check` notices leftovers | Latency, cold starts, throttling, quotas and cost |

The SQS and DynamoDB adapters also pass the same contract tests as the local ones,
against ElasticMQ and DynamoDB Local, in CI.
