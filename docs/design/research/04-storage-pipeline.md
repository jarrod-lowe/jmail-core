# Research 04: data store and background pipeline options (ap-southeast-2)

Researched 2026-12-21. Prices are **ap-southeast-2 (Sydney) on-demand list prices**,
taken from the AWS Price List API (`pricing.us-east-1.amazonaws.com/offers/v1.0/aws/<service>/current/ap-southeast-2/index.json`,
fetched 2026-12-21) unless stated otherwise. Feature facts are from AWS docs and What's New
posts, with dates. Anything marked **(unverified)** is from memory or a third party.

Cost scenario used throughout: **10 accounts, 5M messages of metadata, 500 GB of blobs,
3,000 messages/day (~90k/month)**, plus a one-off bulk import of 5M messages.

---

## 0. Headline findings

1. **DynamoDB is the only store that is both near-zero idle and directly drivable without
   Lambda** (Step Functions SDK integrations, EventBridge Pipes from Streams, API Gateway
   direct integrations). Estimated **~$8/month** at our scale, of which ~$4.50 is PITR.
2. **Aurora DSQL has changed a lot in 2026** and is now a credible relational option in
   Sydney: single-Region since 2026-02-11, multi-Region since 2026-12-10, foreign keys
   (2026-08-26), PL/pgSQL (2026-11-19), triggers (2026-12-17), sequences/identity
   (2026-02-13), JSONB (2026-06-08), PITR (2026-12-10), CDC GA (2026-07-08). Estimated
   **~$15-20/month**. It still needs Lambda (or other code) for every database touch, it has a
   3,000-row-per-transaction cap, and its CDC delivers only to Kinesis, which has a standing fee.
3. **Aurora PostgreSQL Serverless v2 with auto-pause is a poor fit.** The minimum idle time
   before pausing is 5 minutes, so a trickle of mail (3k/day) and RSS polls keep it awake. Awake
   cost is $0.20/ACU-hr, which is **~$36-73/month** at 0.5 ACU. Resume takes ~15 s, or 30 s+
   after 24 h paused. RDS Proxy stops it pausing at all.
4. **S3 is the system of record for raw MIME and attachments** (versioning, Object Lock in
   governance mode, lifecycle to Glacier Instant Retrieval, presigned or CloudFront signed
   URLs, conditional writes for idempotency). 500 GB costs **~$3.50-12.50/month** depending
   on tiering. S3 Tables (Iceberg) is not an OLTP store. It is at most an export or analytics
   sidecar.
5. **Lambda can't be avoided for MIME parsing, threading and index preparation**, but it
   can be held to about 3 small functions. Rust on Graviton has been GA since 2025-11-14.
   Step Functions **Express** (not Standard) should drive per-message work: Standard at
   $0.025/1k transitions would cost ~$20+/month for intake alone.
6. Hidden standing costs to design out: NAT gateway ($43/mo/AZ), interface endpoints
   ($9.49/mo/AZ each), RDS Proxy, Kinesis streams ($13-36/mo), Lambda Managed Instances, WAF
   web ACLs, Secrets Manager per-secret fees, CloudWatch dashboards and custom metrics, KMS CMKs.

---

## 1. Primary metadata store candidates

### 1.1 DynamoDB

#### Prices (Sydney, Price List API 2026-12-21)

