# Candidate A: Managed integrations (AppSync-first, minimal Lambda)

> **Superseded on search and on the summary model (2026-12-25).** Search no
> longer fits one `QueryVectors` call from a resolver, and probably needs a Lambda. How search
> works now is in [SEARCH-DESIGN.md](../../SEARCH-DESIGN.md) and
> [what that means for each candidate](../../ARCHITECTURE-CANDIDATES.md#what-the-search-result-means-for-each-candidate).
> Haiku 5.5 isn't available to this account, so its costs here are too low: see
> [the new figures](../03-search-ai.md#7f-re-costed-for-haiku-45-2026-12-25).
> With Nova batch, suggested here, mail may leave Australia: an option for the owner.
> The list of spikes to run before choosing is superseded too: see
> [where they stand](../../ARCHITECTURE-CANDIDATES.md#spikes-and-checks-for-the-build).
> The rest is kept as written on 2026-12-21.

## One-line pitch

AWS managed services do most of the work: AppSync GraphQL reads and writes
DynamoDB directly through APPSYNC_JS resolvers, Step Functions Express runs
intake and enrichment, and EventBridge pushes live updates. There are about
four Lambdas in total, each one doing something no managed service can (MIME
parsing, threading, URL signing).

## Philosophy and when you'd pick it

- **Glue, not code.** Each step uses whatever AWS service can do it directly:
  AppSync to DynamoDB, Step Functions to Bedrock and S3 Vectors, Pipes and
  EventBridge to AppSync. Lambda is only for real computation. That means
  fewer cold starts, fewer runtimes to patch, and no request dispatcher like
  the old `jmap-api` (01-previous-attempt.md: about 28 Lambdas, with call
  chains through API Gateway, a dispatcher Lambda and a method Lambda).
- **The client protocol is GraphQL.** Field selection, "one call per screen",
  a single startup query with parallel root fields, typed errors and
  subscriptions all come with it. AppSync also takes Cognito and IAM callers
  on one schema, which is exactly the concept's two kinds of caller.
- **The cost is coupling.** Business logic lives in APPSYNC_JS (a restricted
  JS subset) and in ASL/JSONata, both tied to AWS. Testing them means calling
  AWS (`EvaluateCode`, or a deployed environment). HTTP caching of metadata is
  given up.
- **Pick it if** your priorities are the lowest Lambda count, the lowest
  request latency (no cold start on the read path), first-class push, and
  you're happy to bet on AppSync for the long term. **Don't pick it** if you
  want domain logic as ordinary code with ordinary unit tests, a hand-designed
  HTTP protocol with cacheable GETs, or an easy move off AWS (Candidate B is
  better on all three).

## Diagram

```mermaid
flowchart LR
  subgraph Sources
    SES[ses-mail EventBridge rule]
    SCH[EventBridge Scheduler<br/>per feed]
  end
  SES --> Q[SQS intake queue<br/>owned by jmail + DLQ]
  Q --> P1[EventBridge Pipe]
  P1 --> SFN[Step Functions Express<br/>intake]
  SCH --> SFN
  SFN --> LE[λ normalise-email]
  SFN --> LR[λ normalise-rss]
  SFN --> LT[λ thread-people]
  LE --> S3R[(S3 raw + parts + text<br/>versioned, Object Lock)]
  SFN -->|TransactWriteItems<br/>counter-conditioned| DDB[(DynamoDB on-demand<br/>core + per-type tables)]
  DDB --> P2[Streams → Pipe]
  P2 --> BUS[EventBridge bus<br/>domain events]
  BUS --> ENR[Step Functions Express<br/>enrich]
  ENR --> BR[Bedrock: Titan V2 embed<br/>Haiku 5.5 au. summary]
  ENR --> S3V[(S3 Vectors ENHANCED<br/>index per account)]
  BUS --> STD[Step Functions Standard<br/>purge · merge · export · import]
  BUS -->|publishStateChange<br/>IAM| API[AppSync GraphQL API<br/>APPSYNC_JS resolvers]
  API --> DDB
  API --> S3V
  API --> BR
  API --> LA[λ api-assist<br/>presign, cookies]
  CF[CloudFront signed cookies<br/>blobs] --> S3R
  COG[Cognito Essentials<br/>passkeys/TOTP, invite-only] --> API
  IAMC[IAM callers<br/>ses-mail canary, jobs, tests] --> API
  WEB[Web client<br/>urql/Apollo cache] -->|query/mutation + subscription| API
  WEB --> CF
  BUD[AWS Budgets<br/>Bedrock block] -.-> BR
```

## Components by concern

### Intake & idempotency

- **Handover.** ses-mail's EventBridge rule (the `deliver-to-jmap` action)
  targets an **SQS queue owned by jmail**, with a resource policy allowing
  ses-mail's bus. The payload carries the S3 bucket and key, the recipient
  addresses, the SES verdicts and the headers, but no account ID. The queue
  keeps messages for 14 days, with maxReceive 5 and then a DLQ. If jmail is
  down, messages wait in the queue.
- **Pipe → Step Functions Express (synchronous).** A failed execution fails
  the SQS message, which is retried and then goes to the DLQ. Steps:
  1. **Route.** DynamoDB `GetItem ADDR#email#<recipient>` gives the account
     (we own the mapping). An unknown address goes to an "unrouted" DLQ and
     raises an alarm.
  2. **Source dedupe.** A conditional `PutItem`
     `A#<acct>#SRC#ses#<sesMessageId>` (`attribute_not_exists`). If the item
     already exists and is committed, the run ends successfully as a no-op.
  3. **λ normalise-email.** Reads the raw MIME from ses-mail's bucket and
     writes it, the MIME parts and a cleaned, truncated text file to our
     bucket under deterministic keys with `If-None-Match: *`. It returns the
     common core, the type detail, the threading keys and the addresses (all
     under 256 KB).
  4. **λ thread-people.** Resolves the thread and the people, then returns a
     ready-made `TransactItems` list plus the counter value N it read.
  5. **Commit.** A `TransactWriteItems` SDK task writes the message core,
     detail, thread, membership, label index items, people, the Message-ID
     dedupe item, the source dedupe status, and **counter N → N+1
     conditioned on N** (see Catch-up sync below). If the transaction is
     cancelled (a counter or thread-version conflict), the Catch goes back to
     step 4, up to 5 times.
- **Message-ID dedupe.** `A#<acct>#MID#<sha256(Message-ID)>` is put with a
  condition. The same message delivered to two of an account's addresses is
  stored once. RSS uses `A#<acct>#SRC#rss#<feed>#<entryId>`.
- **RSS.** EventBridge Scheduler (free at this scale) starts the same
  intake state machine per feed. **λ normalise-rss** does a conditional GET
  using the stored ETag/Last-Modified, parses the feed and returns the
  entries. A Map state runs steps 2, 4 and 5 for each entry.

### Raw/file storage

- One S3 bucket per environment. Keys are `acct/<acct>/raw/<id>`,
  `acct/<acct>/part/<id>` and `acct/<acct>/text/<id>`, using opaque IDs.
  Objects are written once and never changed. The bucket has **versioning**
  and **Object Lock in governance mode** (30-day default retention). Only a
  dedicated purge role holds `s3:BypassGovernanceRetention`.
- Lifecycle rules: imported history goes straight to Glacier Instant
  Retrieval (GIR) at PUT time, which avoids the roughly $140 transition fee.
  Live mail moves to GIR after 90 days. `AbortIncompleteMultipartUpload`
  runs after 1 day and `NoncurrentVersionExpiration` after 30 days.
- **Downloads.** CloudFront with Origin Access Control in front of the
  bucket. **λ api-assist** issues **CloudFront signed cookies** scoped to
  `/acct/<acct>/*`, from the startup call and on refresh. After that, every
  body or attachment GET goes straight to CloudFront: there's no Lambda on
  the open-thread path, and immutable blobs are fully cacheable by HTTP. A
  key group allows zero-downtime key rotation, and the private key is kept in
  SSM SecureString (no Secrets Manager fee). The key-age alarm carries over.
- **Uploads.** The `createUpload` mutation goes to api-assist, which checks
  quota and returns a presigned PUT (or a multipart upload, or a presigned
  POST with `content-length-range`). An S3 event goes through EventBridge to
  an Express workflow that confirms the upload. Pending uploads expire under
  a lifecycle rule.

### Metadata store & data model sketch

DynamoDB on-demand, with **GSIs only and no LSIs** (so there's no 10 GB
item-collection cap). **Each message and each thread has its own partition
key**, so an account is spread across many partitions. The only per-account
singleton is the small counter item, which is written a few times a minute
at most. There's a `core` table plus one table per message type (`email`,
`rss`, …), all with account-prefixed keys. Transactions can span tables.

| Entity | PK | SK | Notes |
|---|---|---|---|
| Account | `A#<acct>` | `META` / `COUNTER` / `MEMBER#<sub>` / `QUOTA` | `COUNTER.modseq`; members for the auth check |
| Message core | `A#<acct>#M#<msgId>` | `CORE` | type, from/to address IDs, date, subject, preview, attachments[], unread, threadId, modseq |
| Type detail | `A#<acct>#M#<msgId>` (in the `email`/`rss` table) | `DETAIL` | headers, MIME structure, lossy-charset flag, truncated flag |
| Thread | `A#<acct>#T#<threadId>` | `META` | labels (set), flags, unreadCount, latestMsgId, lastMsgAt, summary, version, modseq |
| Thread membership | `A#<acct>#T#<threadId>` | `M#<date>#<msgId>` | ordered message list; moving, merging or splitting rewrites these |
| Label index | `A#<acct>#T#<threadId>` | `L#<labelId>` | GSI1: `A#<acct>#L#<labelId>` / `<lastMsgAt>#<threadId>`, giving "inbox by date" |
| Label | `A#<acct>#LBL#<labelId>` | `META` | name, built-in kind, threadCount/unreadCount counters |
| Person | `A#<acct>#P#<personId>` | `META` / `ADDR#<type>#<value>` | auto-created flag |
| Address lookup | `A#<acct>#ADDR#<type>#<value>` | `META` | personId; also GSI2 for "messages by address" |
| Threading key | `A#<acct>#TK#<key>` | `META` | threadId, ghost flag (see Threading) |
| Change index | (GSI3 on `modseqPK = A#<acct>`, `modseq`) | | sparse, small projection; tombstones are items with a TTL |
| Token ledger | `A#<acct>#AI#<yyyy-mm>` | `META` | tokens used / cap |

Read state: each message has its own `unread`. The thread keeps
`unreadCount` and `latestMsgId`. Marking the latest message read clears the
thread; a new arrival sets it unread again. All of this happens in the same
transaction.

### Threading

- The type normaliser returns **threading keys** (email: its own Message-ID,
  In-Reply-To, References, and the normalised subject as a weak key; RSS:
  `feed#article`). Type-specific rules stay inside the type's Lambda.
  **thread-people** is type-agnostic: it looks up `TK#` items and picks or
  creates the thread.
- **Out of order.** When a message references a Message-ID we haven't seen,
  it writes a **ghost** `TK#` item pointing at its own thread. When the
  parent arrives later, it finds the ghost and joins that thread. If one
  message links two existing threads, it joins the older one and publishes a
  `thread.mergeSuggested` event. **Step Functions Standard `merge-threads`**
  rewrites membership in chunks of 100 or fewer per transaction, each with a
  modseq. Moving and splitting use the same workflow, so they're
  possible later without a model change.
- Thread conditions (`version = v`) inside the commit transaction stop two
  concurrent arrivals from corrupting a thread's counters.

### People

thread-people upserts the address lookup with a conditional put. A new
address creates a Person marked auto-created. Search and filters expand a
person to their addresses at query time, so merging people later never
forces a re-index. Managing people by hand later means plain resolvers on the
`P#` and `ADDR#` items.

### Search

| Query shape | Served by |
|---|---|
| Exact filters only (label, unread, flagged, type, date range), sorted by date | DynamoDB GSI1 (label + date) or GSI2 (address + date), straight from the resolver. A person filter merges each address's query by date in a pipeline function (up to 1,000 loop iterations). Several arbitrary predicates fall back to a `FilterExpression` over a key range, which is fine for one account at personal scale but not indexed. |
| Any free text or meaning | **S3 Vectors `ENHANCED` index per account**, hybrid BM25 + vector with RRF, one `QueryVectors` call. Immutable fields are filterable metadata (type, from/to addresses, date, threadId). The cleaned text is a full-text key. |

- **AppSync search pipeline, no Lambda:** (1) authorise; (2) Bedrock data
  source `InvokeModel` Titan V2 embeds the query; (3) an **HTTP data source
  signed for `s3vectors`** calls `QueryVectors` with pre-filters (needs a
  spike); (4) `BatchGetItem` re-checks the mutable state (labels, read,
  flagged) against DynamoDB and drops stale hits; (5) a JS function groups
  hits by thread and highlights them.
- **Honest gaps:**
  - **Highlighting:** we build it ourselves, by wrapping query terms (regex)
    in the returned text window. It's approximate for stemming and doesn't
    support phrases. If the APPSYNC_JS loop and CPU limits get in the way, it
    moves to api-assist (no new Lambda).
  - **Sort by date with text:** only a re-sort of the top K results (say
    200) by relevance. It's not a true date-ordered scan of every match.
  - **Counts:** exact counts come from label counters for label views. For
    text search we show "200+", never an exact total.
  - **Query language:** BM25 with no documented phrase or boolean syntax.
    The fallback is Tantivy on S3 (the dropped Candidate E) behind the same
    GraphQL field.
- Mutable state is kept **out** of S3 Vectors, so a label change never
  rewrites vectors.

### AI summaries & budget cap

- The enrich workflow (from the Streams Pipe through EventBridge) runs these
  steps:
  1. **Ledger check.** `UpdateItem ADD tokens :est` with
     `ConditionExpression tokens < cap` for each account and month. If it
     fails, summaries are skipped, but embedding still happens and a
     "summary pending" state is kept.
  2. **Embed.** `GetObject` the text file, call Bedrock Titan V2 (in-Region),
     then `PutVectors`.
  3. **Summarise.** An incremental summary: previous thread summary plus the
     new message text, put together with JSONata, sent to **Claude Haiku 5.5
     through an `au.` inference profile** with thinking off or low effort,
     using the optimised `bedrock:invokeModel` integration. The result is
     written to the thread with a modseq.
- Threads under bulk or notification labels can skip summaries. Summaries
  for imported history are made lazily, the first time the thread is opened
  (a mutation starts the workflow).
- **Account-wide hard cap:** an AWS Budgets action that blocks Bedrock
  through an SCP (needs Organizations). Bedrock data retention is set to
  `none`, enforced by an SCP. The inference profile ARN is configuration,
  so the design stays region-portable.

### Client API

- **One call per screen:** `startup` (account, features, limits, labels with
  counts, first inbox page, protocol info, blob cookie refresh),
  `threads(window)`, `thread(id)` (thread, messages and detail fields as
  requested), `search(...)`. Root fields resolve in parallel. List items are
  denormalised onto the thread item to avoid N+1 lookups.
- **Bulk operations:** mutations take up to about 45 threads (each thread
  needs about 2 transaction items, plus the counter, within the
  100-item limit). Pipeline: authorise, `BatchGetItem`, JS sorts items into
  ok and failed, one `TransactWriteItems` for the ok set. The result is a
  list of `ItemOk | ItemError`. The client splits larger selections into
  chunks. Big jobs (such as "archive everything older than 2015") go through
  an EventBridge data source to a Standard workflow and report progress
  through modseq changes.
- **Versioning:** additive changes with `@deprecated`. The client sends an
  `x-jmail-protocol` header, which a shared pipeline function checks.
  `startup` returns the minimum and current versions. A breaking major means
  a **second AppSync API** (its own custom domain) using the same data
  sources and tables. This works, but it's heavier than `/v2/`.
- **Errors:** a fixed `ErrorKind` enum (`notFound`, `forbidden`, `invalid`,
  `conflictRetry`, `overQuota`, `rateLimited`, `cannotCalculateChanges`,
  `serverFail`) via `util.error(msg, kind)`, and per item in bulk results.
- **Not available:** HTTP caching of metadata (GraphQL goes over POST).
  We rely on the client cache (urql Graphcache or Apollo) plus delta sync.
  Blobs are fully cacheable through CloudFront.

### Catch-up sync & live updates

- **Fixing the out-of-order commit risk (02-api-sync.md §6.5):** every
  syncable write is a single `TransactWriteItems` that includes `UpdateItem
  A#<acct>/COUNTER SET modseq = N+1 CONDITION modseq = N`, and stamps
  `modseq = N+1` on every record it touches. Because each commit requires
  the counter to still be N, **commits for an account are strictly
  serialised in modseq order**: a writer holding N can't commit after N+1.
  The cost: concurrent writers for one account conflict and retry. Step
  Functions retries automatically (Catch back to recompute). AppSync
  pipelines can't loop, so mutations return `conflictRetry` and the client
  library retries once, transparently. At hundreds of writes a day the
  contention is rare. One bulk call uses one modseq.
- `changes(since, window)`: queries GSI3 for `modseq > since` (paged) and
  returns changed records within the window, IDs that left the window or
  were deleted, `newState` and `hasMore`. Tombstones live for 90 days, and
  the account records the oldest retained horizon. Anything older gets
  `cannotCalculateChanges`, and the client reloads its window. Widening the
  window is a normal paged query that keeps the same state.
- **Bulk import** writes with `modseq = 0` (not in the change index), then
  bumps the counter once and sets a "reset horizon". Clients reload their
  windows once.
- **Live updates, no Lambda:** the core table's stream goes to **one
  EventBridge Pipe** (filtered to `COUNTER` modifications and new messages,
  $0.40/M) and on to the custom bus. A rule targets the AppSync mutation
  `publishStateChange(accountId, modseq)` (None data source, `@aws_iam`). The
  subscription `onStateChange(accountId)` authorises in its resolver and
  filters by account. The payload is a roughly 100-byte "state changed"
  notice, and the client calls `changes`. Losing a notice does no harm.
  Changes made by background work (summaries, merges) bump the counter, so
  they show up too.

### Auth

- **People:** Cognito user pool, Essentials tier (10k MAU free, with no
  time limit), passkeys or TOTP MFA, `AllowAdminCreateUserOnly`
  (invite-only). On first login, the `startup` pipeline runs a conditional
  `TransactWriteItems` that creates the account, built-in labels, counter
  and quota if the invited user has none. It then calls an EventBridge data
  source with `account.created`, so features set themselves up. No Cognito
  trigger Lambda is needed.
- **Trusted processes:** IAM SigV4 (`@aws_iam`) on the same schema. Roles
  for ses-mail's canary, background jobs and tests, mapped to allowed
  accounts in `A#<acct>/MEMBER#role:<arn>`.
- **Per-account check:** every pipeline starts with a shared `authorize`
  function (GetItem `MEMBER#`). This is a **convention enforced by
  tooling**, not by IAM: AppSync uses one service role per data source, so
  DynamoDB `LeadingKeys` can't isolate accounts. Mitigations: a build-time
  check that every resolver starts with `authorize`, and contract tests
  using two accounts. Account IDs could move into token claims later through
  Essentials access-token customisation.

### Background work, retries & DLQs

The intake SQS has a DLQ. Pipes have DLQs. EventBridge rule targets have
retry policies and DLQs. Express workflows use Retry/Catch, with a "park"
SQS queue for messages that keep failing. Alarms watch DLQ depth, the age of
the oldest intake message, Step Functions failures and the AppSync 5xx rate.
Each DLQ has a runbook with a redrive command in the Makefile.

### Delete/trash/retention & hard delete of derived data

- Trash is a label with a `trashedAt` timestamp. An EventBridge Scheduler
  job runs daily and starts a Standard workflow that queries GSI1 for trash
  older than N days and runs `purge-thread` on each thread.
- **`purge-thread` (Standard, SDK integrations only):** delete the message,
  detail, membership, label, `MID`/`TK` and summary items; `DeleteVectors`;
  S3 `DeleteObject` on every version under the purge role; leave tombstones.
  The deletion mutation also marks the thread deleted right away, so the API
  stops returning it. Signed cookies could still fetch a blob until the purge
  finishes (minutes). Keys are opaque and unguessable, but this is a small
  window.
- **PITR and S3 noncurrent versions keep deleted data** for up to their
  windows. Pick PITR at 7–14 days and document that "deleted for good" means
  after that window. Account deletion: `DeleteIndex` on S3 Vectors, a
  partition sweep, and S3 prefix deletion.
- Per-type retention (for example, call recordings) can be a lifecycle rule
  on a type prefix plus a scheduled purge.

### Backup, PITR, export

DynamoDB PITR (7–35 days). S3 uses versioning and Object Lock, with optional
replication to Deep Archive in another Region. User export is a Standard
workflow with Distributed Map: an **export Lambda** streams EML from S3 into
mbox or zip files and writes metadata as JSONL from DynamoDB queries, then
api-assist presigns a link. Raw mail is already EML, so it's never locked
in.

### Observability

Structured JSON logs (AppSync request logs at ERROR level only, to keep
ingest down). X-Ray on AppSync, Step Functions and Lambda, so one trace
follows a request end to end, and intake runs carry the SES message ID. One
CloudWatch dashboard (within the free 3) and about 12 alarms. Anomaly
detection on the intake rate. **The ses-mail canary** queries
`messageBySourceId` over IAM to confirm arrival and that the message is
visible in the inbox.

### Feature extensibility

- **New message type:** a new type table, a `normalise-<type>` Lambda that
  emits the common core, detail, threading keys and addresses, a source
  (queue or schedule), and a GraphQL `interface Message` implementation
  (`EmailMessage`, `RssMessage`). The core, threading, search (text goes to
  the same index) and the other types don't change.
- **New feature:** an **AppSync Merged API**. Core, email, rss, search and
  people are separate source APIs (each with its own schema, resolvers and
  data sources), and the merged API is what clients see. Features react to
  domain events on the bus. The one sanctioned shared write is the account
  counter, inside each feature's transactions.

### IaC, environments & CI

Terraform plus a Makefile (`make plan/apply ENV=test|prod|dev-<name>`), with
the `_shared`/per-environment layout and the state bucket script from the
previous attempt. Resolvers are written in **TypeScript**, bundled with
esbuild into APPSYNC_JS, with `@aws-appsync/utils` types. ASL is in YAML
with JSONata. CI runs fmt, lint, `tsc`, `tflint`/`checkov`, spelling and
markdownlint, unit tests (Lambdas locally; resolvers through `EvaluateCode`
against the test account), and end-to-end tests with an independent GraphQL
client against the PR's test deployment. Prod deploys from the pipeline
only. One caveat: AppSync has **no stages or traffic shifting**, so a schema
or resolver change goes live all at once. Expand/contract discipline is
needed.

## Lambda inventory

| Lambda | Language | Why it can't be a direct integration |
|---|---|---|
| `normalise-email` | Go (arm64, 512 MB) | MIME, charsets, base64/QP decoding, splitting parts into S3, text cleaning. No managed service does this, and payloads exceed the 256 KB state limit. Reuses `jmap-service-email` parsing and `textproc`. |
| `normalise-rss` | Go (arm64, 256 MB) | HTTP conditional GET plus XML/Atom parsing and HTML cleaning. The Step Functions HTTP task can fetch but can't parse XML. |
| `thread-people` | Go (arm64, 256 MB) | Threading-key resolution, ghost handling and people upserts are real logic. Writing them in ASL would be untestable. It builds the transaction but doesn't commit it. |
| `api-assist` | Go (arm64, 256 MB) | SigV4 presigning and RSA signing for CloudFront cookies (APPSYNC_JS has no crypto). It's also the fallback for highlighting. |
| `export` (later) | Go (arm64) | Streaming many S3 objects into mbox or zip. |

**Runtime recommendation: Go on arm64 for Lambdas, TypeScript to
APPSYNC_JS for resolvers.** Go reuses the previous attempt's MIME parser,
charset handling, `textproc` and libraries, with about 50 ms cold starts and
no SnapStart. Rust would be slightly faster but means a rewrite. Resolvers
must be JS, so TypeScript is required there anyway. An all-TypeScript stack
(Node Lambdas) is the alternative if one language matters more than reuse.

## Cost estimate

Scenario: 10 accounts, 5M messages, 500 GB of blobs, 3k messages a day (90k
a month), Sydney prices from the research notes.

| Line | Idle (data at rest) | Normal month |
|---|---|---|
| DynamoDB storage (~20–40 GB, 25 GB free) | $0–4.30 | $0–4.30 |
| DynamoDB PITR (~20 GB) | $4.56 | $4.56 |
| DynamoDB writes (90k × ~30 WRU incl. 2× transactions) + user mutations + reads (~10M RRU) | – | ~$3.50 |
| S3, 500 GB (mostly GIR) + PUT/GET | ~$4.50 | ~$5.50 |
| S3 Vectors (~50 GB) + PUTs (per-message 128 KB minimum) + queries | $3.30 | ~$6 |
| AppSync (300k ops, 50k pushes, connection-minutes) | $0 | ~$1.30 |
| Step Functions Express (~200k runs) + Pipes + EventBridge + SQS + Scheduler | $0 | ~$1 |
| Lambda (~15k GB-s, mostly free tier) | $0 | ~$0.20 |
| CloudFront, Cognito (free tiers) | $0 | $0 |
| CloudWatch (12 alarms, 1 dashboard, ~2 GB of logs) + Route 53 | ~$1.70 | ~$3 |
| **Subtotal excluding AI** | **~$14–18** | **~$25–30** |
| Bedrock: Titan embeddings (90M tokens) | – | ~$2.30 |
| Bedrock: Haiku 5.5 incremental summaries (au. profile) | – | ~$25 (about $8 on Nova Micro; about half if bulk mail is skipped) |
| **Total** | **~$14–18** | **~$50–55** (one active user: about $10–15) |

- The idle cost is **entirely storage**, which grows with data, not time.
  There are no hourly charges: no AppSync cache, VPC, NAT, KMS customer
  managed keys or Secrets Manager.
- **One-off Gmail import per account (500k messages, 50 GB):** a Distributed
  Map path that doesn't go through AppSync. DynamoDB about $9 (12.5M WRU);
  S3 PUTs straight to GIR about $5–15; Lambda and Step Functions about $2;
  S3 Vectors PUTs (batched 500 at a time) about $1; Titan embeddings about
  $13; **Haiku summaries about $80–100** (about $25 with lazy, summarise on
  open, or Nova batch). **About $110–140 with full summaries, about $30–45
  with lazy summaries.**

## Responsiveness

| Path | Expected | Notes |
|---|---|---|
| Startup | ~150–300 ms | Parallel root fields, about 5–8 DynamoDB reads. The first login adds a provisioning transaction. The cookie refresh calls api-assist (Go cold start about 100–200 ms, once per session). |
| Open thread | ~100–250 ms metadata; bodies via CloudFront | Thread partition query plus BatchGet of the detail. Bodies and attachments come straight from CloudFront with no Lambda. |
| Typical call / bulk mutation | ~50–150 ms | APPSYNC_JS has no cold start. A `conflictRetry` adds one round trip, rarely. |
| Search | ~0.4–1.5 s | Titan embed (~100–200 ms) + QueryVectors (100 ms–1 s; "sub-second" for infrequent queries) + BatchGet + highlighting. Exact-only filters take ~100 ms. |
| Intake to visible | ~3–8 s | Immediate SQS poll; Express run with two Go Lambdas (cold about 100 ms each); commit; Streams → Pipe → EventBridge → AppSync push ~1–2 s. Summaries and indexing follow within about 10–60 s. |

Cold-start exposure is low. No read path uses Lambda except the cookie
refresh and upload presign. Intake Lambdas are Go.

## How it fares against the concept

- Idempotent intake: ✅ Conditional puts on the source ID and Message-ID,
  deterministic S3 keys with `If-None-Match`, and a single commit
  transaction.
- Never lose a message: ✅ An SQS queue we own (14 days) with a DLQ.
  Nothing is acknowledged until the commit succeeds.
- Delta catch-up: ✅ Counter-conditioned transactions make modseq strictly
  ordered. Window-based `changes`, tombstones, and `cannotCalculateChanges`.
- Live updates within seconds: ✅ Streams → Pipe → EventBridge → AppSync
  subscription, with no Lambda.
- Mixed-type threads: ✅ Threads and membership don't depend on type, and
  `interface Message` covers the types.
- Move, merge or split later: ✅ Membership items plus a chunked Standard
  workflow. It's procedural but needs no model change.
- Hard delete: ⚠️ Purge covers DynamoDB, S3 versions, vectors and
  summaries. PITR and noncurrent versions keep data for their windows, and a
  signed cookie leaves a window of minutes.
- Export: ✅ Raw mail is EML. A mbox/zip export workflow.
- Strict account isolation: ⚠️ Key prefixes and per-account vector indexes,
  but enforced by resolver convention and tests, not IAM (shared data source
  role).
- Zero-downtime schema change: ⚠️ DynamoDB has no DDL and GraphQL changes
  are additive, but AppSync has no staged rollout, so expand/contract is
  needed.
- One-person maintainability: ✅ About 4 Lambdas, no servers, no VPC.
  Managed runtimes update in place.
- Test-first ease: ⚠️ Lambdas are easy. Resolvers and ASL need
  `EvaluateCode` or a deployed environment, and the logic is split across
  three languages (TS-JS, JSONata, Go).
- Real test env deployable from a laptop: ✅ `make apply ENV=dev-x`. The
  EventBridge → AppSync target needs a public API, which is fine.
- Region-portable: ✅ Every service is in Sydney. The inference profile and
  model IDs are configuration.
- Explicit protocol versions: ⚠️ Additive changes plus a header check. A
  breaking major needs a second API.
- HTTP caching not defeated: ⚠️ Metadata can't be cached over GraphQL POST.
  Blobs can.
- Search with highlighting: ⚠️ Hybrid and semantic are native. Highlighting
  is approximate and home-made. No true date sort or counts on text queries.
- AI budget cap: ✅ A per-account ledger in Step Functions plus an
  account-wide Budgets block.
- Cost $10–20 per month: ⚠️ About $10–15 for one active user. About $50
  for 10 active accounts, half of it AI (capped).

## Strengths

- **Fewest moving parts at runtime:** about 4 Lambdas, no dispatcher, and no
  cold starts on reads. Push is built in and Lambda-free (it was never
  delivered last time).
- GraphQL gives "one call per screen", field selection, parallel startup
  fields, typed per-item errors and both auth modes almost for free.
- Near-zero standing cost: idle cost is just storage, and request costs are
  cents.
- It fixes the previous attempt's data-model flaws by design: no
  per-account partition, no LSIs, real dedupe, and an ordered modseq.
- Embedding, indexing and summaries need no Lambda at all (Step Functions
  calls Bedrock and S3 Vectors directly).

## Weaknesses and risks

1. **Resolver testability and logic placement.** Bulk validation,
   read-state rules and window sync logic live in APPSYNC_JS (no npm, a
   1,000-iteration loop cap, 32 KB per function, 10 functions per pipeline).
   Unit tests need the `EvaluateCode` API or a deployed environment. Logic is
   spread across TS-JS, JSONata/ASL and Go. This works against "strictly
   test-first".
2. **AppSync vendor coupling.** The protocol, auth, push and versioning all
   live inside AppSync. Moving off it means rewriting the API layer, and
   other clients (scripts, AI assistants) must speak GraphQL. Majors mean
   whole new APIs, and there's no staged or canary rollout.
3. **No HTTP caching of metadata.** GraphQL POST can't use CDN or ETag
   caching. Client caches and delta sync make up for it, but slow or
   unreliable connections lean entirely on the client library.
4. **S3 Vectors full text is about 5 weeks old.** BM25 quality, no phrase
   or boolean syntax, home-made highlighting, no date sort or counts. The
   HTTP-data-source signing for `s3vectors` from AppSync is unproven.
5. **Account isolation rests on code convention** (a shared data source
   role), not IAM.
6. **Counter serialisation:** every write per account goes through one
   conditional counter. That's fine at personal rates, but mutations must
   surface `conflictRetry`, and import needs its own path.
7. AI is the largest variable cost. Haiku summaries for 10 active accounts
   cost about $25 a month, and a full-history backfill about $100 per
   account, unless summaries are lazy.

## Open questions / spikes to run before choosing

1. **AppSync to S3 Vectors:** can an HTTP data source with IAM signing
   (service `s3vectors`) call `QueryVectors` with hybrid text and
   pre-filters? What's the latency on a 500k-vector index?
2. **S3 Vectors BM25 quality** on real mail (stemming, codes like
   "B-213", mixed languages), and whether filters combine with
   `queryTexts`.
3. **APPSYNC_JS limits** on a realistic bulk mutation (45 threads) and on
   regex highlighting of a 1 KB window. Do we hit the loop or size caps?
4. **Resolver test loop:** how fast and ergonomic is test-first with
   `EvaluateCode` plus a local runtime shim? Is it acceptable day to day?
5. **Counter contention** under a burst (an RSS poll with 50 entries plus a
   user bulk action). Measure the conflict rate and the Step Functions retry
   behaviour.
6. **Step Functions JSONata** passing a Lambda-built `TransactItems` list to
   the DynamoDB SDK integration unchanged (typing and size).
7. Confirm the Haiku 5.5 `au.` price and the AWS Budgets Bedrock block in
   our Organizations setup.

## What carries over from the previous attempt

- The **counter plus change log** idea in the same transaction, with TTL
  tombstones and `cannotCalculateChanges`. It's re-keyed so each record gets
  its own partition, and changed to a conditioned counter so commit order is
  exact.
- The Go **MIME parser, charset fallback, truncation and preview code** and
  `textproc` (as `normalise-email`). Logging and tracing libraries.
- The **blob subsystem:** presigned PUT and multipart uploads, CloudFront
  signed delivery (now cookies), the key-age alarm and rotation runbook, and
  pending-upload expiry. Versioning is now **on**, with Object Lock, because
  the old PUT extension is gone.
- The soft delete → stream → async purge pattern, DLQs, alarms and runbooks.
- The S3 Vectors per-account index and Titan embeddings client, extended to
  hybrid search. The Bedrock application inference profile for cost tagging.
- Cognito plus IAM callers, now on one AppSync schema instead of duplicated
  REST routes. The `account.created` event for feature set-up.
- The Makefile and Terraform layout, `make reset --dry-run`,
  `make get-token`, the Terraform-created test user, and end-to-end tests
  with an independent client.
- The ses-mail `deliver-to-jmap` rule → SQS pattern, retargeted to a queue
  jmail owns and carrying the recipient address instead of account and
  mailbox IDs.
