# Candidate D: Event-sourced core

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

Each account's history is an append-only, gapless event log in DynamoDB. Every
screen, the search index, people and summaries are projections built from that
log. AppSync serves reads straight from the projections, and one command Lambda
appends events.

## Philosophy and when you'd pick it

The concept's hardest later features are all rewrites of history in a
state-based store: move, merge and split threads, merge people, catch a client
up after any length of time, add a message type, add a feature that needs to
see everything that has already happened. In an event-sourced design they stop
being rewrites. Each is a new event, and any new view is a new projection that
replays the log from sequence 0. The log also gives an audit trail for free
(who or what changed a thread, and why), and one total order per account, so
delta catch-up and live updates fall out of "what has happened since sequence N".

The design is pragmatic, not purist:

- **The hot views are updated inline.** The command path writes the events and
  the rows they change (thread list, message rows, labels, address and
  Message-ID lookups) in one DynamoDB transaction. That gives read-your-writes
  and makes new mail visible in seconds. These inline projections can still be
  rebuilt from the log.
- **Everything slow is asynchronous** (search, people stats, summaries, purge
  fan-out). Each async projection keeps its own checkpoint and catches up from
  the log.
- **Content in the log is encrypted with per-message data keys**, so "delete
  for good" can be done by destroying keys (crypto-shredding) and also by
  redacting the events in place.

**Pick it if** you value the ability to reshape data later, through threading
fixes, merges, new projections and new message types, over the simplest day-1
model, and you're happy writing domain logic as pure "decide" and "apply"
functions. **Don't pick it if** you want the fewest concepts to learn and
operate: events, projections, checkpoints, upcasters and key management are
all extra ideas one maintainer has to hold.

## Diagram

```mermaid
flowchart LR
  subgraph Sources
    SES[ses-mail EventBridge rule]
    SCH[EventBridge Scheduler<br/>RSS polls, later]
  end
  SES --> IQ[SQS intake queue + DLQ<br/>owned by jmail]
  SCH --> IQ
  IQ --> INT[λ intake<br/>parse, thread, append]
  INT --> RAW[(S3 raw + files<br/>versioned, Object Lock)]
  INT -->|TransactWrite:<br/>events + inline views| EV[(DynamoDB events<br/>per-account seq)]
  INT --> VIEW[(DynamoDB views<br/>threads, messages, labels,<br/>people, sync index)]
  KEYS[(DynamoDB keys<br/>wrapped per-message DEKs)] -.-> INT
  KMS[KMS: 1 CMK<br/>wraps account KEKs] -.-> KEYS
  EV -->|Streams| PIPE[EventBridge Pipe<br/>filter]
  PIPE --> BUS[EventBridge bus<br/>domain events]
  BUS --> PQ[SQS FIFO per projection<br/>group = account]
  PQ --> PROJ[λ projector<br/>search, people, purge]
  PROJ --> S3V[(S3 Vectors ENHANCED<br/>index per account)]
  PROJ --> TITAN[Bedrock Titan V2 embed]
  BUS --> SFN[Step Functions Express<br/>summary: ledger, Haiku 5.5 au.]
  SFN --> VIEW
  BUS -->|rule target| APS[AppSync GraphQL<br/>JS resolvers + subscriptions]
  APS -->|queries| VIEW
  APS -->|mutations, search| API[λ api<br/>commands, search, cookies]
  API --> EV
  API --> S3V
  CL[Web client] <-->|GraphQL + WSS| APS
  CL -->|signed cookie GET| CF[CloudFront] --> RAW
  COG[Cognito Essentials] -.-> APS
  IAM[IAM SigV4<br/>trusted processes] -.-> APS
  EV -->|daily incremental export| ARC[(S3 log archive<br/>Object Lock)]
```

## Components by concern

### Intake & idempotency