| Item | Price |
|---|---|
| On-demand write request unit (WRU) | $0.71 / million |
| On-demand read request unit (RRU) | $0.1425 / million |
| Storage (Standard class) | first 25 GB-month free, then $0.285 / GB-month |
| Storage (Standard-IA class) | $0.114 / GB-month (WRU $0.89/M, RRU $0.178/M) |
| PITR (continuous backup) | $0.228 / GB-month |
| On-demand backup | $0.114 / GB-month |
| Restore | $0.171 / GB |
| Export to S3 (full or incremental) | $0.114 / GB |
| Import from S3 (new table only) | $0.171 / GB |
| Streams reads | 2.5M free/month, then $0.228 / million |
| Kinesis Data Streams CDC | $0.11385 / million change units (plus Kinesis's own fees) |
| Vector index: write / search | $0.59 / GB written; $0.00228 / GB searched |

- On-demand prices were cut by 50% in Nov 2024 (AWS Database Blog; post updated 2025-01-31).
- **PITR retention is configurable from 1 to 35 days** (What's New, 2025-01-07). The price
  doesn't depend on the window.
- Transactions: up to 100 items or 4 MB, at 2x WRU/RRU (long-standing limits; verify
  current figures). TTL deletes are free and appear in Streams, which suits trash expiry.
  Streams keep records for 24 h only, so they **cannot** be the client delta-sync log by
  themselves.
- **Native vector search went GA on 2026-08-05** in all commercial Regions (What's New
  2026-08). Caveats: on-demand tables only. Each `SearchVectors` call is scoped to one
  partition key value. Top-K is at most 100. Filters are exact-match only. **Fine-grained
  IAM (LeadingKeys) is not supported for SearchVectors**, so per-account isolation needs a
  separate index or table per account. Searches fail while an index backfills and after a
  PITR restore (buildwithaws.substack.com write-up, Aug 2026; verify in the developer guide).
  This belongs to the search research, but it matters if DynamoDB is chosen.

#### Fit to the domain

| Need | DynamoDB fit |
|---|---|
| Many message types: common core plus type detail | Good. Core item plus `DETAIL#<type>` item, or a typed attribute map. New types add item types without touching others. |
| Threads, labels on threads, list "Inbox by date" | Good with a GSI or sparse index per label (`ACCT#a#LABEL#inbox`, sort key `lastMsgAt`). Label changes rewrite index entries. |
| Split read state | Message item `unread` flag plus thread `unreadCount` / `latestRead`, updated in one transaction. |
| People with typed addresses | `PERSON#` items plus `ADDR#<type>#<value>` lookup items (unique by conditional put). |
| Strict per-account isolation | **Strong.** Partition key prefixed by account. IAM `dynamodb:LeadingKeys` condition per caller. Table-per-account is also possible at our scale (tens of tables), since PITR and storage are per GB. |
| Change log for delta sync | Build it ourselves: a per-account monotonically increasing `modseq` (counter item updated in the same transaction) and `CHANGE#<modseq>` items with a TTL, or a "state per item" model. Streams then fan out to search, AI and live updates. |
| Move, merge or split threads | Doable but procedural. Rewrite each message's `threadId` and index entries in batches of 100 or fewer per transaction, driven by Step Functions. |
| Hard delete | Easy per item. TTL for trash expiry. PITR still holds deleted data for up to the PITR window: pick the window deliberately and document it. |
| Point-in-time restore | PITR 1-35 days, restored to a **new table**. |
| Zero-downtime schema change | No DDL. Use versioned items, read-both/write-new, and lazy migration. Backfill with Scan or Distributed Map, or export to S3. New GSIs build online. |
| Ad-hoc queries | Poor. Every access pattern must be designed ahead. Search goes to a separate index. |

**Single table vs multi-table.** A single table per environment, keyed by account, gives
the fewest moving parts and one stream. Multi-table by feature fits "features stay apart"
(each feature owns its own table and stream) at no cost penalty, because there is no
per-table fee in on-demand mode. A reasonable middle ground is one table per feature (core,
messages, people, files), each account-partitioned. Table-per-account would let the bulk
import use `ImportTable` ($0.171/GB) and make "delete everything" a table drop. The downside
is that IaC has to create tables at runtime.

**Cost at scenario.** Estimate ~3-4 KB per message across all items and GSIs (core, detail,
thread membership, label index projections, dedupe key, change entries). That gives about
**15-20 GB**.

| Line | Estimate |
|---|---|
| Storage 20 GB (25 GB free) | $0 (40 GB would be ~$4.30) |
| PITR 20 GB | $4.56 |
| Intake writes: 90k msgs x ~25 WRU | $1.60 |
| User mutations: ~250k WRU | $0.18 |
| Reads: ~10M RRU | $1.43 |
| Streams | $0 (free tier) |
| **Monthly** | **~$8** |
| Bulk import, one-off: 5M x ~25 WRU = 125M WRU | **~$89** (or ~$3 via ImportTable if table-per-account and pre-shaped) |

Idle cost is storage plus PITR only (~$5).

### 1.2 Aurora DSQL

**Availability.** Single-Region clusters in Sydney since **2026-02-11**. Multi-Region
(Sydney/Melbourne as peer or witness) since **2026-12-10** (DSQL release notes). Public
endpoint `dsql.ap-southeast-2.api.aws` with IAM-token auth, so **no VPC or NAT is needed**.

#### Prices (Sydney)

| Item | Price |
|---|---|
| DPU | $9.00 / million (first 100k DPU/month free) |
| Storage | $0.36 / GB-month (first 1 GB free) |
| PITR storage | $0.11 / GB-month (not in free tier) |
| PITR restore | $0.022 / GB |
| AWS Backup warm / cold | $0.12 / $0.036 per GB-month |

It scales to zero (no DPU when idle), so the only standing cost is storage. The AWS pricing
page cites a TPC-C-derived benchmark of ~700k transactions per 100k DPU (~0.14
DPU/transaction). Its worked example is 1.3M DPU plus 15 GB, costing ~$15 (us-east-1
rates).

**PostgreSQL compatibility, as of December 2026** (release notes and the "Migrating from
PostgreSQL" page)

- Now supported: foreign keys (2026-08-26), triggers with PL/pgSQL functions (2026-12-17),
  PL/pgSQL functions and procedures (2026-11-19), sequences and identity columns
  (2026-02-13), JSON/JSONB (2026-05/06), partial and expression indexes, savepoints
  (2026-12-16), up to 1,000 schemas per database (2026-12-16), `ALTER TABLE DROP COLUMN`,
  `ADD CONSTRAINT NOT VALID` plus async validate, `CREATE INDEX ASYNC`.
- Still constrained:
  - Isolation is fixed at **Repeatable Read with optimistic concurrency**, so callers must
    retry on serialization errors.
  - **3,000 rows modified per transaction**, which affects thread merge and bulk delete.
  - One DDL statement per transaction, and DDL and DML can't be mixed in one transaction.
  - No temporary tables or `TRUNCATE`. One database per cluster. C collation only.
  - Connections last at most 1 hour.
  - Extensions such as pgvector and pg_trgm, and full-text search (`tsvector`), were not
    supported in earlier docs and nothing in the 2026 release notes adds them **(verify)**.
    Plan on search living outside the database.
- **CDC** (GA 2026-07-08) streams to **Kinesis Data Streams only**. In Sydney a provisioned
  shard is $0.0184/hr (**$13.43/month**) and an on-demand stream $0.049/hr (**$35.77/month**).
  For near-zero standing cost, use an application-written outbox or change table polled or
  read by our code instead of CDC.
- No HTTP Data API and no Step Functions or EventBridge Pipes integration. **Every read or
  write needs code** (Lambda with a pg driver plus the DSQL connector). A WebSocket connector
  exists for Postgres.js.
- PITR (2026-12-10) is off by default and restores to a new cluster.

**Fit to the domain.** This is the most natural model: relational threads, messages, labels
and people, FKs, joins for "one call per screen", SQL migrations, and row-level work
expressed as SQL. Account isolation is by an `account_id` column on every table, with
schemas per account possible (up to 1,000 schemas). Row-level security is not confirmed
**(verify)**. Delta sync can use a `modseq` per account maintained by a trigger, now that
triggers exist. The 3k-row limit means large merges and deletes must be chunked, just as in
DynamoDB.

**Cost at scenario.** Postgres rows plus indexes come to ~20-25 GB.

| Line | Estimate |
|---|---|
| Storage 25 GB | ~$8.64 |
| PITR 25 GB | $2.75 |
| DPU: intake ~90k tx x ~3 DPU + reads ~1.5M queries x ~0.3 DPU, about 0.7M less 0.1M free | ~$5.40 |
| **Monthly** | **~$15-17** (+$13.43 if CDC to Kinesis is used) |
| Bulk import, one-off: ~15M DPU | **~$135** (very uncertain; test in the DSQL Playground cost estimator) |

### 1.3 Aurora PostgreSQL Serverless v2, auto-pause to 0 ACU

#### Prices (Sydney)

| Item | Price |
|---|---|
| ACU-hour (standard) | $0.20 (IO-Optimized $0.26) |
| Storage | $0.11 / GB-month |
| I/O | $0.22 / million |
| Backup beyond free allocation | $0.023 / GB-month |
| RDS Data API | $0.42 / million requests (32 KB units) |
| RDS Proxy for Serverless v2 | $0.025 / ACU-hr; minimum ACU charge applies **(unverified: reported minimum of 8 ACU, ~$146/month)** |

**Auto-pause facts** (Aurora User Guide, "Scaling to Zero ACUs", fetched 2026-12-21):

- Requires PG 16.3+, 15.7+, 14.12+ or 13.15+. Pauses after **300 s minimum** (up to
  86,400 s) with no user connections.
- Resume takes ~**15 s**. After more than 24 h paused there is a "deeper sleep" and resume
  takes **30 s or more**.
- Data API requests resume the writer. **RDS Proxy prevents pausing**, as do logical
  replication, zero-ETL and global databases.
- AWS wakes the instance for maintenance and keeps it up at least 20 minutes afterwards.
  `pg_cron` jobs are skipped while paused.
- While paused, only storage and backups are billed.

**Networking.** The cluster lives in a VPC. With the **Data API**, Lambda and Step Functions
callers stay outside the VPC, so there is no NAT and no interface endpoints. Step Functions
has an SDK integration for `rds-data:ExecuteStatement`. The Data API needs a Secrets Manager
secret ($0.40/month).

**Fit.** Full PostgreSQL: FKs, triggers, RLS for account isolation, pgvector, tsvector FTS,
`LISTEN/NOTIFY`, logical decoding. It could fold metadata and search into one engine.

**Cost at scenario.** The problem is compute.

| Line | Estimate |
|---|---|
| Storage 25 GB + I/O (~5M) + Data API (~2M) + secret | ~$5 |
| Compute if awake 12 h/day at 0.5 ACU | ~$36 |
| Compute if awake 24 h/day at 0.5 ACU (likely, given steady mail and polls) | ~$73 |
| **Monthly** | **~$40-80** |

Pausing most of the day would need intake batched hourly, which breaks the 30 s arrival
target. The first request after idle takes 15-30 s or more.

### 1.4 S3 as a store

#### Prices (Sydney)

| Item | Price |
|---|---|
| Standard | $0.025 / GB-month |
| Intelligent-Tiering (FA / IA / Archive Instant) | $0.025 / $0.0138 / $0.005, plus monitoring $0.0025 per 1k objects (objects >= 128 KB only) |
| Glacier Instant Retrieval | $0.005 / GB-month (128 KB minimum billable size; retrieval fee applies) |
| PUT/COPY/POST/LIST | $0.0055 / 1k |
| GET | $0.0044 / 10k |
| Lifecycle transition to GIR / IA | $0.02 / $0.01 per 1k objects |
| S3 Tables storage | $0.0288 / GB-month, plus $0.025 / 1k objects monitored, plus compaction fees |

#### System of record for raw MIME and attachments (recommended in all stacks)

- Write-once, content-addressed or opaque-ID keys. **Conditional writes** (`If-None-Match:
  *`, Aug 2024; `If-Match`, Nov 2024; dates from memory) give idempotent intake without a
  lock.
- **Versioning plus Object Lock in governance mode** with a default retention (e.g. 30
  days) protects against accidental deletion. A dedicated "purge" role holding
  `s3:BypassGovernanceRetention` performs real hard deletes, so the protection doesn't
  conflict with "delete for good". Compliance mode would block hard delete, so avoid it.
- Lifecycle rules: transition to GIR after 30-90 days. `AbortIncompleteMultipartUpload` (e.g.
  1 day) cleans up abandoned uploads. `NoncurrentVersionExpiration` bounds the cost of
  versioning.
- Uploads: presigned PUT, or multipart with a presigned URL per part. Presigned POST with
  `content-length-range` enforces quota before upload. Downloads: presigned GET (expiry
  bounded by the signing credential's lifetime), or **CloudFront signed URLs or cookies**
  (key groups hold several public keys, so rotation is zero-downtime; the private key can
  live in SSM Parameter Store SecureString at no per-secret fee).
- **S3 Express One Zone is not needed**: it is single-AZ, costs more per GB, and we have no
  sub-10 ms requirement.
- **S3 Tables (Iceberg)** has commit latency in seconds and no point lookups or conditional
  row updates, so it is not an OLTP store. It could hold an analytical or export copy
  (e.g. DynamoDB incremental export to Iceberg for "export everything" or analytics) but is
  not needed for 0.1.
- **Plain S3 objects as the metadata store** (JSON per thread, with conditional writes for
  OCC) is technically possible and very cheap. But it gives no secondary indexes, listing
  "Inbox by date" needs our own index files, and delta sync is all custom. Not recommended.

#### Cost at scenario (500 GB, ~7M objects)

| Line | Estimate |
|---|---|
| All Standard | $12.50 |
| ~90% in GIR after 90 days | ~$3.50-4.50 (128 KB minimum inflates small objects) |
| Intake PUTs (~180k/month) | ~$1 |
| One-off lifecycle transition of ~7M objects to GIR | **~$140**. Avoid by writing imported history straight to GIR (or Intelligent-Tiering) at PUT time. |
| AWS Backup for S3 (warm $0.06/GB, i.e. $30/month) | **Avoid**. Versioning plus Object Lock plus optional cross-Region replication to Deep Archive is far cheaper. |

---

## 2. Pipeline and orchestration without Lambda where possible

### 2.1 Step Functions (Sydney)

- **Standard**: $0.025 per 1,000 state transitions (4,000 free/month). At ~10 states per
  message x 90k that is ~$22/month, **too expensive for per-message work**. Use it for
  long-running or rare flows only: bulk-import parent, thread merge, account delete, the
  trash purge job.
- **Express**: $1.00 per million requests plus $0.00001667 per GB-second (64 MB minimum,
  100 ms increments). A 2 s, 64 MB run costs ~$3 per million, so 90k messages cost
  ~**$0.30/month**. Express runs are at-least-once (asynchronous) and last at most 5 minutes,
  so the steps must be idempotent.
- **JSONata** query language and workflow variables (re:Invent 2024; from memory) remove most
  "glue Lambdas": string and date manipulation, mapping, and conditional logic in the
  state machine.
- **SDK integrations** cover DynamoDB (GetItem, PutItem, UpdateItem, Query and
  TransactWriteItems through the AWS SDK integration), S3 (GetObject/PutObject for small
  payloads), EventBridge PutEvents, SQS, SNS, `bedrock:InvokeModel` (optimized
  integration), RDS Data API, and Lambda.
- **Distributed Map** for the bulk import reads S3 inventory, CSV, JSON or **JSONL** item
  sources, runs up to 10,000 parallel child workflows, and supports item batching. With
  child workflows as Express and ~100 messages per batch, 5M messages is 50k child runs plus
  parent transitions, roughly **$5-10** in Step Functions charges.

### 2.2 EventBridge (Sydney)

| Item | Price |
|---|---|
| Custom events on a bus | $1.00 / million (64 KB chunks) |
| **Pipes** | $0.40 / million requests (filtered-out events are not charged; long-standing behaviour) |
| **Scheduler** | 14M invocations/month free, then $1.20 / million |
| Archive | $0.13 / GB |

Uses:

- **Scheduler** for RSS polling: one schedule per feed, or one per account fanning out.
  Free at our scale.
- **Pipes** from DynamoDB Streams (or SQS) to Step Functions Express, an EventBridge bus,
  SQS or API destinations, with filtering and optional enrichment (Lambda, Step Functions
  Express, API Gateway, API destination). This is the "features react to things" bus
  without Lambda.
- A custom bus carries domain events (`message.stored`, `thread.changed`,
  `account.created`). Rules target Step Functions, SQS and so on.

### 2.3 SQS (Sydney)

Standard queues cost $0.40 per million requests (1M free/month). FIFO costs $0.50 per
million. There is a newer fair-queue line at $0.10 per million. Use it as the **intake
buffer** ses-mail writes to (or an S3 put event), with redrive to a DLQ, so intake never
drops a message while we are down. A DLQ is free at rest. Alarm on its depth.

### 2.4 Can MIME parsing avoid Lambda?

**No, realistically.** There is no managed service that parses RFC 5322/MIME with charset
handling. SES inbound parses nothing beyond headers, and Step Functions and JSONata can't
decode base64 or quoted-printable bodies at scale. Payload limits also rule it out:
Step Functions 256 KB, EventBridge 256 KB, Pipes 6 MB. The minimal Lambda footprint is:

1. **parse-message**: S3 raw MIME in; normalised core, type detail, and attachments split
   to S3 out. Rust or Go on arm64, 256-512 MB.
2. **thread-and-people** resolver: In-Reply-To/References/subject lookups and person
   upserts. Could be Step Functions plus DynamoDB SDK calls with JSONata if the threading
   logic stays simple. Realistically it is one Lambda for testability, since "strictly
   test-first" favours code over ASL for non-trivial logic.
3. **index-prepare**: extracts text for search and embeddings, and calls the search store.
   Possibly merged with 1.
4. With DSQL or Aurora (without Step Functions to Data API), add a **data-access Lambda**
   for every DB step.

Everything else (fan-out, retries, DLQs, schedules, summaries via `bedrock:InvokeModel`,
cleanup) can be Step Functions, Pipes, EventBridge and SQS.

---

## 3. Lambda itself (Sydney prices)

| Item | Price |
|---|---|
| Requests | $0.20 / million |
| x86 compute | $0.0000166667 / GB-second |
| **arm64 (Graviton) compute** | **$0.0000133334 / GB-second (20% cheaper)** |
| Provisioned concurrency (arm) | $0.0000041888 / GB-second standing, **avoid** |
| SnapStart | cache $0.0000015046 / GB-second (standing while a version is cached) plus restore $0.0001398 / GB. Python and .NET only. |
| **Durable functions** | $0.0000087 per durable operation, $0.28 / GB written, $0.17 / GB-month stored. **No charge while paused**, no standing fee. |
| Event poller units (ESM provisioned mode) | $0.231 / hour, **avoid** (use default ESM mode) |
| **Lambda Managed Instances** | EC2 instance price plus a **15% management fee** (e.g. c6g.xlarge $0.02664/hr fee alone). Instances run continuously, so this is **standing cost; not relevant**. |

- **SnapStart** supports Java 11+, Python 3.12+ and .NET 8+ (Python and .NET since Nov 2024;
  23 more Regions June 2025; container images July 2026). It is available in all commercial
  Regions except NZ and Taipei, so **Sydney is included**. Not for Node, Rust or Go, which
  don't need it.
- **Rust GA on Lambda: 2025-11-14**, all Regions. Typical cold starts, from general
  knowledge **(unverified figures)**: Rust/Go on `provided.al2023` arm64 ~20-60 ms init;
  Node ~150-300 ms; Python ~150-400 ms (more with heavy imports); Java without SnapStart
  1 s or more.
- **Durable functions**: GA 2025-12-02 (us-east-2). **Sydney is included** from 2025-12-18.
  Runtimes: Python 3.13/3.14, Node 22/24, Java 17+ (2026-04-22). They are an alternative to
  Step Functions Standard for long multi-step flows written as code (e.g. bulk import per
  account, thread merge), and fit "test-first" better than ASL.
- The free tier of 1M requests and 400k GB-seconds a month makes Lambda effectively free at
  our steady-state volume. The free-tier model changed for new accounts in July 2025
  **(verify the current terms)**.

**Lambda cost at scenario.** Parse at 512 MB and ~200 ms, plus thread/people and index at
256 MB and ~100 ms each, comes to ~0.15 GB-s per message. 90k messages is ~13.5k GB-s, about
**$0.20/month** (before free tier). Bulk import of 5M messages is ~750k GB-s, about **$10**.

---

## 4. Hidden standing costs (Sydney, monthly at 730 h)

| Item | Price | Monthly | Avoid by |
|---|---|---|---|
| **NAT gateway** | $0.059/hr + $0.059/GB (AWS Network Firewall pricing page example; EC2 price file not parsed) | **$43.07 per AZ** + data | Keep Lambda out of VPCs. Use the Data API or DSQL public IAM endpoint. |
| **Interface VPC endpoint** | $0.013/hr per AZ + $0.01/GB | **$9.49 per endpoint per AZ** (e.g. 4 endpoints x 2 AZs = $76) | Don't use a VPC. Gateway endpoints for S3 and DynamoDB are free. |
| Public IPv4 address | $0.005/hr | $3.65 each | No EC2 or NAT. |
| **KMS customer-managed key** | $1/key-month (rotations add up to 2 billed versions, so up to $3); requests $0.03/10k | $1-3 per key | AWS-owned or AWS-managed keys (free) for DynamoDB, S3 SSE-S3 and SQS. S3 Bucket Keys if a CMK is used. |
| **Secrets Manager** | $0.40/secret-month + $0.05/10k calls | $0.40 each | SSM Parameter Store standard SecureString (free tier, `aws/ssm` key). Aurora Data API forces one secret. |
| CloudWatch alarm | $0.10/alarm-month (high-res $0.30, composite $0.50) | ~$1-2 for 10-20 alarms | Keep alarms few. |
| CloudWatch dashboard | $3/dashboard-month after the first 3 (long-standing; not in the parsed lines) | $0-3 | Up to 3 dashboards free. |
| CloudWatch custom metrics | $0.30/metric-month (first 10k) | Adds up quickly with high-cardinality dimensions | Embedded Metric Format with care, or logs-based metrics. |
| CloudWatch Logs ingest | **$0.67/GB** (Standard class, Sydney) + $0.033/GB-month storage | ~$1-3 | Set retention. Use the Infrequent Access class. Avoid verbose logs. |
| WAF | $5/web ACL + $1/rule + $0.60/M requests (long-standing; not parsed) | $6+ | **CloudFront flat-rate Free plan** ($0, launched Nov 2025) bundles WAF, DDoS protection, Route 53 DNS and log ingestion for one distribution, with 1M requests and 100 GB a month. Pro tier is $15. |
| Route 53 hosted zone | $0.50/zone-month (first 25) | $0.50 | Unavoidable for a custom domain; included in the CloudFront flat-rate plans. |
| CloudFront pay-as-you-go | 1 TB/month free (perpetual) | $0 at our scale | |
| **RDS Proxy** | $0.025/ACU-hr with a minimum | ~$146 **(unverified minimum)** | Don't use it. It also blocks auto-pause. |
| **Kinesis Data Streams** (needed for DSQL CDC or DynamoDB-to-Kinesis) | provisioned shard $0.0184/hr; on-demand stream $0.049/hr | **$13.43 / $35.77** | Use DynamoDB Streams (no hourly fee) or an outbox table. |
| Lambda provisioned concurrency, SnapStart cache, Managed Instances, ESM provisioned pollers | see §3 | Standing | Don't enable. |
| EventBridge Scheduler | 14M free | $0 | |
| DynamoDB provisioned capacity | per hour | Standing | On-demand mode. |

---

## 5. Backup and export

- **DynamoDB**:
  - **PITR** ($0.228/GB-month, 1-35 days, restores to a new table).
  - On-demand backups ($0.114/GB-month).
  - AWS Backup: warm $0.114, cold $0.0342 per GB-month. Cross-Region copies; logically
    air-gapped vaults ~15% dearer.
  - **Export to S3** ($0.114/GB, full or incremental) in DynamoDB JSON or Amazon Ion. It
    doesn't consume read capacity and needs PITR on.
  - Import from S3 into a new table ($0.171/GB) from CSV, DynamoDB JSON or Ion.
- **Aurora DSQL**: PITR (since 2026-12-10, $0.11/GB-month, up to 35 days, restore to a new
  cluster). AWS Backup since GA (warm $0.12, cold $0.036 per GB-month), with Organizations
  backup policies (2026-04-21).
- **Aurora PG**: continuous backup free up to the cluster's storage size within the
  retention period, then $0.023/GB-month. Snapshot export to S3 as Parquet ($0.013/GB).
- **S3**: versioning plus Object Lock (governance) plus lifecycle is the cheap protection.
  Optional cross-Region replication to Glacier Deep Archive for disaster recovery. AWS
  Backup for S3 ($0.06/GB-month warm, $0.042 tiered) is **~$21-30/month for 500 GB, too
  costly** for our goals.
- **User-facing export (mbox/EML)**: raw MIME is already EML in S3. An export job (Step
  Functions plus Lambda or Distributed Map) streams objects into mbox or zip in S3 and returns
  a presigned URL. Metadata export can be DynamoDB incremental export or a SQL `COPY` to JSON.

---

## 6. Plausible storage and pipeline stacks

All three share: **S3 for raw MIME and attachments** (versioned, Object Lock governance,
lifecycle to GIR, presigned or CloudFront signed URLs), **SQS intake buffer with DLQ**,
**EventBridge bus plus Scheduler**, **Step Functions Express per message**, Standard or
Lambda durable functions for long flows, **2-3 Rust/Go arm64 Lambdas** (parse,
thread/people, index), no VPC, and AWS-owned keys. Costs exclude search, AI, API Gateway,
auth and the client.

### Stack A: DynamoDB-native (lowest cost, fewest Lambdas)

Flow: SQS or S3 event, then Pipe, then SFN Express. Express runs [parse Lambda, then
thread/people Lambda, then DynamoDB `TransactWriteItems` via the SDK integration, then
EventBridge `message.stored`]. DynamoDB Streams feed a Pipe (with filters) that drives search
indexing, summary workflows and live-update fan-out. The per-account `modseq` and change items
give delta sync.

| Line | Monthly |
|---|---|
| DynamoDB | ~$8 |
| S3 | ~$4.50-13.50 |
| Pipeline (SFN Express, EventBridge, Pipes, SQS, Lambda) | ~$1-2 |
| CloudWatch (logs + 10 alarms) | ~$2-3 |
| Route 53 | $0.50 |
| **Total** | **~$16-27** (~$10 idle, almost all data at rest) |
| Bulk import, one-off | ~$100-120 (DynamoDB writes dominate) |

Weakness: hand-built access patterns, delta sync and migrations. Thread merge and split are
procedural.

### Stack B: Aurora DSQL relational

Flow: SQS, Pipe, SFN Express, then Lambdas doing the SQL in one transaction (message,
thread, people, labels, plus a `changes` row written by a trigger). An outbox table is read
by a scheduled or Pipe-driven poller instead of CDC to Kinesis, avoiding $13-36/month.
EventBridge carries domain events.

| Line | Monthly |
|---|---|
| DSQL | ~$15-17 |
| S3 | ~$4.50-13.50 |
| Pipeline | ~$1-2 |
| CloudWatch | ~$2-3 |
| Route 53 | $0.50 |
| **Total** | **~$23-36** (~$15 idle) |
| Bulk import, one-off | ~$140+ (uncertain) |

Strength: a relational model, FKs, triggers, SQL migrations and ad-hoc queries.
Weaknesses: OCC retries, the 3k-row cap, Lambda on every DB path, and young features (triggers
4 days old, PITR 11 days old).

### Stack C: Aurora PostgreSQL Serverless v2 plus Data API (for completeness)

Flow: SFN Express calls `rds-data:ExecuteStatement` directly, with no Lambda for simple DB
steps. pgvector and tsvector could also replace a separate search store.

| Line | Monthly |
|---|---|
| Aurora (compute mostly, since the cluster rarely pauses) | ~$40-80 |
| S3 + pipeline + observability | ~$8-18 |
| **Total** | **~$50-100**. Only worth it if it removes a separate search service that would itself cost more. |

It also brings a 15-30 s or longer cold resume and AWS-scheduled maintenance wake-ups.

**Recommendation for the architecture shortlist**: carry **A (DynamoDB)** and **B (DSQL)**
forward as genuine candidates. Mention C only as the "single Postgres does everything
including search" variant with its cost penalty stated.

---

## Sources

- AWS Price List API, ap-southeast-2 offer files for AmazonDynamoDB, AuroraDSQL, AmazonRDS, AmazonS3, AWSLambda, AmazonStates, AWSEvents, AWSQueueService, AmazonVPC, awskms, AWSSecretsManager, AmazonCloudWatch, AmazonKinesis, AWSBackup, AmazonCloudFront, plus global AmazonRoute53 (fetched 2026-12-21).
- [Aurora DSQL release notes](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/release-notes.html) (entries to 2026-12-17)
- [Aurora DSQL: Migrating from PostgreSQL / compatibility](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/working-with-postgresql-compatibility-unsupported-features.html)
- [Aurora DSQL endpoints and quotas](https://docs.aws.amazon.com/general/latest/gr/dsql.html); [What's New 2026-02: DSQL in additional Regions](https://aws.amazon.com/about-aws/whats-new/2026/02/amazon-aurora-dsql-additional-aws-regions)
- [Aurora DSQL pricing](https://aws.amazon.com/rds/aurora/dsql/pricing/) (worked examples, benchmark DPU per transaction)
- [Aurora Serverless v2 auto-pause](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-serverless-v2-auto-pause.html)
- [Aurora PostgreSQL Data API (What's New 2023-12)](https://aws.amazon.com/about-aws/whats-new/2023/12/amazon-aurora-postgresql-rds-data-api)
- [DynamoDB configurable PITR (2025-01-07)](https://aws.amazon.com/about-aws/whats-new/2025/01/amazon-dynamodb-configurable-point-in-time-recovery-periods)
- [DynamoDB on-demand price reduction (AWS Database Blog)](https://aws.amazon.com/blogs/database/new-amazon-dynamodb-lowers-pricing-for-on-demand-throughput-and-global-tables/)
- [DynamoDB vector search GA (What's New 2026-08)](https://aws.amazon.com/about-aws/whats-new/2026/08/amazon-dynamodb-vector-search/); [third-party limits summary](https://buildwithaws.substack.com/p/dynamodb-now-does-vector-search)
- [Lambda durable functions launch (2025-12)](https://aws.amazon.com/about-aws/whats-new/2025/12/lambda-durable-multi-step-applications-ai-workflows); [14 more Regions incl. Sydney (2025-12)](https://aws.amazon.com/about-aws/whats-new/2025/12/lambda-durable-functions-14-additional-regions); [16 more Regions + Java (2026-04)](https://aws.amazon.com/about-aws/whats-new/2026/04/lambda-durable-functions-16-new-regions)
- [Lambda SnapStart docs](https://docs.aws.amazon.com/lambda/latest/dg/snapstart.html); [SnapStart Python/.NET 23 Regions (2025-06)](https://aws.amazon.com/about-aws/whats-new/2025/06/aws-lambda-snapstart-python-net-functions-23-regions); [SnapStart containers (2026-07)](https://aws.amazon.com/about-aws/whats-new/2026/07/aws-lambda-snapstart-container/)
- [Lambda Rust GA (2025-11)](https://aws.amazon.com/about-aws/whats-new/2025/11/aws-lambda-rust)
- [Lambda Managed Instances](https://docs.aws.amazon.com/lambda/latest/dg/lambda-managed-instances.html); [launch blog](https://aws.amazon.com/blogs/aws/introducing-aws-lambda-managed-instances-serverless-simplicity-with-ec2-flexibility)
- [Step Functions Distributed Map](https://docs.aws.amazon.com/step-functions/latest/dg/state-map-distributed.html); [JSONL support](https://aws.amazon.com/blogs/compute/introducing-jsonl-support-with-step-functions-distributed-map)
- [CloudFront flat-rate plans (What's New 2025-11)](https://aws.amazon.com/about-aws/whats-new/2025/11/aws-flat-rate-pricing-plans); [docs](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/flat-rate-pricing-plan.html)
- [AWS Network Firewall pricing (Sydney NAT example)](https://aws.amazon.com/network-firewall/pricing/); [NAT gateway pricing docs](https://docs.aws.amazon.com/vpc/latest/userguide/nat-gateway-pricing.html)
