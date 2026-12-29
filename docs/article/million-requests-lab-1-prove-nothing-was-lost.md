---
title: "million-requests-lab, part 1: a million requests, and proof that none was lost"
slug: million-requests-lab-1-prove-nothing-was-lost
date: 2026-12-29
summary: "The same Go code on one machine, on AWS and on Azure. What a burst does to a small payments-style API, how every accepted event is checked against the database, and why the two cloud results are not a ranking."
series: million-requests-lab
part: 1
repo: https://github.com/narditech/million-requests-lab
---

# A million requests, and proof that none was lost

One million requests a day sounds like a lot. It is about 12 per second on average, and about 60 at a peak of five times the average. At 1 KB each, that is 1 GB a day. One API and one database handle it, and calling it big data would be wrong.

The hard version is different: the million arrives in four minutes, part of the system stops in the middle, clients retry, and afterwards someone asks whether every accepted payment is in the database exactly once. This lab is about that question. The events, accounts and amounts are fictional.

I ran the same code in three places: a million requests on one local machine, and a first, small run of 10,000 on AWS and on Azure. Nothing was lost in any of them. The two cloud runs are not a ranking, and a good part of this article is about why.

<figure class="dgm"><style>
.dgm{margin:1.6rem 0;padding:1rem;border:1px solid var(--line);border-radius:10px;background:var(--card)}
.dgm svg{width:100%;height:auto;display:block}
.dgm figcaption{margin-top:.6rem;font-size:.85rem;color:var(--mut);text-align:center}
.dgm .box{fill:var(--paper2);stroke:var(--line);stroke-width:1.2}
.dgm .t{fill:var(--ink);font:600 15px system-ui,sans-serif;text-anchor:middle}
.dgm .s{fill:var(--mut);font:12px system-ui,sans-serif;text-anchor:middle}
.dgm .lbl{fill:var(--copper);font:600 12px system-ui,sans-serif;text-anchor:middle}
.dgm .arr{stroke:var(--copper);stroke-width:1.8;fill:none;marker-end:url(#ahm1)}
.dgm .dash{stroke:var(--faint);stroke-width:1.4;fill:none;stroke-dasharray:5 4;marker-end:url(#ahm1)}
</style><svg viewBox="0 0 760 285" role="img" aria-label="The load generator posts events to the API, the API puts them in a queue and answers 202, a worker writes one row per event id, and verify compares the accepted ids with the stored rows"><defs><marker id="ahm1" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" fill="var(--copper)"/></marker></defs>
<rect class="box" x="8" y="40" width="126" height="84" rx="10"/><text class="t" x="71" y="74">loadgen</text><text class="s" x="71" y="94">fixed send times</text>
<rect class="box" x="182" y="40" width="96" height="84" rx="10"/><text class="t" x="230" y="74">API</text><text class="s" x="230" y="94">202 = promise</text>
<rect class="box" x="326" y="40" width="120" height="84" rx="10"/><text class="t" x="386" y="66">queue</text><text class="s" x="386" y="86">Redis · SQS</text><text class="s" x="386" y="103">Service Bus</text>
<rect class="box" x="494" y="40" width="92" height="84" rx="10"/><text class="t" x="540" y="74">worker</text><text class="s" x="540" y="94">acks last</text>
<rect class="box" x="634" y="40" width="118" height="84" rx="10"/><text class="t" x="693" y="66">database</text><text class="s" x="693" y="86">PostgreSQL</text><text class="s" x="693" y="101">DynamoDB</text><text class="s" x="693" y="116">Cosmos DB</text>
<path class="arr" d="M134 82 H177"/><path class="arr" d="M278 82 H321"/><path class="arr" d="M446 82 H489"/><path class="arr" d="M586 82 H629"/>
<rect class="box" x="300" y="196" width="172" height="58" rx="10"/><text class="t" x="386" y="222">verify</text><text class="s" x="386" y="241">accepted = stored?</text>
<path class="dash" d="M71 124 V225 H295"/><path class="dash" d="M693 124 V225 H477"/>
<text class="lbl" x="180" y="215">ids answered with 202</text><text class="lbl" x="588" y="215">every row</text>
</svg><figcaption>The API, the worker, the generator and verify are the same everywhere. Only the queue and the database change.</figcaption></figure>

## Three rules that make the proof possible

**A 202 is a promise.** The API answers 202 only after the queue has the event. If it cannot promise, it answers with an error, and the client tries again.

**The queue delivers at least once.** The worker acknowledges a message after the row is written. If it dies between the two, the message comes back and is processed again.

**The event id is the primary key.** That makes the second delivery harmless. On Azure, the write is a plain create, and a conflict means that the work was already done:

```go
_, err = c.container.CreateItem(ctx, azcosmos.NewPartitionKeyString(e.ID), body, nil)
var res *azcore.ResponseError
if errors.As(err, &res) && res.StatusCode == http.StatusConflict {
	return false, nil
}
return err == nil, err
```

DynamoDB does the same with a conditional put. No adapter is trusted because it looks right: each one passes the same contract test, in which the first delivery of every message fails on purpose, and concurrent copies of one batch must add up to one.

## Measuring without fooling myself

Many load tests wait for an answer before they send the next request. When the server stalls, the test stalls with it, sends less, and reports a good average for a bad minute.

This generator fixes the send time of each request in advance, and latency counts from that moment and not from when the request left:

```go
due := start.Add(time.Duration(float64(req) * interval))
time.Sleep(time.Until(due))
```

If the system freezes for ten seconds, every request that was due in those ten seconds shows the delay.

The other half is `verify`. It reads back every row and compares ids and amounts with the events that got a 202. A run passes only if nothing is missing, nothing is there twice and no amount is wrong. In every run, 2% of the requests are duplicates that I send on purpose.

## The million, on one machine

First, everything on one virtual machine with 4 vCPUs: generator, API, Redis, two workers and PostgreSQL. I ran it in two modes. In *queue* mode the API answers when the queue has the event. In *direct* mode it writes to the database before it answers.

| Scenario | Mode | Requests | Achieved per second | p50 | p99 | Max | Lost or repeated |
|---|---|---:|---:|---:|---:|---:|---:|
| The million | queue | 1,000,000 | 4,000 | 1.8 ms | 9.3 ms | 104 ms | 0 |
| The million | direct | 1,000,000 | 4,000 | 1.2 ms | 13.2 ms | 144 ms | 0 |
| Pushed to 8,000 per second | queue | 120,000 | 7,820 | 16.3 ms | 344 ms | 361 ms | 0 |
| Pushed to 8,000 per second | direct | 120,000 | 6,225 | 2,327 ms | 4,260 ms | 4,285 ms | 0 |
| Database frozen for 10 s | queue | 60,000 | 2,000 | 1.3 ms | 8.2 ms | 57 ms | 0 |
| Database frozen for 10 s | direct | 60,000 | 2,000 | 3.8 ms | 10,224 ms | 10,352 ms | 0 |

*One run per line. Latency counts from the moment the request was due.*

The queue did not make a healthy system meaningfully faster. At 4,000 per second, writing straight to PostgreSQL was just as good. The queue earned its place in two cases: past the limit of direct writes, and when the database stopped. With the database frozen for ten seconds, callers in direct mode waited up to ten seconds, and 506 attempts got a 503 before a retry was accepted. In queue mode callers noticed nothing, and the rows were written late.

That is the honest argument for a queue here. It buys time, and the price is that "accepted" and "stored" are now two different moments.

These numbers describe that machine and not a capacity. The generator competes with the server for the same four vCPUs.

## The same code in two clouds

| Part | AWS | Azure |
|---|---|---|
| API | Lambda behind a function URL | Container Apps, 1 to 10 copies |
| Queue | SQS | Service Bus, Basic |
| Worker | Lambda, started by the queue | Container Apps, scaled by queue length |
| Database | DynamoDB, on demand | Cosmos DB, serverless |
| Load generator | a small EC2 machine in the region | a Container Apps job in the region |
| Region | Ohio | Belgium Central |

Both took the same first step on December 29, 2026: 10,000 requests at 80 per second, for 125 seconds, once.

| | AWS | Azure |
|---|---:|---:|
| Requests accepted | 10,000 | 10,000 |
| Unique events accepted and stored | 9,800 and 9,800 | 9,800 and 9,800 |
| Lost, repeated or with a wrong amount | 0 | 0 |
| Refused with 429 and accepted on a retry | 152 | 0 |
| API latency, p50 | 17.7 ms | 11.3 ms |
| API latency, p95 | 25.9 ms | 18.2 ms |
| API latency, p99 | 68.6 ms | 31.0 ms |
| Slowest request | 631 ms | 1,304 ms |
| From accepted to stored, p50 | 13.4 s | 57 ms |
| From accepted to stored, p99 | 34.1 s | 250 ms |

## Why this is not Azure against AWS

It is tempting to read the last two lines as a result. They are mostly the result of a setting.

The AWS account was new, and new accounts can start with a low ceiling. This one could run 10 functions at the same time, for the API and the worker together. The API took most of them, and the worker was refused 40 times. The worker was not busy: 1,009 calls of about 9 ms are under ten seconds of work in more than two minutes. The likely cause of the 13 seconds is the queue trigger slowing down after those refusals. One run does not prove it. A run with a higher limit would, and I have asked for one.

The setups are different in other ways too:

- **One function answers one request. One container answers many.** At this rate the API needed up to 10 functions on AWS, and at most 2 copies on Azure.
- **Azure started warm.** One copy of the API and one of the worker were already up. On AWS, 9 API functions and one worker function started cold during the run.
- **The regions and the price lists are not the same.**
- **It was one run each.** The rules I set for a comparison ask for three, at different hours, and at three sizes.

What the two runs do show is narrower and still useful. The same API, worker and checks run on both, changing only the queue and the database adapters, and no event was lost or repeated on either.

One number in the Azure column deserves suspicion as well: 1 request in 1,000 took more than a second. This run does not explain it.

## What only the real account showed

Before touching Azure I had tested the real images on my side, with the official Cosmos DB emulator and Redis standing in for Service Bus. The template compiled without a warning. The real account still found four problems:

1. **A new default.** Container Apps environments now start in an express mode that has no jobs and no file shares. The template has to ask for the other mode.
2. **An allowed region can still say no.** Of the five regions open to the subscription, two had no room for a new Cosmos DB account that day, and a third refused the containers.
3. **Created does not mean visible.** The deployment ended, and a moment later the command that starts the job said that the job did not exist.
4. **My log vanished.** The container ended before `tee` had written the file. The test passed and left an empty log, and I do not count a pass that I cannot read. I fixed it and ran the test again.

The fourth is the one I keep. The exit code was zero. It would have been easy to go on.

## Leaving nothing behind

Each cloud has one script with `plan`, `up`, `load`, `down` and `check`. `plan` changes nothing and says what would be created. `down` deletes everything, and `check` then asks each service directly whether anything of the lab is left. It fails if it finds something, and also if it could not look, because "I could not check" is not the same as "it is clean".

On Azure the script also refuses to start in a subscription that has no spending limit, unless it is told otherwise.

## What is still open

- 100,000 and then 1,000,000 requests in each cloud, three runs per step.
- The same AWS test with a higher concurrency limit, to confirm or discard the explanation above.
- The slowest requests on Azure.
- Google Cloud, with the same code and the same rules.

The code, the templates and the raw result of every run are in the repository. If a number here does not match a file in `results/`, the file is right.