- ses-mail's EventBridge rule targets an **SQS queue owned by jmail** (DLQ,
  14-day retention). The payload carries the recipient address, the S3
  location, the verdicts and the headers. If jmail is down, messages wait in
  the queue (ses-mail's own queue also holds 4 days).
- The **`intake` Lambda** (SQS event source, partial batch failures) does:
  1. copies the raw MIME into jmail's bucket under a content-hash key with
     `If-None-Match: *`;
  2. parses the MIME and writes body or part objects to S3;
  3. resolves the account from the `ADDR#` view;
  4. decides threading;
  5. **appends `MessageReceived`** (plus `ThreadStarted`, `PersonCreated` and
     `ThreadsMerged` when needed) in one `TransactWriteItems`. The transaction
     includes a **dedupe item** `DEDUPE#<acct>#email#<Message-ID hash>`
     (falling back to the SES message ID) with `attribute_not_exists`.
- A redelivery fails the condition and is acknowledged as a duplicate. Each
  source defines its own dedupe key (RSS: feed and entry ID). The raw object
  and the parsed objects are keyed deterministically, so retries overwrite
  identical bytes rather than leaving orphans.
- **RSS (later):** EventBridge Scheduler puts a "poll feed X" message on the
  same intake queue. A `rss` handler fetches, parses and appends
  `RssEntryReceived` with the dedupe key `rss#<feed>#<entryId>`.

### Raw/file storage

- **S3 is the store for raw MIME, parsed bodies and attachments.** Objects are
  write-once, with opaque IDs. Versioning is on, plus **Object Lock governance
  mode** (e.g. 30 days). Lifecycle moves objects to Glacier Instant Retrieval
  after 90 days (imports go straight to GIR at PUT time), expires noncurrent
  versions after 30 days and aborts incomplete multipart uploads after 1 day.
- Downloads go through CloudFront signed cookies or URLs, issued by the `api`
  Lambda, using a key group so keys rotate without downtime. Uploads (0.3) use
  presigned PUT or POST with `content-length-range` for quota.
- Raw MIME is **not** crypto-shredded. It is deleted outright by a purge role
  holding `s3:BypassGovernanceRetention`. It is also the last-resort source for
  rebuilding message events.

### Metadata store & data model sketch

There are three DynamoDB tables (on-demand, no LSIs, AWS-owned encryption at
rest):

| Table | Keys | Contents | PITR |
|---|---|---|---|
| `events` (source of truth) | `PK=ACCT#a`, `SK=seq` (number) | Envelope: `type`, `v` (schema version), `at`, `actor`, `correlationId`, `causationId`, `aggregate` (thread/message/person ID), plaintext IDs. `payload` is AES-GCM ciphertext under the aggregate's DEK. | On (35 days) |
| `views` (projections) | `PK=ACCT#a#THREAD#t` etc. | Thread rows (labels, flags, unread, latest message, counts, `summaryRef`, `lastSeq`). Message core rows (from, to, title, preview, date, type, read, `detailRef`) plus type detail items. Label rows. `ADDR#<type>#<value>` → person. `MSGID#<id>` → message/thread, or "wanted by" thread. `PERSON#`. Tombstones. Checkpoints. Token ledger. Sparse GSIs: `label + lastMessageAt` (inbox lists), `address + date`, and the sync GSI `ACCT#a#<collection> + lastSeq`. | Off (rebuildable by replay), except the summary rows: on |
| `keys` | `PK=ACCT#a`, `SK=DEK#<aggregate>` | Per-aggregate data keys, wrapped by the account KEK. The account KEK item is wrapped by the KMS CMK. | On (7 days, the shredding horizon) |

- **Event types.** Core events are `MessageReceived{core, detail}` (the core
  block is shared by every message type; `detail` is type-specific),
  `MessageSent`, `ThreadStarted`, `MessageMovedToThread`, `ThreadsMerged`,
  `ThreadSplit`, `ThreadLabelled` and `ThreadUnlabelled`, `MessageRead` and
  `MessageUnread`, `ThreadFlagged`, `ThreadTrashed`, `ThreadPurged`,
  `PersonCreated`, `AddressAttached`, `PersonsMerged`, `LabelCreated`,
  `ThreadSummarised{ref}` and `AccountProvisioned`. Feature events are
  namespaced, e.g. `rss.FeedSubscribed`.
- **Why the log lives in DynamoDB, one partition per account.**
  - Appends need a conditional write and must be readable straight away.
    DynamoDB does both, with no standing cost.
  - Without LSIs, the 10 GB item-collection cap doesn't apply and the partition
    can split by size.
  - The peak write rate per account is a bulk import, about 200 messages/s at
    2–4 WRU each, which is under the 1,000 WCU/s per-partition ceiling. Normal
    use is hundreds of messages a day, so sharding would add read-side merging
    for no gain.
  - Fallback if an import ever throttles: a bucketed key
    `ACCT#a#B#<floor(seq / 2^20)>` (readers walk the buckets in order).
  - **S3 holds an archive copy:** a daily DynamoDB incremental export to an
    Object-Locked bucket. It doubles as the cold backup and an export source.
    The log isn't tiered out of DynamoDB, because at about 1 GB per account it
    is cheap enough to keep hot (see Cost estimate).
- **Sequence assignment (gapless, commit-ordered).**
  1. The appender reads the head with `Query ScanIndexForward=false, Limit=1,
     ConsistentRead`.
  2. It writes events `head+1..head+k` with `attribute_not_exists(SK)` in the
     same transaction as the inline view updates.
  3. On a condition or transaction conflict, it re-reads the head and retries,
     in code.

  There is no counter item to contend on. Seq N+1 can only commit after N is
  committed, so **sequence order equals commit order**. That removes the
  "missed modseq" hazard noted in research 02.
- **Ordering guarantees.**
  - Total order per account. No order across accounts, and none is needed.
  - DynamoDB Streams order per item only. Projectors therefore treat the
    stream as a wake-up signal and **read the log from their checkpoint, in
    seq order**. Live and replayed processing run the same code path, so a
    rebuild gives the same result.

### Threading (incl. out-of-order arrival; room for move/merge/split)

- The intake decider looks up `In-Reply-To` and `References` in the `MSGID#`
  view, then falls back to a normalised subject within a time window.
- **Out of order:** if a reply arrives first, it starts thread T and records
  `MSGID#<parent> wantedBy T`. When the parent arrives, it joins T. If its own
  references point at a different thread, the decider appends
  `ThreadsMerged{from, into}`.
- **Move, merge and split are ordinary events**: `MessageMovedToThread`,
  `ThreadsMerged`, `ThreadSplit`. The inline projection rewrites the affected
  rows, chunked into transactions of 100 items or fewer, each atomic with its
  own seq.
- **Smarter cross-type threading later** is a new threading projection that
  proposes merges as events. It can be back-tested by replaying history.

### People

- `PersonCreated{auto: true}` and `AddressAttached{type, value}` are appended
  when an unseen address appears. The decider claims `ADDR#<type>#<value>` with
  `attribute_not_exists` in the same transaction, so concurrent intakes can't
  create duplicates.
- **Manual edits and merges (later)** are `PersonEdited` and `PersonsMerged`
  events. Search expands a person to their addresses at query time, so merges
  never force a re-index.
- Each person has their own DEK, so deleting a person shreds the PII in their
  events.

### Search

- **Exact-filter and listing views** (label by date, unread, flagged, by
  sender) come from DynamoDB sparse GSIs, read by AppSync resolvers.
- **Free text and semantic:** one **S3 Vectors `ENHANCED` index per account**,
  using hybrid BM25 plus Titan V2 vectors (512-d), fused with RRF.
  - The search projector writes one vector per message (keyed by message ID)
    with **immutable** filterable metadata (type, from and to addresses, date,
    thread ID) and the body text in a full-text key.
  - Mutable state (labels, read, flagged) stays out of the vectors. Results are
    over-fetched and post-filtered against the thread rows, which avoids write
    amplification on every label change.
- The `api` Lambda runs a search: embed the query, run `QueryVectors`, batch-get
  the rows, **highlight in code** (S3 Vectors returns no highlights), then group
  by thread when asked.
- **The fallback (dropped candidate E)** applies if BM25 quality falls short:
  per-account Tantivy segments on S3, built by the same projector from the same
  log. Swapping search engines means building a new projection. The data
  doesn't move.

### AI summaries & budget cap

- Summaries are an **async projection**. The projector notices that a thread
  changed and sends `summarise(thread)` to an SQS queue with a delay (debounced
  on busy threads). A Pipe starts a Step Functions Express workflow:
  1. **ledger check**: `UpdateItem ADD tokens` with
     `ConditionExpression tokens < cap`, per account per month; if over the
     cap, defer;
  2. `GetObject` the prompt, which the projector has written to S3;
  3. `bedrock:invokeModel` on **Claude Haiku 5.5 through the `au.` inference
     profile**, thinking off;
  4. `PutItem` the summary row (encrypted with the thread's summary DEK);
  5. append `ThreadSummarised{ref}` through a Query-then-conditional-Put loop
     in ASL, so the summary arrives in the client's ordered change feed.
- Backstops: an account-level **AWS Budgets "block Bedrock"** action, and the
  Bedrock data-retention mode set to `none`. Old threads are summarised lazily,
  on first open, through an `api` command that enqueues the job.

### Client API

AppSync GraphQL is the front end: Cognito user pools plus IAM on one API.

- **Queries are APPSYNC_JS resolvers reading projections directly**, with no
  Lambda and no cold start on the read path: `startup` (account, features,
  limits, labels, first inbox page, current `seq`, protocol version), `threads`,
  `thread`, `changes` and `people`. Every query returns items with
  client-selected fields.
- **Mutations go to the `api` Lambda** (a direct Lambda resolver). This is the
  command handler: load state from the views, run the pure `decide(state,
  command) → events`, then append with inline view updates. It returns
  per-item results and the new `seq`.
- **Why commands aren't APPSYNC_JS:**
  - Appends need an optimistic-concurrency retry loop, which APPSYNC_JS can't
    do.
  - They need envelope encryption, which has no crypto library in APPSYNC_JS.
  - They need shared decider code and upcasters, which hit the 32 KB code
    limit.
  - Deciders are also the core of test-first, so they should live in normal
    code.
- **Bulk operations:** one mutation (e.g. `labelThreads(ids, add, remove)`)
  validates each item, then appends in chunked transactions. It returns
  `[ItemOk | ItemError]` with a fixed error enum (`notFound`, `forbidden`,
  `invalid`, `conflict`, `overQuota`, `rateLimited`, `serverFail`).
- **Versioning:**
  - The client sends `x-jmail-protocol: N`, and a pipeline function rejects
    unsupported versions.
  - The schema evolves additively with `@deprecated`.
  - A breaking major gets a second AppSync API on its own path.
  - Event schema versions are separate from protocol versions (see Feature
    extensibility).

### Catch-up sync & live updates

- **Catch-up** is `changes(since: seq, window)`.
  - The resolver queries the sync GSI (`ACCT#a#THREAD`, `lastSeq > since`) and
    the same for labels and people.
  - It returns changed rows that are in, or entering, the client's window
    (label and date bounds), the IDs that left the window, and tombstones.
  - Because seq is gapless and commit-ordered, the client converges exactly.
  - Widening the window is a normal paged query, after which the client keeps
    the same `seq`.
  - Tombstones live 90 days. Anything older than that horizon gets
    `cannotCalculateChanges`, and the client refetches its window.
- **Trusted processes and scripts (later)** can read the raw, upcast,
  decrypted event feed `events(since)`. That serves export, rebuild tools and
  AI assistants.
- **Live updates are a nudge, not data.**
  1. The events stream feeds the Pipe, which publishes to the bus.
  2. A rule's **AppSync target** calls the `publishSeq(accountId, seq)`
     mutation on a None data source.
  3. The account's filtered subscription fires, and the client calls
     `changes(since)`. No Lambda is involved.
- Because inline views commit with the events, a nudge never arrives before the
  data it points at. Async results (summaries) produce their own event, and so
  their own nudge.
- **Optimistic UI:**
  - The client applies the same `apply(event)` reducers (shared TypeScript) to
    predict state.
  - The mutation's response carries the committed `seq` and rows, giving
    read-your-writes.
  - A rejection rolls back.
  - Undo is a compensating command (e.g. remove the label again), not a log
    rewrite.

### Auth

- **People:**
  - **Cognito Essentials** (passkeys, TOTP or email MFA), with
    `AllowAdminCreateUserOnly` for invite-only access.
  - On first login, `startup` sees no account and calls the
    `provisionAccount` command, which appends `AccountProvisioned`. Features
    react to it through bus rules, e.g. to create the S3 Vectors index.
- **Trusted processes:** **IAM SigV4** (`@aws_iam`) on the same API, for
  ses-mail tests, background jobs and the canary. Intake itself is
  queue-based, so it needs no API call.
- **Per-account checks:**
  - Every resolver and command checks the caller (`sub` or role) against an
    account membership row.
  - Keys are prefixed by account, and each account has its own S3 Vectors
    index.
  - **Each account also has its own KEK**, so a bug that reads another
    account's events still can't decrypt them. This is a cryptographic second
    wall.

### Background work, retries & DLQs

- **Async projections:**
  - The Pipe publishes to the bus, and each projection's rule targets an **SQS
    FIFO queue** (`MessageGroupId = account`). That gives one in-flight batch
    per account per projection, with retries and a DLQ (`maxReceive` 5).
  - The projector reads `seq > checkpoint`, applies idempotently (keyed by
    seq), and advances the checkpoint conditionally.
  - Duplicate or out-of-order wake-ups are harmless.
- A **poison event** blocks only its own account's group, and an alarm fires.
  Runbook: fix the projector, redrive, or mark the event skipped for that
  projection.
- **Long flows** (bulk import, purge, rebuild) run on Step Functions Standard
  with Distributed Map.

### Delete/trash/retention & hard delete of derived data

- **Trash:** `ThreadTrashed` sets the label and stores a `purgeAt` on the
  thread row (with a TTL attribute). When the TTL expires the row, the stream
  starts the purge.
- **Purge (`ThreadPurged{threadId, messageIds}`, IDs only):**
  1. The inline projection deletes the thread and message rows and leaves a
     content-free tombstone.
  2. The purge workflow (Step Functions):
     - **deletes the message DEKs** from `keys`, which shreds every copy of
       those events' payloads: in the table, in PITR, and in the S3 export
       archive;
     - **redacts the event items** in place (drops `payload` and keeps the
       envelope and seq, so no gaps appear);
     - calls S3 Vectors `DeleteVectors`;
     - deletes the summary rows and objects;
     - deletes the S3 raw, body and part objects (bypassing governance) and
       their noncurrent versions.
  3. Done = all the steps above have succeeded. The workflow records
     completion, and an alarm fires if a purge is still open after 24 h.
- **The honest residue:**
  - PITR copies of `views` (off) and of `events` and `keys` keep data until
    their window passes. `keys` uses a 7-day window, so ciphertext left in
    `events` PITR (35 days) is unreadable after 7 days.
  - S3 noncurrent versions are deleted explicitly.
  - Document it as "unrecoverable within 7 days of purge".
- **KMS cost:**
  - A CMK per thread or message would cost $1 per key-month, about
    $200k/month at 200k threads. That rules it out.
  - Instead there is **one CMK per environment** ($1–3/month). It wraps one
    **KEK per account** (stored in `keys`, decrypted once per Lambda cold start
    and cached).
  - Per-aggregate DEKs are random 256-bit keys generated in the Lambda and
    wrapped locally with AES-GCM. There are no KMS calls per message.
  - Whether to use the AWS Encryption SDK's hierarchical keyring for the KEK
    layer, or roll our own, is a spike.
- **Account deletion:** delete the KEK, which shreds everything, then drop the
  account's partitions, its S3 Vectors index and its S3 prefix.
- **Retention rules** (e.g. call recordings) are a projection that appends
  purge commands on a schedule.

### Backup, PITR, export

- PITR runs on `events` (35 days) and `keys` (7 days). The daily incremental
  export of `events` goes to an Object-Locked S3 bucket. S3 versioning and
  Object Lock protect the blobs.
- **Restore to a point in time:**
  - restore `events` to a new table, or replay the log up to seq N into fresh
    views, which ES makes natural;
  - projections are never backed up, only rebuilt.
- **Export:** a Step Functions Distributed Map job writes:
  - EML and mbox straight from raw S3;
  - the event log as JSONL (decrypted, upcast);
  - projections as JSON.
  
  It returns a presigned URL. The event export is a complete, replayable
  history, the strongest "take it elsewhere" story of the candidates.

### Observability

- Structured JSON logs (Powertools), with X-Ray tracing through AppSync, the
  Lambdas and Step Functions.
- `correlationId` and `causationId` in every event envelope link an intake or
  command to all of its downstream effects.
- **Key metrics:**
  - **projection lag** per projection (head seq minus checkpoint, reported as
    the max across accounts to keep custom-metric cost down);
  - append conflicts and retries;
  - DLQ depths;
  - the token ledger;
  - intake-to-visible time, from the canary.
- About 12 alarms and one dashboard.
- The canary checks that its message produced a `MessageReceived` event and an
  inbox row.

### Feature extensibility

- **New message type:** add an intake adapter that emits `XReceived{core,
  detail}` and register the event type. The thread, list and search
  projections consume only `core`. A type-specific projection consumes
  `detail`. Nothing in the existing types changes.
- **New feature:** a new projection with its own table or rows, a bus rule, a
  FIFO queue and a checkpoint. It **backfills by replaying from seq 0**, with
  no migration of anyone else's data. Features never read each other's views;
  they react to events. Core owns only the envelope, the append API, ordering
  and keys.
- **Event schema evolution:**
  - Events are immutable and carry `v`.
  - **Upcasters** in the shared library turn old versions into the current
    shape on read.
  - CI keeps a "golden events" fixture for every historical version and type,
    and fails if any one lacks an upcast path.
  - Readers ignore unknown types. Rollout is two-step: ship readers and
    projectors that understand a new event, then ship the writers that emit it.
- **Projection schema change:** build `v2` side by side (new attributes or
  rows), replay, switch reads by config, then drop `v1`. No downtime.

### IaC, environments & CI

- Terraform plus a Makefile (`make plan|apply ENV=test`), test and prod
  environments, deploys from GitHub Actions, and a prod deploy on merge.
- Named personal test environments (`ENV=test-jarrod`) can be deployed from a
  laptop, wired to ses-mail's test environment.
- Per-function IAM is least privilege. Only the purge role gets
  `BypassGovernanceRetention` and `keys` delete rights.
- Make targets:
  - `make replay PROJECTION=x ENV=test` rebuilds a projection;
  - `make reset --dry-run`;
  - `make get-token`.
- Checks: tsc, eslint, prettier, markdownlint, cspell, tflint, checkov, gitleaks
  and `npm audit`. APPSYNC_JS resolvers are tested with `EvaluateCode`.

## Lambda inventory

| Lambda | Language | Why not a direct integration |
|---|---|---|
| `intake` | TypeScript (Node 24, arm64, 512 MB) | MIME parsing, charsets, the threading decision, envelope encryption and the conditional append retry loop can't be done in Step Functions or Pipes. Per-type adapters (email, later RSS) are handlers in this one function. |
| `api` | TypeScript (Node 24, arm64, 256 MB) | Command deciders with an OCC retry, encryption and bulk per-item results. Search: query embedding, S3 Vectors, highlighting and grouping. It also mints CloudFront signed cookies (APPSYNC_JS has no crypto). |
| `projector` | TypeScript (Node 24, arm64, 512 MB) | Folding events into search documents, embedding plus `PutVectors`/`DeleteVectors`, people stats, building summary prompts and fanning out purges. This is non-trivial logic and should be unit-tested code. |
| *(later)* `export` | TypeScript | Streaming EML into mbox or zip, and decrypting plus upcasting events into JSONL. |

That's three Lambdas for 0.1. Reads, push, summaries (Step Functions to
Bedrock), the ledger, schedules and purge orchestration run without Lambda.

**Language: TypeScript.** In an event-sourced system the event schemas, the
upcasters and the `apply` reducers are the contract. With TypeScript they are
**one shared package** used by the APPSYNC_JS resolvers (which are themselves
TypeScript-compiled JS), the Lambdas and the web client. The client's
optimistic UI runs the same reducers the server uses. Discriminated unions give
exhaustive `switch` over event types, so a missing upcaster or handler is a
compile error.

Node's cold start (about 150–300 ms) only affects commands, search and intake,
never reads. The cost is losing the Go MIME code from `jmap-service-email`.
Mature Node parsers exist (`postal-mime`, `mailparser`). If parsing fidelity
disappoints, write `intake` alone in Go and share the event schemas as
generated JSON Schema.

## Cost estimate

Scenario: 10 accounts, 5M messages, 500 GB blobs, 3k messages/day (about
90k/month), Sydney prices from research 02–04.

**Event log size, stated honestly.** About one `MessageReceived` per message at
about 1.5 KB (encrypted core plus envelope; bodies live in S3), plus about 1 GB
of user and people events. That comes to about **9 GB for 5M messages (about
0.9 GB per account for 20 years)**: roughly $0.26/month storage plus
$0.21/month PITR per account. Keeping the whole log hot in DynamoDB is cheaper
than the complexity of tiering it.

| Line | Idle (data at rest, no traffic) | Normal month |
|---|---|---|
| DynamoDB storage: events 9 GB, views about 15 GB, keys 0.8 GB, about 25 GB in total (25 GB free) | ~$0.10 | ~$0.10 |
| DynamoDB PITR: events, keys and summaries, about 11 GB; views off | $2.50 | $2.50 |
| DynamoDB writes: intake about 25 WRU/message × 90k (transactions double), projector and checkpoints, user commands | – | ~$2.20 |
| DynamoDB reads: AppSync about 10M RRU, plus projector log reads | – | ~$1.60 |
| Daily incremental export of `events` | – | ~$0.20 |
| S3 blobs: 500 GB, mostly GIR, plus about 180k PUTs | ~$4.50 | ~$5.50 |
| S3 Vectors: about 50 GB stored, plus batched PUTs | $3.30 | ~$4.00 |
| Pipes, EventBridge, SQS (incl. FIFO), Step Functions Express, Lambda | – | ~$1.50 |
| AppSync: about 300k operations, about 50k real-time updates | – | ~$1.30 |
| KMS: 1 CMK with rotation | $1–3 | $1–3 |
| CloudWatch: about 12 alarms, 1 dashboard, logs | ~$1.50 | ~$2.50 |
| Route 53, CloudFront (Free plan), Cognito (free under 10k MAU) | $0.50 | $0.50 |
| **Subtotal excluding AI** | **~$13–15** (about $3 with no data) | **~$23–26** |
| Bedrock: Titan embeddings about $2, Haiku 5.5 thread summaries about $25 across 10 busy accounts, capped by the ledger | $0 | ~$27 (cap-bounded) |

For a single user at personal volume (500k messages, 300 messages/day), the
non-AI cost is about **$6–8/month**, plus about $2.70 of AI.

**One-off bulk Gmail import, per account (500k messages, 50 GB):**

| Line | Estimate |
|---|---|
| DynamoDB writes: about 25 WRU × 500k, batched about 20 messages per transaction | ~$9 |
| S3 PUTs: about 1.5M objects (raw plus parts), written straight to GIR | ~$8 |
| Lambda parse and append (about 75k GB-s), projector | ~$1.50 |
| Step Functions Standard parent plus Distributed Map | ~$1 |
| S3 Vectors PUT (about 5 GB) | ~$1.10 |
| Titan embeddings | ~$13 |
| Haiku 5.5 summaries: all threads / recent or lazy only | ~$100 / ~$15 |
| **Total** | **~$35 (lazy summaries) to ~$135 (full)** |

The import appends to the log in date order through the same decider, so
threading and people come out the same as for live mail. Merges caused by
out-of-order arrival show up as ordinary events. Projections such as search are
built at their own pace while the inbox views are already usable.

## Responsiveness

| Operation | Expected | Notes |
|---|---|---|
| Startup | ~150–400 ms | One GraphQL query with parallel JS resolvers on DynamoDB. No Lambda. |
| Open thread | ~100–300 ms metadata, plus a body GET through CloudFront | Message rows come from views. Bodies come from S3 through a signed cookie, so no presign Lambda is on the path. |
| Typical mutation (label, read, bulk) | ~60–150 ms warm, ~400–700 ms cold | `api` Lambda: head read, transaction. A cold start adds Node init plus one KMS Decrypt for the account KEK. |
| Search | ~0.5–1.5 s | Titan embed (about 100 ms), `QueryVectors` (100–800 ms), BatchGet, highlighting. The first search after idle may add a Lambda cold start. |
| Intake to visible | ~2–6 s typical, <15 s cold | SQS poll, `intake` (parse and transaction), stream, Pipe, bus, AppSync nudge, client `changes`. Well inside 30 s. |
| Search, people, summary lag | seconds to minutes | Async projections. Summaries are debounced on purpose. |

Cold starts only affect writes, search and intake. Every read screen runs on
APPSYNC_JS with no cold start.

## How it fares against the concept

- ✅ **Idempotent intake.** The per-source dedupe item is in the same
  transaction as the append, and S3 writes use `If-None-Match`.
- ✅ **Never lose a message.** Queues and DLQs we own. Nothing is acknowledged
  until the append commits. Raw MIME is copied before parsing.
- ✅ **Delta catch-up.** Gapless, commit-ordered seq. `changes(since, window)`
  works on the sync GSI, with a tombstone horizon.
- ✅ **Live updates within seconds.** Stream, Pipe, bus, AppSync subscription,
  with no Lambda.
- ✅ **Mixed-type threads.** Threads key off a type-neutral `core`. A reply on
  another channel appends to the same thread.
- ✅ **Move, merge and split later.** These are new event types plus projection
  logic, and they can be back-tested by replay. This is where the candidate is
  strongest.
- ⚠️ **Hard delete.** Crypto-shredding plus redaction plus explicit deletes
  works, but it has the most moving parts of any candidate. It depends on a
  correct key-management layer and a stated 7-day horizon.
- ✅ **Export.** EML or mbox from S3, plus a full replayable event log in JSONL.
- ✅ **Strict account isolation.** Account-prefixed keys, an S3 Vectors index
  per account, membership checks, and a per-account KEK as a cryptographic
  second wall.
- ✅ **Zero-downtime schema change.** Events are never migrated (upcasters).
  Projections are rebuilt side by side. Rollout is two-step for new event
  types.
- ⚠️ **One-person maintainability.** Little to patch and no servers, but more
  concepts to operate: projection lag, poison events, checkpoints, replays and
  keys.
- ✅ **Test-first ease.** Given events, when command, then events. Projections
  are pure folds. This is the most testable domain core of the candidates.
- ✅ **Real test environment deployable from a laptop.** Terraform per named
  environment. Replay can seed it from fixtures.
- ✅ **Region-portable.** Every service is regional. The `au.` inference
  profile ID and the Object Lock settings are per-environment variables.
- ⚠️ **Search quality.** It inherits the S3 Vectors BM25 limits (no phrases,
  no highlighting). The mitigation is cheap here: a new search projection.
- ✅ **Low standing cost.** About $3 with no data, about $13–15 with full data
  at rest.

## Strengths

- History-reshaping features (merge, split, move, people merge, smarter
  threading, retention rules) become ordinary events. Every past decision is
  visible and replayable.
- Any new view, feature or search engine backfills itself from the log, with
  no bespoke migrations.
- A single gapless order per account makes catch-up exact and live updates a
  trivial nudge.
- Reads are Lambda-free and fast. Writes run through one well-tested decider
  path.
- The best audit and export story: the full history, its causes, and a
  standard export.
- The per-account KEK gives cryptographic account separation as well as access
  control.
- Shared TypeScript schemas and reducers across resolvers, Lambdas and the
  client make optimistic UI consistent with the server.

## Weaknesses and risks

1. **Conceptual and operational load for one maintainer.** Event versioning,
   upcasters, checkpoints, poison events, replays, the inline/async split and
   key management are all extra things to understand at 2 am. This is the top
   risk.
2. **Hard delete through crypto-shredding is subtle.** Losing or corrupting
   `keys` loses content: message content can be rebuilt from raw MIME, but
   person PII and summaries can't. A bug that skips a DEK or caches a KEK too
   long breaks "deleted for good". It needs very careful design and tests.
3. **Inline projections blur pure event sourcing.** A decider bug can write
   events and views that disagree. The mitigation is to rebuild views from the
   log and diff them in CI and in a nightly check, but that is more machinery.
4. **Transaction limits.** 100 items or 4 MB per transaction forces bulk
   operations and merges to chunk, so the atomicity seen by users is per chunk.
5. **Event schema mistakes are permanent.** You upcast them forever, so the
   event design deserves up-front care.
6. **The rebuild time of a projection over 5M events** is unknown. A slow
   replay weakens the "views without PITR" saving.
7. **Inherited risks:** S3 Vectors full text is about 5 weeks old, AppSync
   resolver testability, and the AI cost dominates the variable spend.

## Open questions / spikes to run before choosing

1. **Replay throughput:** rebuild thread views and search for 500k messages
   from `events`. Target under 1 hour per account per projection. Measure the
   RRU and WRU cost.
2. **Crypto-shredding design:** the AWS Encryption SDK hierarchical keyring
   versus our own per-aggregate DEK table. KEK rotation without re-encrypting
   events. A test that proves a purged message is unreadable from a PITR
   restore and from the S3 archive after the horizon.
3. **Append contention:** intake bulk import and user commands on one account
   at the same time. Measure the conflict and retry rate, and whether the tail
   partition throttles at about 200 messages/s.
4. **End-to-end nudge latency:** stream, Pipe, bus, AppSync target,
   subscription. Plus FIFO projector latency.
5. **Sync GSI hot spots** during import (the per-account collection key).
   Consider suppressing sync stamps for imported history.
6. **S3 Vectors hybrid quality** on real mail (shared with A, B and C).
7. **Node MIME parser fidelity** against the Go parser's test corpus from
   `jmap-service-email`.

## What carries over from the previous attempt

- The **change-log idea** (counter, ordered change items, `cannotCalculateChanges`
  on a gap) becomes the event seq. It is now gapless and lock-free, with no hot
  counter item.
- The **async delete pattern** (soft delete, then reliable clean-up with DLQs,
  alarms and runbooks) becomes the purge workflow.
- The **blob subsystem:** presigned uploads, CloudFront signed downloads, the
  key-age alarm and the rotation runbook, pending-upload expiry. Versioning
  returns, now with Object Lock.
- The **Bedrock application inference profile** for cost tagging, the summary
  failure alarm, and the S3 Vectors per-account index layout. Summaries move
  from per-email to per-thread.
- The **`account.created` fan-out** becomes an `AccountProvisioned` event and
  bus rules, so features stay apart.
- Makefile, Terraform layout, `make reset --dry-run`, `make get-token`, the
  Terraform-managed test user, CI checks, independent-client end-to-end tests.
- The **ses-mail EventBridge rule to SQS pattern**, re-pointed at a jmail-owned
  queue, carrying the recipient address instead of an account ID.
- The Go `textproc` and MIME code aren't reused directly (TypeScript). They
  serve as the behavioural spec and test corpus.
