# Cloud plan: AWS, Azure and Google Cloud, with Oracle Cloud mapped but not measured

The [AWS](../infra/aws/README.md#first-run-10000-requests) and
[Azure](../infra/azure/README.md#first-run-10000-requests) versions took one run of 10,000
requests each, which does not meet the rules below yet. The [Google Cloud version](../infra/gcp) is written and has not run. Limits and prices were read from the official pages linked below
on December 29, 2026. They change, and some of the pages were served from a copy
a few weeks old, so read them again before you deploy.

## Why Oracle Cloud has no numbers

The Oracle Cloud Services Agreement says:

> 1.3. You may not, and may not cause or permit others to: [...] (b) perform or
> disclose any benchmarking or availability testing of the Services, except as
> permitted in the Service Specifications; (c) perform or disclose any
> performance or vulnerability testing of the Services without Oracle's prior
> written approval, except as permitted in the Service Specifications [...]

Source: [Cloud Services Agreement, v062223](https://www.oracle.com/contracts/docs/cloud_csa_online_v062223_us_eng.pdf),
which the [Free Tier FAQ](https://www.oracle.com/cloud/free/faq/) links as the
agreement that free accounts must comply with. The
[Cloud Security Testing Policy](https://www.oracle.com/corporate/security-practices/testing/cloud/)
also prohibits "any 'load testing' against any Oracle Cloud Service".

So this lab shows which Oracle service plays each part, and stops there: no load,
no latency, no throughput. That changes only with Oracle's written approval.

The other three allow it, with conditions:

| Cloud | Testing your own application | Publishing the results |
|---|---|---|
| AWS | [Stress tests](https://aws.amazon.com/ec2/testing/) are allowed; flooding is not | [Service Terms 1.8](https://aws.amazon.com/service-terms/): include everything needed to replicate the benchmark, and AWS may benchmark your products too |
| Azure | [Rules of Engagement](https://www.microsoft.com/en-us/msrc/pentest-rules-of-engagement): "generating traffic to test surge capacity within your applications" is encouraged, denial of service is prohibited | [Product Terms](https://www.microsoft.com/licensing/terms/en-US/product/ForOnlineServices/MCA): the benchmark clause covers customers that offer a competing product |
| Google Cloud | [No notice needed](https://support.google.com/cloud/answer/6262505) if the test only affects your own projects | [Service Specific Terms, Benchmarking](https://cloud.google.com/terms/service-terms): include everything needed to replicate it, and Google may benchmark your products too |

This is a reading of public terms, not legal advice. The terms that count are the
ones accepted when each account was opened.

## Same scenario, equivalent services

| Part | AWS | Azure | Google Cloud | Oracle Cloud (mapping only) |
|---|---|---|---|---|
| HTTP API | Lambda with a function URL | Container Apps | Cloud Run | Functions behind API Gateway |
| Queue | SQS standard | Service Bus queue | Pub/Sub, pull subscription | Queue |
| Worker | Lambda, SQS trigger | Container Apps, scaled by queue length | Cloud Run worker pool | Container Instance |
| One row per event id | DynamoDB, conditional put | Cosmos DB, create item | Firestore, create document | NoSQL Database, put if absent |
| Logs | CloudWatch | none kept, read live | Cloud Logging | Logging |
| Region | us-east-1, first run in us-east-2 | Belgium Central | us-east1 | not applicable |

AWS and Google Cloud are in the US because the prices below are for US regions and
Google's free egress and VM only exist there. The Azure subscription used here accepts five
regions, and [the only one in the US had no room for the database](../infra/azure/README.md#run-it).
The load generator runs in the same region as the target, so distance to the reader does
not matter.

## What makes the comparison fair

1. **Same code.** The API, the worker and the generator do not change. Only the
   `Queue` and `Store` adapters do, and each must pass `internal/contract`.
2. **Same promise.** 202 means that the queue has the event. An accepted event is
   stored exactly once.
3. **Generator inside the region**, on a VM with at least 2 vCPUs, with a check
   that it can send twice the target rate to a stub. Otherwise the test measures
   the generator, or a home internet connection. On Azure it is a Container Apps job
   of 2 vCPUs, not a VM.
4. **Same ladder:** 10,000, then 100,000, then 1,000,000 requests. Move up only
   when the previous step lost nothing and the bill matches the estimate.
5. **Three runs per step**, at different hours. Report all three.
6. **Cold and warm apart.** One run after 30 idle minutes, the others warm.
7. **Same ceiling.** Fix memory, CPU and maximum instances, and write them down.

## What stays unfair, and has to be said next to the numbers

- **Requests per instance.** A Lambda function takes one request per instance.
  Cloud Run and Container Apps take many. That changes cold starts and cost.
  AWS launched [Lambda Web Functions](https://aws.amazon.com/blogs/aws/announcing-aws-lambda-web-functions-for-fast-consistent-web-app-performance-anywhere/)
  in October 2026, which take many, but only for Node.js.
- **Free database quotas.** At 25 writes per second (DynamoDB free capacity) a
  million rows take 11 hours. At 1,000 RU/s (Cosmos DB free tier, 5 RU or more per
  1 KB write) they take at least 83 minutes. Firestore gives 20,000 free writes a
  day. Comparing those compares quotas, not services. The measured runs use
  on-demand capacity and pay for it.
- **New account limits.** AWS gives new accounts a lower Lambda concurrency. The
  account used here got 10 instead of 1,000, which is 100 requests per second. A Google trial cannot ask for more quota.
- **One region, one day, one payload.** The result is about this workload.

## Metrics

| Metric | Where it comes from |
|---|---|
| Latency p50, p95, p99, p99.9, counted from when each request was due | `loadgen` |
| Failed requests, retries, 429 and 5xx | `loadgen` |
| Accepted events lost, stored twice or with a wrong amount | `verify` |
| Time from accepted to stored, and time to drain the queue | `verify` |
| Cold starts and highest number of instances | each cloud's metrics |
| Cost per million requests, list price and after free allowances | billing export, a day later |

## Free allowances and what a million requests would cost

One run of 1,000,000 requests: 1,000,000 API calls, 1,000,000 queue sends and
1,000,000 write attempts of up to 1 KB, 2% of them duplicates.

| | Free per month | One million requests | Estimate |
|---|---|---|---|
| Lambda requests | [1M requests, 400,000 GB-s](https://aws.amazon.com/lambda/pricing/) | about 1.1M invocations with batches of 10 | $0.02 |
| SQS | [1M requests](https://aws.amazon.com/sqs/pricing/) | about 1.2M calls: send one by one, receive and delete by 10 | $0.08 at [$0.40 per million](https://docs.aws.amazon.com/solutions/latest/data-transfer-hub/cost.html) |
| DynamoDB | [25 write units, provisioned only](https://aws.amazon.com/dynamodb/pricing/) | 1M on-demand writes at $0.625 per million | $0.63 |
| Container Apps | [2M requests, 180,000 vCPU-s, 360,000 GiB-s](https://learn.microsoft.com/en-us/azure/container-apps/billing) | 1M requests | $0 |
| Service Bus Basic | none | about 3M operations | about $0.15 |
| Cosmos DB serverless | [none: the free tier excludes serverless](https://learn.microsoft.com/en-us/azure/cosmos-db/free-tier) | [5 RU](https://learn.microsoft.com/en-us/azure/cosmos-db/key-value-store-cost) or more per write, at [$0.25 per million RU](https://learn.microsoft.com/en-us/azure/cosmos-db/understand-your-bill) | from $1.25 |
| Cloud Run | [2M requests, 180,000 vCPU-s, 360,000 GiB-s](https://docs.cloud.google.com/free/docs/free-cloud-features) | 1M requests | $0 |
| Pub/Sub | [10 GiB](https://cloud.google.com/pubsub/pricing) | about 2 GB: each request counts as 1 KB or more | $0 |
| Firestore | [20,000 writes a day](https://cloud.google.com/firestore/pricing) | 980,000 paid writes at $0.09 per 100,000 | $0.88 |

About $0.73 on AWS, from $1.25 on Azure and $0.88 on Google Cloud for each full
run, before the generator VM (one hour of a small machine), logs and taxes. Three
full runs are a few dollars per cloud. The free monthly requests cover one full
run on AWS and two on the others, and only if nothing else in the account uses them.

Oracle, for reference: Functions has 2 million invocations and 400,000 GB-seconds
free a month ([price list](https://www.oracle.com/cloud/price-list/)). Always Free
NoSQL is limited to 50 write units and to the
[Phoenix region](https://docs.oracle.com/en-us/iaas/nosql-database/doc/always-free-nosql-database-service.html).

## What could turn into a real charge

- **AWS.** On the [Free account plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier-plans.html)
  usage only spends credits. On the Paid plan it is billed once credits end.
  Joining AWS Organizations moves the account to the Paid plan by itself.
- **Azure.** The [free account](https://azure.microsoft.com/en-us/pricing/purchase-options/azure-account)
  has $200 for 30 days and does not charge the card. After the move to
  pay-as-you-go, everything above the free amounts is billed.
- **Google Cloud.** The [trial](https://docs.cloud.google.com/free/docs/free-cloud-features)
  has $300 for 90 days and is not billed. After an upgrade, usage is billed.
- **All three.** One log line per request is a million lines. The lab logs a line
  every 5 seconds instead. Retries multiply requests, so the generator stops after
  5. A generator outside the region pays for internet egress.
- **Leftovers.** The database and the generator VM cost money while they exist.
  Every run ends with a destroy, and a check that nothing is left.

## Before any deploy

1. Budget alert at $5 in each account, and the current plan written down.
2. Adapters written, each passing `internal/contract` against the real service.
3. Infrastructure as code per cloud, with instance ceilings and one command that
   deletes everything and then checks.
4. The API takes a secret header in the cloud. A public endpoint that writes to a
   paid database must not be open to anyone.
