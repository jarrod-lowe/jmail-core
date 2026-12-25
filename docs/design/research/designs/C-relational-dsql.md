# Candidate C: Relational core on Aurora DSQL

> **Superseded on search and on the summary model (2026-12-25).** Messages have
> several vectors, not one, search is no longer one hybrid call, and E is no longer
> the fallback. How search
> works now is in [SEARCH-DESIGN.md](../../SEARCH-DESIGN.md) and
> [what that means for each candidate](../../ARCHITECTURE-CANDIDATES.md#what-the-search-result-means-for-each-candidate).
> Haiku 5.5 isn't available to this account, so its costs here are too low: see
> [the new figures](../03-search-ai.md#7f-re-costed-for-haiku-45-2026-12-25).
> The list of spikes to run before choosing is superseded too: see
> [where they stand](../../ARCHITECTURE-CANDIDATES.md#spikes-and-checks-for-the-build).
> The rest is kept as written on 2026-12-21.

## One-line pitch

Put every piece of message metadata in one serverless Postgres-compatible
database (Aurora DSQL), reach it through a few coarse Go Lambdas, and use SQL
for threading, people, filters, bulk changes, catch-up and hard delete. S3
holds the bytes, S3 Vectors handles text and meaning-based search, and AppSync
Events pushes "something changed" nudges.

## Philosophy and when you'd pick it

- **The data is relational, so model it that way.** Messages, threads,
  labels, people, addresses and accounts are entities with foreign keys.
  "Move this message to that thread", "merge these two people" or "every
  unread message from anyone at this person's addresses, labelled X" become
  one `UPDATE` or one `SELECT ... JOIN`, not a set of hand-built DynamoDB
  access patterns and denormalised copies to keep in step.
- **Code over configuration.** DSQL has no HTTP Data API and no
  Step Functions or Pipes integration, so every database touch is our own
  code in a Lambda. This candidate leans into that: a few coarse Lambdas,
  one shared Go data-access module, and very little glue in ASL, VTL or
  APPSYNC_JS. It's the easiest candidate to develop test-first. It isn't the
  one with the fewest Lambdas.
- **One source of truth with transactions.** A message, its thread change,
  its people, its label counts and its change-log entry all commit together
  or not at all.
- **Pick it if** you value fast change later (move, merge, split, people
  management, rules, ad hoc queries for debugging and export) more than the
  lowest possible bill, and you're happy to own the DSQL constraints:
  optimistic concurrency retries, a 3,000-row transaction cap, and no
  full-text search inside the database.
- **Don't pick it if** cost per GB matters most. DSQL storage costs about 3x
  DynamoDB's, so idle cost at full scale is the highest of the
  near-zero-standing candidates.

## Diagram

```mermaid
flowchart LR
  subgraph Sources
    SES[ses-mail EventBridge rule]
    SCH[EventBridge Scheduler<br/>RSS per feed]
  end
  subgraph Intake
    QIN[SQS intake queue + DLQ]
    QRSS[SQS rss-fetch queue + DLQ]
    LRSS[λ rss-fetch]
    LIN[λ intake<br/>copy, parse, thread, people]
  end
  subgraph Stores
    S3R[(S3 raw + files<br/>versioned, Object Lock)]
    DSQL[(Aurora DSQL<br/>metadata, change log,<br/>outbox, AI ledger)]
    S3V[(S3 Vectors<br/>index per account)]
  end
  subgraph Background
    QEN[SQS enrich queue + DLQ]
    LEN[λ enrich<br/>embed, index, summarise]
    BR[Bedrock<br/>Titan V2 + Haiku 5.5 au.]
    LMT[λ maintenance<br/>outbox sweep, purge, trash expiry]
  end
  subgraph Client-facing
    CF[CloudFront<br/>web app + signed downloads]
    HAPI[API Gateway HTTP API<br/>JWT + IAM routes]
    LAPI[λ api]
    EV[AppSync Events<br/>/u/sub channels]
  end
  COG[Cognito Essentials]
  CL[Web / mobile clients]
  TP[Trusted processes<br/>IAM SigV4]

  SES --> QIN --> LIN
  SCH --> QRSS --> LRSS --> LIN
  LIN --> S3R
  LIN --> DSQL
  LIN --> QEN --> LEN
  LEN --> BR
  LEN --> S3V
  LEN --> DSQL
  LMT --> DSQL
  LMT --> S3R
  LMT --> S3V
  LIN -. nudge after commit .-> EV
  LEN -. nudge .-> EV
  LAPI -. nudge .-> EV
  CL --> CF
  CL --> HAPI --> LAPI
  TP --> HAPI
  LAPI --> DSQL
  LAPI --> S3V
  LAPI --> BR
  CL -- WebSocket --> EV
  COG --> HAPI
  COG --> EV
  CF --> S3R
```

## Components by concern

### Intake & idempotency

- ses-mail's existing EventBridge rule targets an **SQS queue that we own**
  (4-day retention, DLQ after 3 receives, alarm on depth). If we're down, the
  message waits in the queue, which meets "intake never drops a message".
- `intake` Lambda (SQS event source, small batches, `ReportBatchItemFailures`):
  1. Resolve recipient address(es) to account(s) through our own
     `address_route` table (ses-mail sends the address, not our IDs).
  2. Copy raw MIME from ses-mail's bucket into our bucket under an opaque key
     derived from `(account, source, dedup key)`, using `If-None-Match: *`,
     so a retry doesn't create a second object.
  3. Parse the MIME in a streaming way (carried-over Go code), and store
     attachments and large bodies as separate S3 objects.
  4. **One DSQL transaction**: `INSERT INTO message ... ON CONFLICT
     (account_id, source_type, dedup_key) DO NOTHING`, plus the type detail
     row, thread resolution, person/address upserts, thread aggregates, label
     counts, a change-log row, the per-account `modseq` bump, and an `outbox`
     row for downstream work.
  5. After commit, send the enrich job to SQS and publish a nudge to
     AppSync Events.
- Dedup keys per type: email uses Message-ID, falling back to a hash of the
  raw MIME when it's missing. RSS uses feed URL + entry GUID. The unique
  constraint does the work, so a redelivery commits nothing, and the step
  that re-sends downstream work runs again safely.
- **RSS**: an EventBridge Scheduler schedule per feed (free at our scale)
  puts a message on `rss-fetch` SQS. `rss-fetch` does a conditional GET
  (ETag/Last-Modified) and calls the same intake core in-process for each
  entry.
- Optimistic concurrency conflicts (SQLSTATE `40001`) are retried in code
  with jitter (up to about 5 attempts). After that, the SQS message goes back
  on the queue.

### Raw/file storage

- One S3 bucket per environment. Versioning and **Object Lock in governance
  mode** (for example 30 days default retention). Only the purge role has
  `s3:BypassGovernanceRetention`, so "delete for good" still works.
- Keys are `acct/{accountId}/blob/{opaqueId}`. Objects are immutable. A
  lifecycle rule moves them to Glacier Instant Retrieval after 90 days, and
  bulk-imported history is written straight to GIR.
  `AbortIncompleteMultipartUpload` is set to 1 day.
- Upload: `POST /v1/uploads` checks quota in DSQL, records a `pending` blob
  row and returns a presigned PUT (or multipart). Finalising marks the row
  `ready`. The maintenance job expires pending rows and objects.
- Download: the api Lambda checks access and that the blob isn't deleted,
  then returns a short-lived **CloudFront signed URL**. Key groups allow
  rotation with no downtime, the private key lives in SSM SecureString, and a
  key-age alarm warns when rotation is due (carried over).
- Derived text (cleaned body text for search and summaries) is also stored
  as an S3 object, so it can be re-indexed without re-parsing.

### Metadata store & data model sketch

Aurora DSQL, single-Region cluster in ap-southeast-2 (public IAM endpoint, no
VPC). Shared tables, with `account_id` as the **leading column of every
primary key and index**. Not one schema per account: DSQL caps a database at
**1,000 tables** (quotas page, checked 2026-12-21), and with about 30 tables
per account that would break at roughly 30 accounts.

| Table | Key | Notes |
|---|---|---|
| `account` | `account_id` | quota, features, limits, protocol settings |
| `account_member` | `account_id, user_sub` | room for shared and multiple accounts later |
| `account_state` | `account_id` | `modseq` counter: the per-account serialisation point |
| `address_route` | `address` (normalised) | address → account, used by intake and later by sending |
| `message` (core) | `account_id, message_id` | `type`, `thread_id` (FK), `sent_at`, `received_at`, `from_address_id`, `subject`, `preview`, `has_attachments`, `is_read`, `is_outbound`, `raw_blob_id`, `dedup_key`, `modseq`, `deleted_at` |
| `message_address` | `account_id, message_id, role, address_id` | to, cc, bcc; drives "to:" filters and person filters |
| `email_detail`, `rss_detail`, later `sms_detail`... | `account_id, message_id` (1:1 FK) | owned by the type's feature; MIME structure summary, header refs; the full header JSON is in S3 to save DSQL storage |
| `email_ref` | `account_id, header_message_id` | Message-ID → message, or a placeholder pointing at a thread (for out-of-order arrival) |
| `thread` | `account_id, thread_id` | `last_message_at`, `unread_count`, `message_count`, `snippet`, `summary_id`, `merged_into` (alias), `modseq`, `deleted_at` |
| `label`, `thread_label` | `account_id, label_id` / `account_id, label_id, last_message_at, thread_id` | built-in labels are rows; `thread_label` carries the sort key so "label X by date" is an index range scan |
| `label_count` | `account_id, label_id` | total and unread, kept in the same transaction |
| `person`, `address` | `account_id, person_id` / `account_id, address_id` | `address(type, value, person_id, auto_created)`; an address belongs to a type |
| `change_log` | `account_id, modseq, entity_type, entity_id` | `op`, compacted after 90 days |
| `outbox` | `account_id, job_id` | downstream work not yet confirmed done |
| `ai_ledger` | `account_id, month` | token budget |
| `summary` | `account_id, thread_id` | latest thread summary and model metadata |

DSQL facts this relies on (release notes in research 04, quotas and
`ALTER TABLE` pages checked 2026-12-21): foreign keys, PL/pgSQL, triggers,
identity/sequences, JSONB, savepoints and partial indexes are supported.
Isolation is fixed at Repeatable Read with optimistic concurrency. Limits:
**3,000 rows and 10 MiB modified per transaction**, **5-minute maximum
transaction time**, 60-minute connections, 24 indexes per table, 2 MiB rows,
one DDL statement per transaction (and no DDL mixed with DML), no extensions,
B-tree indexes only, no temporary tables, C collation.

### Threading

- **Email**: look up `In-Reply-To` and every `References` ID in `email_ref`.
  A hit gives the thread. Referenced IDs we haven't seen get placeholder rows
  pointing at the chosen thread, so a parent that arrives later finds its
  thread (JWZ-style containers in a table). If the references hit **two
  different threads**, intake merges them: a small merge happens inline, and
  a large one is handed to the maintenance job (see below). Fallback: a
  normalised subject plus a participants match within a time window, using
  an index on `(account_id, norm_subject, last_message_at)`.
- **RSS**: thread per feed or per article, by a type rule. **Others later**:
  each type registers its own resolver, and the core only needs a `thread_id`.
- **Move**: `UPDATE message SET thread_id = $new`, then recompute both
  threads' aggregates with one `SELECT ... GROUP BY`.
- **Merge**: repoint messages, union the labels, set `merged_into` on the old
  thread so reads and client IDs resolve straight away, then delete the old
  thread later.
- **Split**: create a thread and move the chosen messages.
- **The 3,000-row cap** (which also counts change-log rows, the counter row
  and rows touched by `ON DELETE CASCADE`) means moving more than about
  1,400 messages must be **chunked**. The `merged_into` alias keeps the
  half-done state readable. Chunks run as idempotent steps from the
  maintenance Lambda. Email threads rarely get that big, but a per-feed RSS
  thread can.

### People

- A person is created automatically for each new address (`auto_created`).
  An address belongs to a type, and the same phone number can appear once
  for `sms` and once for `call`.
- **Merge** is `UPDATE address SET person_id = $survivor WHERE person_id =
  $loser`, plus an alias row, in one transaction. Nothing is denormalised,
  and search expands a person to their addresses at query time, so nothing
  needs re-indexing.
- A person filter is a join: `message_address JOIN address ON person_id`.

### Search

- **Exact-only queries** (label, read, flagged, type, sender, recipient,
  person, date) are pure SQL using composite B-tree indexes, sorted by date
  with keyset pagination. DSQL is good at this and S3 Vectors can't do it.
- **Text and meaning-based search**: one S3 Vectors `ENHANCED` index per
  account. Each message has one vector (Titan V2, 512–1,024 dims), BM25
  full-text keys (`subject`, `body`, `from_display`) and **only immutable
  filter metadata** (type, address IDs for from and to, sent date, thread ID).
  Labels, read and flagged state stay out of the vectors, so a label change
  never rewrites a vector.
- **How the two are joined** (inside the api Lambda):
  1. Expand any person in the query to address IDs (SQL).
  2. Embed the query text (Titan V2, about 100 ms).
  3. Call `QueryVectors` in hybrid mode with the immutable filters
     pre-applied, top-K about 300–1,000.
  4. Run one SQL statement: `SELECT ... FROM unnest($ids) WITH ORDINALITY
     r(id, rank) JOIN message m ... WHERE m.account_id = $acct AND <label,
     read, flagged filters> AND m.deleted_at IS NULL ORDER BY rank`. This
     applies the mutable filters, drops anything deleted since it was
     indexed, and fetches display fields.
  5. Group by thread when the client asks for thread results.
- **Highlighting**: S3 Vectors returns no highlights. The Lambda asks for
  the full-text metadata back (`returnMetadata`) and highlights query terms
  itself, using the same tokeniser and a Snowball stemmer, then builds
  snippets. Terms work well. Phrases and stemming are approximate.
- Weakness: a very selective label filter combined with text can lose recall
  through over-fetch. Mitigate by raising top-K or by paging with S3 Vectors'
  next token. The fallback (dropped candidate E) is Tantivy index files on
  S3 if BM25 quality falls short.

### AI summaries & budget cap

- `enrich` Lambda reads from the SQS enrich queue (DLQ, reserved
  concurrency of about 5). For each message it reads the cleaned text from
  S3, embeds it, calls `PutVectors`, and marks it indexed in DSQL.
- **Thread summaries are debounced**: the job is delayed about 5 minutes,
  and is skipped if the thread received a newer message (a newer job is
  queued). The summary is updated incrementally (previous summary plus new
  messages), using `bedrock:InvokeModel` on **Claude Haiku 5.5 via the `au.`
  geo profile** (Sydney and Melbourne only), with thinking off or at low
  effort, and Bedrock data retention set to `none`.
- **Ledger**: before each call, `UPDATE ai_ledger SET tokens = tokens + $est
  WHERE account_id = $a AND month = $m AND tokens + $est <= cap RETURNING`.
  If no row comes back, defer the job (summaries stop, indexing carries on
  using its own cheaper allowance). Actual usage is reconciled after the
  call. The ledger row is a contention point, but enrich runs at low
  concurrency.
- **Account-wide backstop**: AWS Budgets' "block Bedrock" action
  (re:Invent 2026-12-01) updates an SCP when the budget hits 100%.

### Client API

- **Front: API Gateway HTTP API → one coarse `api` Lambda.** AppSync with
  Lambda resolvers was rejected for this candidate. Every field would resolve
  through Lambda anyway, because there's no DSQL data source. GraphQL would
  add $4/M, per-field resolver fan-out (N+1 calls, or batch-resolver
  complexity), POST-only requests that defeat HTTP caching, and a second
  layer of schema to keep in step with the SQL. AppSync's main strength,
  Lambda-free resolvers, doesn't apply to DSQL. HTTP API gives a built-in
  JWT authoriser (Cognito) and IAM auth on separate route sets
  (`/v1/...` and `/iam/v1/...`) pointing at the same Lambda, for $1.29/M and
  no standing cost.
- Purpose-designed JSON protocol, with the version in the path (`/v1`) and
  `protocolVersion` in the startup response:
  - `GET /v1/startup`: account, features, limits, labels with counts, and the
    first inbox page, from about 4 SQL statements on one connection.
  - `GET /v1/threads?label=&fields=&after=`: sparse fieldsets, keyset
    pagination, and position jumps using `label_count` plus date seeks.
  - `GET /v1/threads/{id}`: the thread, its messages and signed body/file
    URLs, in one round trip.
  - `POST /v1/threads:bulk`: up to 500 items, per-item results. Each item is
    checked first, then the OK set is written in one transaction (or in
    chunks if over the row cap).
  - `GET /v1/search`, `GET /v1/changes`, `POST /v1/uploads`, and later
    `POST /v1/messages:send`.
- GETs return an ETag based on `modseq` and support 304 responses.
- A small fixed set of error kinds, reported per request or per item:
  `invalidArgument`, `notFound`, `forbidden`, `conflict`, `overQuota`,
  `rateLimited`, `cannotCalculateChanges`, `unavailable`, `internal`.
- New features add routes in their own Go package, registered with the
  router. The core router doesn't change.

### Catch-up sync & live updates

- **Ordering under optimistic concurrency**: every writing transaction runs
  `UPDATE account_state SET modseq = modseq + 1 WHERE account_id = $a
  RETURNING modseq`, and stamps its entity rows and change-log rows with that
  value. DSQL detects write-write conflicts at commit, so two concurrent
  transactions for the same account can't both commit. The second gets
  `40001` and retries, taking the next value. **Commit order therefore
  equals modseq order per account**, with no gaps visible to readers.
  Commit-order hazards don't arise. DSQL sequences are deliberately *not*
  used for this, because they are cached and not ordered by commit.
- A changes query reads `change_log WHERE modseq > $since` and the current
  `account_state.modseq` in the **same snapshot**, so `newState` covers
  exactly what was returned. The window logic (changed items in or entering
  the client's window, IDs leaving it, the new lower bound) works as in
  research 02 §6. If `since` is older than the 90-day compaction horizon,
  the API returns `cannotCalculateChanges` and the client reloads its window.
- The cost of this design is that all writes for one account are
  serialised. With DSQL commit latency in the tens of ms, that allows tens
  of transactions per second per account, far above hundreds of messages a
  day. Bulk import batches about 50 messages per transaction, with one modseq
  per batch.
- Where a transaction reads a row it doesn't write but depends on it, use
  `SELECT ... FOR UPDATE` to add the row to conflict checking (DSQL's
  protection against write skew).
- **Live push without CDC**: DSQL CDC delivers only to Kinesis, which costs
  $13–36 a month standing, so it isn't used. Instead, **the writer publishes
  after commit**: intake, enrich, api and maintenance call the AppSync Events
  HTTP publish endpoint with IAM SigV4 (no API key), sending
  `{accountId, modseq}` to `/u/{sub}` for each account member (members cached
  in Lambda memory for about 60 s). The `onSubscribe` handler is pure
  APPSYNC_JS: `ctx.identity.sub` must equal the channel segment. No data
  source is needed.
- **Safety net**: a nudge lost to a crash after commit is harmless, because
  clients call `changes` on reconnect, on wake, when a tab gains focus, and
  every 2–5 minutes while open. The outbox sweeper also re-publishes when it
  finishes stuck jobs.

### Auth

- **People**: Cognito user pool (Essentials tier: passkeys, TOTP or email
  MFA; 10k MAU free forever), `AllowAdminCreateUserOnly` for invite-only.
  The account is created **lazily on the first `/v1/startup`**, with an
  idempotent insert and default quota, so no Cognito trigger Lambda is
  needed.
- **Trusted processes** (ses-mail, tests, scripts): IAM SigV4 on `/iam/v1`
  routes. The api Lambda maps the caller's role ARN to allowed accounts
  through an allow-list table.
- **Per-account checks**: every request resolves `(caller, accountId)` to a
  membership row before anything else. The Go data layer only exposes query
  functions that take an `AccountScope`, and every SQL statement leads with
  `account_id`. A CI check rejects SQL without it, and a cross-account test
  suite runs against the real test cluster.
- **No database row-level security.** DSQL's `ALTER TABLE` grammar has no
  `ENABLE ROW LEVEL SECURITY` (docs checked 2026-12-21), and a third-party
  test in January 2026 found RLS unsupported
  ([Classmethod](https://dev.classmethod.jp/articles/dsql-rls-unsupport/)).
  Defence in depth comes from **separate IAM-mapped database roles per
  Lambda**: api can't `DELETE` from core tables, and only maintenance's purge
  role can. S3 and S3 Vectors use per-account prefixes and indexes, with
  optional session-tag ABAC.
- DSQL auth tokens are generated **locally** (SigV4 presign, no network
  call) by `aws-sdk-go-v2/feature/dsql/auth` when the connection opens.

### Background work, retries & DLQs

- Every queue (intake, rss-fetch, enrich, purge) has a DLQ, a depth alarm
  and a runbook. Optimistic concurrency retries happen in process, and
  anything else goes through SQS redelivery.
- **Transactional outbox**: work is recorded in the same transaction as the
  data change. The fast path sends to SQS right after commit. An EventBridge
  Scheduler run every 5 minutes calls the **maintenance** Lambda, which
  re-sends outbox rows older than 5 minutes and not acknowledged. Every
  consumer is idempotent, so duplicates do no harm.
- Long or rare flows (large merges, account delete, trash expiry, bulk
  import orchestration) are chunked into idempotent steps by maintenance. A
  Step Functions Standard workflow (Distributed Map) drives the Gmail import,
  invoking intake in batches.

### Delete/trash/retention & hard delete of derived data

- Trash is a label plus `trashed_at`. The daily maintenance run hard-deletes
  anything past the retention period. Retention rules per type or label
  (for example call recordings) are rows in a policy table, applied by the
  same job.
- **Hard delete** (from the user or from expiry):
  1. Set `deleted_at` on the thread and its messages, write tombstone change
     rows, and nudge. The thread vanishes and downloads are refused at once.
  2. The purge job, in chunks of at most about 2,500 rows per transaction,
     deletes bottom-up (details, addresses, refs, then messages, then the
     thread). Deleting bottom-up, rather than relying on `CASCADE`, keeps
     each transaction under the row cap.
  3. Delete the S3 objects and all their versions (purge role bypasses
     governance retention).
  4. `DeleteVectors` in batches of 500, and delete the summary rows.
  5. Change-log tombstones keep IDs only, and are compacted at 90 days.
- PITR and backup copies keep deleted data until they age out (35 days at
  most). This should be documented as the honest meaning of "gone for good".

### Backup, PITR, export

- DSQL PITR is turned on (off by default; 35 days; $0.11/GB-month). It
  restores to a **new cluster**, and the recovery runbook repoints
  configuration (an SSM parameter) at the new cluster endpoint. AWS Backup
  is available for longer retention if wanted.
- S3: versioning, Object Lock (governance) and noncurrent-version expiry.
  Optional replication to another Region in Deep Archive.
- **Export**: an export job streams `SELECT`s into JSONL per entity and
  writes mbox/EML from the raw objects into an export prefix, with a signed
  link. Plain SQL makes ad hoc and full exports simple. The schema is
  documented, so a `pg_dump`-style logical export also works.

### Observability

- Structured JSON logs, OpenTelemetry traces to X-Ray (lean: no ADOT
  collector layer on every function), and one CloudWatch dashboard.
- Key metrics: optimistic concurrency retry rate per code path, DSQL DPU and
  storage (CloudWatch DSQL metrics), DLQ depths, outbox age, nudge publish
  failures, AI ledger use, and search latency split by stage.
- About 10–15 alarms, plus log anomaly detection on errors. The canary
  check is a `GET /iam/v1/canary/{messageId}` that ses-mail's canary calls
  to confirm arrival and inbox placement.

### Feature extensibility

- **A new message type** adds `<type>_detail`, a dedup-key rule, a thread
  resolver and a text extractor for search, in its own Go package and its
  own migration files. Core tables and other types stay untouched.
  Cross-type search works straight away, because filters live on `message`
  and full text is generic metadata keys.
- **A new feature** adds its own tables (prefixed and owned by it) and
  routes, and reacts to things that happen elsewhere by subscribing to
  outbox events: the outbox dispatcher fans job types out to per-feature
  queues, or to an EventBridge bus once there are several. Features read
  other features' data only through exported Go interfaces, not through
  each other's tables. Code review and an import-boundary lint enforce this,
  because the database itself won't stop a cross-feature join.

### IaC, environments & CI

- Terraform plus a Makefile (carried over): `_shared`, `test` and `prod`.
  Each developer can have their own DSQL cluster at no idle compute cost (20
  clusters per account per Region). `make deploy ENV=test` from the laptop.
  Prod deploys only from the pipeline.
- **Schema migrations are expand/contract**, run by a `migrate` Lambda
  invoked by the pipeline *before* new code goes out:
  - One DDL statement per file and transaction.
  - `CREATE INDEX ASYNC` (non-blocking); wait with `sys.wait_for_job`.
  - `ADD COLUMN` is nullable and without a default; set the default
    afterwards, and backfill in chunks of 3,000 rows or fewer.
  - There's no `ALTER COLUMN TYPE`, so changing a type means adding a new
    column, backfilling it, switching reads and dropping the old one.
  - New FK and `CHECK` constraints are added `NOT VALID`, then
    `ALTER TABLE ASYNC ... VALIDATE`.
  - A dropped column still counts toward the 1,600-column lifetime limit per
    table.

  Old and new code run side by side between the expand and contract steps.
- CI: `gofmt`, `golangci-lint`, `govulncheck`, `sqlfluff`, a SQL
  `account_id` linter, tflint, checkov, gitleaks, markdownlint and cspell.
  Unit tests run against Postgres in Docker for speed. **Integration tests
  run against the real DSQL test cluster**, because Docker Postgres doesn't
  reproduce optimistic concurrency, the row caps or the DDL rules.

## Lambda inventory

| Lambda | Language | Why it can't be a direct integration |
|---|---|---|
| `api` | Go | Every read and write goes to DSQL, which has no HTTP Data API or AppSync/API Gateway integration. It also does search fusion, highlighting and signed URLs. |
| `intake` | Go | MIME parsing, threading and people logic, and the DSQL transaction. |
| `rss-fetch` | Go | HTTP fetch with conditional GET, feed parsing, then calls the intake core in-process. It could be merged into `intake` as a second handler. |
| `enrich` | Go | Prompt building, the DSQL ledger and index flags. Bedrock and S3 Vectors calls could be Step Functions, but each one sits between DSQL reads and writes. |
| `maintenance` | Go | Outbox sweep, chunked purge and merge, trash and retention expiry, change-log compaction, pending-upload cleanup. All of it is DSQL work. |
| `migrate` | Go | Runs the schema migrations against DSQL from the pipeline. |

That's six functions, which could be built from one Go module as several
binaries (or one binary with a handler switch). Lambda-free pieces: SQS,
Scheduler, HTTP API auth, AppSync Events `onSubscribe` (APPSYNC_JS), Cognito
(no triggers), Step Functions for the import orchestrator, CloudFront.

**Language: Go on `provided.al2023` arm64.**

- `pgx` is a mature, fast Postgres driver, and AWS ships the DSQL auth token
  generator (`feature/dsql/auth`), plus connector helpers.
- Cold starts are around 20–60 ms init (unverified figure from research 04),
  with no SnapStart needed.
- The previous attempt's MIME, charset, `textproc` and S3 Vectors code is Go
  and carries over directly.
- Static types suit the `AccountScope` enforcement.

Connections: one connection per execution environment, opened lazily, with a
token generated when it opens, and replaced after about 50 minutes (DSQL's
limit is 60). Tens of concurrent Lambdas sit far below the 10,000-connection
and 100-connections-per-second quotas, so no proxy or pool service is needed.

Runner-up: TypeScript on Node 22, which has the Postgres.js and node-postgres
DSQL connectors and could share types with the web client. It loses on cold
start and on code carried over.

## Cost estimate

Scenario: 10 accounts, 5M messages, 500 GB blobs, 3k messages/day (90k/month),
about 300k API requests per month. Sydney prices from research 02–04.
DSQL size is assumed to be about 25 GB including indexes (about 5 KB per
message with full headers moved out to S3).

| Line | Idle / month | Normal / month |
|---|---|---|
| DSQL storage 25 GB × $0.36 (first GB free) | $8.64 | $8.64 |
| DSQL PITR 25 GB × $0.11 | $2.75 | $2.75 |
| DSQL DPU (intake about 90k tx, about 1.5M reads, less 100k free; idle is only the 5-minute sweeper) | ~$0.10 | ~$5.40 |
| S3 500 GB (about 90% in GIR) + PUTs/GETs | ~$4.50 | ~$6 |
| S3 Vectors (10 × about 5 GB) + PUTs + queries | ~$3.30 | ~$3.60 |
| Lambda (arm64, about 0.2 GB-s per message plus API) | $0 | ~$0.50 |
| API Gateway HTTP API (300k requests) | $0 | ~$0.40 |
| AppSync Events (about 100k operations and connection-minutes) | $0 | ~$0.20 |
| SQS, Scheduler, CloudFront (free plan or pay-as-you-go), Cognito | $0 | ~$0.10 |
| CloudWatch (logs, about 12 alarms, 1 dashboard) | ~$1.50 | ~$3 |
| Route 53 hosted zone | $0.50 | $0.50 |
| **Infrastructure subtotal** | **~$21** | **~$31** |
| Bedrock: Titan embeddings (about $0.23 per account) + Haiku 5.5 summaries (debounced, bulk mail skipped: about $1.25–2.50 per account) | $0 | ~$15–27 |
| **Total** | **~$21** | **~$46–58** |

- Almost all of the idle cost is **data at rest**, and DSQL storage is the
  largest single line (3x DynamoDB per GB).
- A **single account** at full history costs about **$4–5 idle and $8–10 in
  normal use** including AI, which meets the $10–20 target. The 10-account
  figure is over it, but grows with use and data, not with time.
- **One-off Gmail import per account** (500k messages, 50 GB):
  - DSQL about 1.5M DPU, about $13.50 (very uncertain; research 04
    estimated about $135 for all 5M messages; measure in a spike).
  - S3 PUTs and storage about $4–6.
  - S3 Vectors PUTs about $1.10.
  - Lambda about $1, Step Functions about $1.
  - **AI about $115** with Haiku 5.5 on full history, or about $25–35 if
    only recent threads are summarised and old ones are embedded only.
  - **About $20 before AI, about $45–135 with AI.**

## Responsiveness

| Path | Expected | Notes |
|---|---|---|
| Startup | 150–300 ms warm; 0.6–1.2 s cold | Cold = Go init (about 50 ms) + TLS and IAM connect to DSQL (about 100–300 ms, **unverified, spike**) + about 4 queries. DSQL reads are local in-Region (single-digit ms each). |
| Open thread | 80–200 ms warm | One thread and its messages via join; signed URLs computed locally. |
| Typical call (label, mark read, bulk of 40) | 50–150 ms | Writes pay DSQL commit latency (tens of ms); conflict retries rare. |
| Search | 0.4–1.5 s | Query embedding about 100 ms + S3 Vectors hybrid 100 ms–1 s + SQL join about 20 ms + highlighting. Exact-only search 50–150 ms. |
| Intake-to-visible | 1–5 s | SQS poll + parse + transaction + nudge. Indexing and summary minutes later (debounce). |
| Cold-start exposure | api Lambda after idle; DSQL itself has no resume delay | Unlike Aurora Serverless v2 (about 15 s resume), DSQL scales to zero without a wake-up delay. |

## How it fares against the concept

- ✅ **Idempotent intake**: a unique `(account, type, dedup_key)` constraint,
  plus conditional S3 puts.
- ✅ **Never lose a message**: our SQS queue with a DLQ holds messages until
  committed, and raw MIME goes under Object Lock before metadata is written.
- ✅ **Delta catch-up**: a per-account modseq on a serialising counter row
  gives exact commit order, and changes are read in one snapshot.
- ✅ **Live updates within seconds**: the writer publishes to AppSync Events
  after commit, and catch-up is the safety net. ⚠️ A post-commit crash delays
  that one nudge until the client's next catch-up.
- ✅ **Mixed-type threads**: `message.thread_id` doesn't care about type, and
  type detail lives in side tables.
- ✅ **Move, merge and split later**: plain `UPDATE`s with aggregate
  recompute. ⚠️ Chunking is needed above about 1,400 messages.
- ✅ **Hard delete**: cascades by explicit SQL, and every derived store is
  keyed by message ID. ⚠️ Chunked, and PITR keeps copies for up to 35 days.
- ✅ **Export**: SQL to JSONL, raw objects to mbox/EML.
- ⚠️ **Strict account isolation**: enforced in code (`AccountScope`, SQL
  lint, tests) and per-Lambda DB roles. There's no database RLS.
- ✅ **Zero-downtime schema change**: async index and constraint validation,
  and expand/contract. ⚠️ No `ALTER COLUMN TYPE` and no `ADD COLUMN ...
  DEFAULT`; backfills must be chunked.
- ✅ **One-person maintainability**: nothing to patch or vacuum, six
  functions, one language.
- ✅ **Test-first ease**: logic in plain Go and SQL, with no ASL or VTL to
  test. ⚠️ There's no local DSQL emulator, so behaviour tests need the real
  cluster.
- ✅ **Real test environment deployable from a laptop**: clusters cost
  nothing idle, so there can be one per developer.
- ✅ **Region-portable**: DSQL, S3 Vectors, AppSync Events and Bedrock geo
  profiles exist in many Regions. The `au.` profile name is set per Region in
  config.
- ✅ **One call per screen, bulk and startup**: SQL joins make these natural.
- ⚠️ **Search highlighting**: done by the app, and approximate for phrases.
- ⚠️ **Cost at $10–20**: met per account, but about $21 idle and about $46–58
  in normal use at 10 full accounts.
- ✅ **Encryption, MFA, AI staying in AWS**: DSQL, S3 and SQS encrypted with
  AWS-owned keys, Cognito MFA and passkeys, Bedrock `au.` with zero
  retention.

## Strengths

- The most natural model for the domain. Threads, people and labels stay
  correct under move, merge and split without denormalised copies to repair.
- Ad hoc SQL for debugging, export, migrations and future rules ("auto-label
  messages matching X" becomes a `WHERE` clause).
- Transactions make every multi-entity change atomic. Delta sync ordering is
  provably exact with a single counter row.
- Exact filters, sorting, counts and position jumps come from the database,
  so S3 Vectors is used only for what it's good at.
- No idle compute anywhere. DSQL has no resume delay, unlike Aurora
  Serverless v2.
- Few, coarse, single-language functions, with logic as plain code that is
  easy to test first.

## Weaknesses and risks

- **DSQL storage cost** ($0.36/GB, 3x DynamoDB) makes this the most
  expensive candidate when idle at full data. It depends on keeping bulky
  header and MIME data in S3.
- **3,000-row and 10 MiB transaction caps and the 5-minute transaction
  limit** force chunking for big merges, deletes, backfills and bulk import,
  with resumable job logic to write and test.
- **All writes for an account serialise on its counter row.** That's fine
  for normal use, but bulk import and heavy background enrichment will see
  conflict retries, which need tuning.
- **No RLS, extensions, GIN or FTS**: isolation is application-enforced, and
  all text search depends on S3 Vectors full-text, which is only 5 weeks old.
- **Lambda on every request**, so cold starts plus DSQL connection setup hit
  the first request after idle.
- **DSQL is young and changing quickly**: triggers 4 days old, PITR 11 days
  old. There's no local emulator, and some ORM and migration tools
  mis-handle the one-DDL-per-transaction rule.
- Pushing nudges after commit is best effort. It relies on clients catching
  up correctly, which has to be tested well.
- DPU cost for bulk import is poorly known (estimates range 10x).

## Open questions / spikes to run before choosing

1. **Cold path**: time Go Lambda init plus DSQL TLS and IAM connect plus a
   startup query set in Sydney. Target: under 1 s cold, under 300 ms warm.
2. **DPU cost**: import 50k real messages through the intake transaction,
   and run a day's API mix. Measure DPU per message and per read, then scale
   up to verify the $5/month and $13.50-per-import figures.
3. **Counter-row contention**: concurrent intake burst plus enrich plus user
   bulk ops on one account. Measure the `40001` retry rate and p99 latency.
4. **Online DDL under load**: run `CREATE INDEX ASYNC`, add a column and do
   a chunked backfill while intake runs. Check for disruption or conflict
   storms, and pick a migration tool that respects one DDL per transaction.
5. **S3 Vectors hybrid quality**: BM25 on real mail, recall with selective
   post-filters, and latency on a 500k-vector index (shared with candidates
   A and B).
6. **Storage per message** in DSQL with the proposed indexes (validates the
   25 GB assumption).
7. **Confirm RLS status** with AWS. If it arrives, add it as a second
   isolation layer.
8. Whether AppSync Events IAM publish from Lambda adds noticeable latency to
   writes (can it be fire-and-forget?).

## What carries over from the previous attempt

- **Change-log idea** (counter plus change rows in the same transaction,
  retention horizon, `cannotCalculateChanges`), now with SQL rows instead of
  DynamoDB items. The single-partition, LSI 10 GB problem goes away.
- **Go libraries**: the streaming MIME parser, charset fallback and
  lossy-decode flag, truncation, previews, `textproc` (clean, strip,
  chunk), logging and tracing helpers, Bedrock and S3 Vectors clients.
- **Blob subsystem**: presigned PUT and multipart uploads, CloudFront signed
  downloads with key-group rotation and the key-age alarm, pending-blob
  expiry, soft delete then async purge. Versioning goes back **on**, with
  Object Lock, because uploads no longer need the PUT extension.
- **Two auth paths** (Cognito JWT and IAM SigV4 on parallel routes) with a
  principal allow-list.
- **Ways of working**: Terraform and Makefile layout, `make reset
  --dry-run`, `make get-token`, a Terraform-managed test user, an
  independent-client end-to-end suite, and the CI checks from the email and
  libs repos.
- **Fixes**: real dedup on intake (the old import had none), References and
  out-of-order threading, per-thread rather than per-message summaries,
  push actually built, keyword search added, and about 6 coarse Lambdas
  instead of about 28 per-method ones with Lambda-to-Lambda hops.

---

Web checks (2026-12-21):
[DSQL quotas and limits](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/CHAP_quotas.html)
(10k connections, 100 connections/s, 3,000 rows and 10 MiB per transaction,
5-minute transactions, 60-minute connections, 1,000 tables, 24 indexes per
table);
[DSQL ALTER TABLE](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/alter-table-syntax-support.html)
(no RLS, no `ALTER COLUMN TYPE`, `NOT VALID` plus async validate);
[DSQL migration guide](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/working-with-postgresql-compatibility-unsupported-features.html)
(Repeatable Read, one DDL per transaction, `CREATE INDEX ASYNC`, triggers and
PL/pgSQL);
[Classmethod RLS test, January 2026](https://dev.classmethod.jp/articles/dsql-rls-unsupport/).
