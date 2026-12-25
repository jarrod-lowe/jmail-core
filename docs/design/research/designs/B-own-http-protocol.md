# Candidate B: Own HTTP protocol (purpose-built JSON API on a coarse Lambda)

> **Superseded on search and on the summary model (2026-12-25).** Search is no
> longer one hybrid call, and E is no longer the fallback. How search
> works now is in [SEARCH-DESIGN.md](../../SEARCH-DESIGN.md) and
> [what that means for each candidate](../../ARCHITECTURE-CANDIDATES.md#what-the-search-result-means-for-each-candidate).
> Haiku 5.5 isn't available to this account, so its costs here are too low: see
> [the new figures](../03-search-ai.md#7f-re-costed-for-haiku-45-2026-12-25).
> The list of spikes to run before choosing is superseded too: see
> [where they stand](../../ARCHITECTURE-CANDIDATES.md#spikes-and-checks-for-the-build).
> The rest is kept as written on 2026-12-21.

## One-line pitch

A small, versioned `/v1` JSON-over-HTTP protocol designed around screens and
served by one fast-starting Go Lambda. It sits behind CloudFront and an API
Gateway HTTP API, with DynamoDB and S3 for storage, S3 Vectors for search, and
AppSync Events only for "state changed" nudges. Everything is ordinary code that
you can test on a laptop.

## Philosophy and when you'd pick it

- **The protocol is the product.** The concept's "Talking to clients" list (one
  call per screen, bulk ops with per-item results, a startup call, catch-up from
  a partial view, explicit versions, a fixed error set) is easiest to meet
  exactly when we write the protocol ourselves instead of mapping it onto
  GraphQL or JMAP. We own every byte on the wire, including HTTP semantics:
  `GET` and `ETag`/`304` for metadata, and immutable cached URLs for blobs.
- **Logic lives in one normal codebase, not in managed-service glue.** There is
  no APPSYNC_JS, VTL or JSONata business logic. Request handling, threading,
  people, search post-processing and the change log are plain Go functions with
  unit tests. Managed services do what they're good at: queues, schedules,
  storage, search, push and auth.
- **The price is Lambda on every request and a "monolith" to keep tidy.** Every
  API call runs our code, so cold starts and invocation costs are ours. The
  answer is one coarse Go function with a fast cold start and an internal
  module structure that keeps features apart at compile time (see "Feature
  extensibility").
- **Pick it if** you value testability, protocol control, HTTP caching and
  long-lived protocol versions for mobile above having the fewest Lambdas. It
  is also the candidate that is easiest to move later, to another region, to
  containers, or off AWS, because the protocol and domain logic aren't tied to
  any AWS resolver runtime.

## Diagram

```mermaid
flowchart LR
  subgraph Sources
    SES[ses-mail EventBridge rule]
    SCHED[EventBridge Scheduler<br/>RSS polls]
  end
  subgraph Intake
    QIN[SQS intake + DLQ]
    QRSS[SQS rss-poll + DLQ]
    RSSW[λ rss-fetcher]
    INW[λ intake-worker<br/>parse · thread · people]
  end
  subgraph Stores
    DDB[(DynamoDB on-demand<br/>core · messages · people<br/>+ change log, PITR)]
    S3[(S3 raw + files<br/>versioning + Object Lock)]
    S3V[(S3 Vectors<br/>index per account)]
  end
  subgraph Background
    PIPE[DynamoDB Streams → Pipes]
    QIDX[SQS index / purge / jobs + DLQs]
    IDXW[λ index-worker<br/>embed · summarise]
    JOBW[λ jobs-worker<br/>purge · export · import]
    BR[Bedrock: Titan V2 + Haiku 5.5 au.]
  end
  subgraph Edge_and_API[Edge and API]
    CF[CloudFront Free plan<br/>web app · /blobs · /v1]
    HAPI[API Gateway HTTP API<br/>JWT + IAM routes]
    API[λ api, Go<br/>/v1 protocol]
  end
  EVT[AppSync Events<br/>/acct/&lbrace;id&rbrace; channels]
  COG[Cognito Essentials]
  CLI[Web / mobile clients]
  SYS[Trusted processes<br/>SigV4]

  SES --> QIN --> INW
  SCHED --> QRSS --> RSSW --> QIN
  INW --> S3
  INW --> DDB
  INW -- nudge --> EVT
  DDB --> PIPE --> QIDX
  QIDX --> IDXW --> BR
  IDXW --> S3V
  IDXW --> DDB
  QIDX --> JOBW --> S3
  JOBW --> S3V
  CLI --> CF --> HAPI --> API
  SYS --> HAPI
  CF -- signed cookies --> S3
  API --> DDB
  API --> S3V
  API -- nudge --> EVT
  EVT -- WebSocket --> CLI
  COG -. JWT .-> HAPI
  COG -. JWT .-> EVT
```

## Components by concern

### Edge and API layer: CloudFront plus HTTP API (not a Function URL)

| Choice | Decision and reason |
|---|---|
| CloudFront | **Flat-rate Free plan** for one distribution with three behaviours: `/` is the web app on S3, `/blobs/*` is S3 through OAC with signed cookies, and `/v1/*` and `/sys/v1/*` go to the HTTP API. The plan bundles WAF, DDoS protection and Route 53 at $0. Limits: 1M requests and 100 GB a month, AWS-managed cache and origin-request policies only, and accounts on the AWS Free Tier aren't eligible. The fallback is pay-as-you-go CloudFront, which is also about $0 at our volume; we would lose the bundled WAF. |
| API origin | **API Gateway HTTP API** ($1.29/M in Sydney, no standing fee). Reasons over a Lambda Function URL: (1) the built-in **JWT authoriser** rejects bad or missing Cognito tokens before Lambda runs, so junk traffic costs nothing and auth isn't hand-rolled. (2) **IAM auth per route** gives trusted processes SigV4 with no secret. (3) A Function URL behind CloudFront OAC takes over the `Authorization` header for its own SigV4 signature, and POST/PUT bodies need a client-computed `x-amz-content-sha256` (AWS OAC-for-Lambda docs, from memory, **verify**). That's awkward for browsers and pushes the JWT into a custom header. The HTTP API costs about $0.40/month at 300k requests and adds about 10–20 ms. |
| Routes | `ANY /v1/{proxy+}` uses the JWT authoriser (people). `ANY /sys/v1/{proxy+}` uses IAM (ses-mail, jobs, canary, tests). Both go to the **same `api` Lambda** and the same handlers. Only the caller-resolution step differs. The previous attempt's duplicated route sets shrink to a single prefix switch. |

### Client API: the `/v1` protocol

Resource-oriented JSON where it helps caching, with RPC-style verbs where it
doesn't. The protocol is specified in OpenAPI 3.1 and JSON Schema in the repo,
and that spec is the contract.

| Need | Endpoint sketch |
|---|---|
| Startup and discovery | `GET /v1/startup?fields=…` returns the protocol range (`min`, `current`), accounts, enabled features, limits, labels, the first inbox page with requested fields, the current `state`, and push channel details. Every client makes this call first. |
| One call per screen | `GET /v1/threads?label=inbox&before=<cursor>&fields=subject,preview,from,unread,labels` returns items, not IDs. `GET /v1/threads/{id}?fields=…&messages=…` returns the thread with its messages and parsed bodies in one response. Any position in a big inbox is reachable through `at=<date or index>` on the label GSI, with no page walking. |
| Bulk ops | `POST /v1/threads:modify` with `{ids:[…], addLabels, removeLabels, read, flagged, ifState?}` returns `{results:[{id, ok} or {id, error:{kind, …}}], newState}`. The server validates every item, splits them into OK and failed, then commits the OK set in transactions of 100 items or fewer. |
| Search | `POST /v1/search` with `{text?, filters, as:"threads" or "messages", sort:"relevance" or "date", fields}` returns results with highlight ranges (see Search). |
| Catch-up | `POST /v1/sync` with `{since, windows:[{collection, query, range}], fields}` returns changed and entered items, removed or left IDs, new window bounds, `newState` and `hasMore` (see Catch-up). |
| Files | `POST /v1/uploads` checks quota and returns a presigned PUT or multipart parts, with `content-length-range` enforced. `GET /v1/blobs/{id}` returns `302` to a CloudFront URL, or the client uses the startup-issued signed cookie directly. |
| Errors | A fixed set: `invalidRequest`, `unauthenticated`, `forbidden`, `notFound`, `stateMismatch`, `cannotCalculateChanges`, `overQuota`, `rateLimited`, `unsupportedVersion`, `serverFail`. Each maps to an HTTP status for whole requests and appears in the `error.kind` of each item in bulk results. |
| Versioning | The major version goes in the path (`/v1`). Changes within a major are additive only: new optional fields, endpoints and error *details*, but never new error *kinds*. Clients send `Client-Version: web/1.4.2`, and the server logs it for deprecation telemetry. When `/v2` arrives, `/v1` stays as a thin **adapter package** that translates to the internal model, so an old mobile build keeps working until telemetry shows it's gone. Startup returns `min` so a client can tell the user to update. |
| HTTP caching | **Blobs** (raw MIME and attachments) are immutable and content-addressed, served with `Cache-Control: public, max-age=31536000, immutable` and cached at the edge behind signed cookies. **Parsed message bodies** (`GET /v1/messages/{id}/body`) are immutable too: `private, max-age=31536000, immutable`, so the browser or mobile cache never asks twice. **Mutable GETs** such as the thread list and thread view use `private, no-cache` with `ETag` set to the record or account modseq, so a revisit costs a `304` with no body. That still invokes Lambda, but saves bytes on slow links. No shared edge caching of per-user metadata: the Free plan can't use custom cache keys, and sharing would risk leaking data between users. |

### Intake and idempotency

- **Handover:** ses-mail's existing EventBridge-rule-to-SQS pattern targets an
  **SQS queue we own** (`jmail-intake`), with a resource policy allowing
  ses-mail's bus. The payload carries the S3 location, the recipient addresses,
  SES verdicts and headers. No account IDs.
- **Worker choice: a Lambda from the same codebase, not Step Functions
  Express.** The work is code-heavy (MIME, charsets, threading, people) and
  needs read-modify-write with conditional retries. SQS event source mappings
  give batching, `ReportBatchItemFailures`, `maxReceiveCount` 5 and then a DLQ,
  and a 4-day or longer retention buffer if we're down. Express adds ASL to
  test and a 256 KB payload limit for no gain here.
- **Steps in `intake-worker`:**
  1. Resolve each recipient address to an account (`ADDR#email#<normalised>`
     items owned by the accounts feature).
  2. Copy the raw MIME into our bucket as `raw/<acct>/<sha256>` with
     `If-None-Match: *`. The key is content-addressed, so this is idempotent.
  3. Stream-parse, writing attachments content-addressed in the same way.
  4. Thread and resolve people.
  5. Run one `TransactWriteItems`: the dedupe item
     `A#<acct>#DEDUP#email#<SES id>` (plus a Message-ID and hash check for
     resends) with `attribute_not_exists`, the message core and detail items,
     the thread update, label index entries, the modseq counter bump and the
     change entries.
  6. Publish the nudge.

  A redelivery fails the dedupe condition and is acknowledged as a success.
  Every type supplies its own dedupe key through the `MessageType` interface.
- **RSS:** EventBridge Scheduler (free at this volume) sends one schedule per
  feed to the `rss-poll` queue. `rss-fetcher` makes conditional GETs
  (`ETag`/`If-Modified-Since`, so no NAT is needed because the Lambda is outside
  any VPC) and drops each new entry onto `jmail-intake` as `type=rss`. The
  dedupe key is the feed plus the entry ID. Push sources and pull sources then
  share one intake path.

### Raw and file storage

- An S3 bucket per environment with **versioning plus Object Lock in governance
  mode**: a 30-day default retention, SSE-S3 and Bucket Keys. Objects are
  content-addressed and written once. Imported history goes straight into
  Intelligent-Tiering or Glacier Instant Retrieval at PUT time, which avoids
  the roughly $140 transition fee. Lifecycle rules handle
  `AbortIncompleteMultipartUpload` (1 day), noncurrent-version expiry and a
  `pending/` upload prefix expiring after 1 day.
- Downloads use CloudFront **signed cookies** scoped to `/blobs/<acct>/*`,
  issued at startup and refreshed. The private key sits in an SSM SecureString
  (no per-secret fee). A key group holds two public keys for zero-downtime
  rotation, and the key-age alarm and runbook carry over from the previous
  attempt.

### Metadata store and data model sketch

DynamoDB on-demand, with **one table per feature group** (core, messages,
people). There's no cost penalty for extra tables, and `TransactWriteItems`
spans tables. There are **no LSIs**, and **no single partition key holds a
whole account**: items are keyed by entity, so an account's data spreads across
many partitions. That fixes the previous attempt's 10 GB item-collection
ceiling.

| Entity | PK / SK (sketch) | Notes |
|---|---|---|
| Account | `A#<acct>` / `META` | Quota, features, `modseq` counter, tombstone horizon |
| Member / principal | `P#<sub or roleArn>` / `A#<acct>` | Who may act on which account |
| Thread | `A#<acct>#T#<threadId>` / `META` | Labels, flags, `lastMsgAt`, `unreadCount`, `latestReadMsgId`, `modseq` |
| Message core | `A#<acct>#M#<msgId>` / `CORE` | Common fields: type, from/to address IDs, date, subject, preview, attachments, `read`, `threadId`, `modseq` |
| Type detail | `A#<acct>#M#<msgId>` / `DETAIL#email` | Headers, MIME structure, body blob refs, lossy and truncated flags. A new type adds `DETAIL#<type>` |
| Thread membership | GSI1 `A#<acct>#T#<threadId>` / `<date>#<msgId>` | Opening a thread is one Query |
| Label index | GSI2 (sparse) `A#<acct>#L#<label>` / `<lastMsgAt>#<threadId>` | Inbox by date and any label view. Very large labels can be sharded by year if needed |
| Address / person | `A#<acct>#ADDR#<type>#<value>` / `PERSON`; `A#<acct>#PER#<personId>` / `META` | Typed addresses that are unique per account, and an auto-created flag |
| Threading keys | `A#<acct>#TK#email#<Message-ID>` / `THREAD` | Conditional-put "reservations" (see Threading) |
| Change log | `A#<acct>#CHG` / `<modseq, zero-padded>` | `{collection, id, kind}` with a TTL of 30–90 days. One partition per account, but write-light, and with no LSI it can grow and split |
| Token ledger | `A#<acct>#AI` / `<yyyy-mm>` | Conditional `ADD` for the budget |

**Fixing the out-of-order commit hazard** (02-api-sync §6.5): every committing
write reads the account's `modseq` N and commits a single `TransactWriteItems`
that includes `Update A#<acct>/META SET modseq = N+1 IF modseq = N`, together
with the data items stamped N+1 and their `CHG` entries. Commits for an account
are therefore **serialised by the condition**, so a lower modseq can never
become visible after a higher one, and a client that synced to 11 can't miss
10. A conflict retries inside the Lambda with jitter: a plain loop in Go, which
APPSYNC_JS can't do. One modseq covers a whole bulk chunk of up to roughly 90
data items. Contention is rare at hundreds of writes a day per account. Bulk
import uses a batch-per-modseq path (see Background work). The counter item is
the only per-account hotspot, and a single item handles hundreds of conditional
writes a second.

### Threading

- Email follows a JWZ-style process:
  1. For the message's own Message-ID and every ID in `References` and
     `In-Reply-To`, read the `TK#` reservations.
  2. If any of them names a thread, join that thread. Otherwise create a new
     thread and **conditionally put** reservations for all of the IDs,
     including ones not yet seen, so an earlier message arriving late finds its
     thread.
  3. If concurrent workers race, the losing conditional put reads the winner's
     reservation and retries.
  4. If the references span two existing threads (out-of-order arrival
     revealing a link), record a `thread.merge-needed` event. The merge itself
     is the later "merge threads" feature, run as a chunked jobs-worker flow.

  The fallback is subject matching (normalised subject plus a time window)
  when there are no references. Texts thread by contact and RSS by feed or
  article, each through the type's `Threader` implementation.
- **Room for move, merge and split:** a message's `threadId` lives on its core
  item and in GSI1 only. Moving a message rewrites one item plus its
  reservations. A merge or split is a chunked loop in `jobs-worker`, run as a
  Step Functions Standard flow for very large threads, and each chunk gets its
  own modseq, so clients see a consistent sequence.

### People

- A person is auto-created per new address, through a conditional put on
  `ADDR#<type>#<value>` and then a `PER#` item flagged `auto`. Intake resolves
  addresses to person IDs as part of the message transaction.
- A search filter on a person expands at query time to the person's addresses
  (`$in` in S3 Vectors, or parallel GSI queries in DynamoDB), so later merges of
  people never force a re-index.

### Search

- **Exact-only queries** (label, read, flagged, type, date range, sender or
  person) go to **DynamoDB** GSIs: the label index plus an address index
  (`A#<acct>#FROM#<addr>` / `<date>`). Several addresses are merged k-way by
  date inside the Lambda.
- **Queries with text or meaning** go to an **S3 Vectors `ENHANCED` index per
  account**: hybrid BM25 plus Titan V2 vectors at 512 or 1,024 dimensions, with
  RRF fusion. Immutable fields are stored as filterable metadata (type, address
  IDs, date, threadId), and `subject` and `body` are full-text keys, 4 KB or
  less after cleaning. **Mutable state (labels, read, flagged) is not stored in
  vectors**, which avoids re-putting every message in a thread on each label
  change.
- **Post-processing that the API Lambda adds** (this is where B earns its
  Lambda):
  1. **Highlighting.** S3 Vectors returns full-text metadata, so the Lambda
     tokenises the returned subject and body with an English analyser
     approximation (lower-casing plus a Snowball stemmer in Go) and returns
     match offsets and a best-window snippet. Phrases are approximate.
  2. **Date ordering.** It over-fetches the top K (around 200–500) by
     relevance, then re-sorts by date when `sort:"date"`, documented as "the
     newest among the most relevant".
  3. **Mutable-state filtering.** It batch-gets the threads from DynamoDB to
     apply label, read and flag filters and return current state.
  4. **Thread grouping** for `as:"threads"`, keeping the best message per
     thread.
  5. **Cursor paging** over the fetched top K.
- **Fallback** if BM25 quality falls short: per-account Tantivy segments on S3,
  queried from the same Go codebase (or a Rust helper), keeping S3 Vectors for
  semantic search (the dropped option E, kept only as a fallback).

### AI summaries and budget cap

- Index and summary work runs off **DynamoDB Streams → EventBridge Pipes**
  (filtering on message-created and thread-changed) into an SQS queue, then
  `index-worker`, which does the following:
  1. Cleans the text using the carried-over `textproc` package.
  2. Embeds it with Titan V2 in-Region.
  3. Calls `PutVectors`.
  4. Debounces thread summaries: a `SUMPENDING` item plus an SQS delay of 2–5
     minutes, so a burst of replies produces one summary.
  5. Calls **Claude Haiku 5.5 through the `au.` geo profile**, which stays in
     Sydney and Melbourne, with thinking off and an incremental prompt (the
     previous summary plus new messages).
- **Caps:**
  1. A per-account monthly **token ledger**: a conditional `ADD` before each
     call. When it's over the cap, summaries are deferred while embedding
     continues.
  2. An account-level **AWS Budgets "block Bedrock" action** (SCP, since
     2026-12-01) as the hard stop.
  3. A zero-retention Bedrock project mode, enforced by SCP.

### Catch-up sync and live updates

- **Catch-up** (`POST /v1/sync`):
  1. Query the `CHG` partition for `modseq > since`, at most 1,000 entries per
     page.
  2. Load the changed records with BatchGet, projecting the requested fields.
  3. For each client window, such as "inbox, newest 500" or "label X from date
     D", return the changes in or entering the window, the IDs that left it,
     and the new window bounds.

  If `since` is older than the account's tombstone horizon, the response is
  `cannotCalculateChanges` and the client reloads its window. Widening a window
  is an ordinary paged `GET` followed by syncing from the same `state`. The
  result is JMAP's `changes` and `queryChanges` without JMAP framing, and the
  ordering is exact because of the serialised modseq above.
- **Live updates:** an AppSync Events API has a `client` namespace with
  channels `/acct/<acctId>`, Cognito auth for subscribing, and an `onSubscribe`
  APPSYNC_JS handler that checks membership through a DynamoDB data source (no
  Lambda). The message is a tiny `{"state": N}` nudge with no content. The
  client then calls `/v1/sync`.
- **How the backend publishes. The decision is Lambda-direct with IAM, not an
  EventBridge API destination.** Every committing write already runs in our Go
  code (`api` or a worker), so the shared commit helper makes an **IAM
  SigV4-signed HTTP publish** to the Events endpoint after the commit. The
  publish namespace allows IAM only. **There's no secret to rotate.**
  - Lost nudges (a crash between commit and publish) are harmless: the next
    nudge, a reconnect or the client's catch-up on focus closes the gap.
  - The alternative, Streams → Pipe → EventBridge API destination, needs no
    code but authenticates with an **AppSync API key**. That key is a
    long-lived secret with a maximum expiry of about 365 days (**verify**),
    held in an EventBridge connection. Rotating it means a second key,
    updating the connection, deleting the old key, and a key-age alarm. That's
    exactly the kind of secret babysitting the concept wants to avoid, so we
    only take that route if we want push fully decoupled from the code.

### Auth

- **People:** Cognito user pool on the Essentials tier (10k MAU free forever),
  with passkeys or TOTP MFA and `AllowAdminCreateUserOnly` for invite-only
  access. **No Cognito trigger Lambdas.** The first `GET /v1/startup` does a
  conditional put of the account and member items with a default quota, and
  emits `account.created` to EventBridge so each message type sets up its
  defaults (through `jobs-worker`).
- **Trusted processes:** IAM SigV4 on `/sys/v1/*` (ses-mail's deliverer, if
  it ever calls the API, plus the canary, jobs and the independent test client).
  The Lambda maps the caller's role ARN to a `P#<roleArn>` principal item that
  lists the allowed accounts and operations.
- **Per-account check:** kernel middleware resolves the principal, then checks
  membership for the `accountId` named in the path (`/v1/accounts/{acct}/…`)
  before any handler runs. Handlers receive an `AccountScope` object and can't
  build keys for other accounts, because the repository layer requires it.
  Membership is cached in memory for 60 s in a warm container.
- Later scoped tokens (scripts and AI assistants) would use a Lambda authoriser
  route on the HTTP API with hashed tokens, or Cognito M2M with scopes.

### Background work, retries and DLQs

- Every async path is **SQS with a DLQ** (intake, rss-poll, index, purge,
  jobs): `maxReceiveCount` 5, 14-day DLQ retention, a CloudWatch alarm on each
  DLQ's depth, and a `make redrive QUEUE=…` runbook. Workers are idempotent
  through conditional writes and content-addressed keys.
- **Long flows** (Gmail import, thread merge, account delete, export) run on
  Step Functions **Standard** with Distributed Map, calling `jobs-worker` and
  `intake-worker` in batch mode. Standard is affordable because it's rare.
- **Gmail import:**
  1. The user uploads a Takeout mbox through a multipart presigned PUT.
  2. `jobs-worker` indexes the message offsets into JSONL.
  3. Distributed Map runs batches of about 100 through `intake-worker`
     (S3 range reads, one modseq per batch, writes to Glacier Instant
     Retrieval).
  4. Summaries are limited by the ledger, for example to threads from the last
     two years, or generated lazily when a thread is first opened.

### Delete, trash, retention and hard delete of derived data

- **Trash** is a label plus `trashedAt`, and a `PURGE#<threadId>` marker item
  with a TTL of the trash period. When TTL removes the marker, its Streams
  record goes through a Pipe to the purge queue, and `jobs-worker` (purge mode)
  does the following:
  1. Deletes the message, detail, membership, threading-key and
     summary items.
  2. Calls `DeleteVectors`.
  3. Deletes every S3 object version with the purge role, which holds
     `s3:BypassGovernanceRetention`.
  4. Invalidates the CloudFront paths of deleted blobs.
  5. Writes tombstone `CHG` entries.
- **Immediate "delete for good"** enqueues the same purge right away. Downloads
  are blocked as soon as a `deletedAt` is set, because signed-cookie access is
  checked against the blob's metadata on the `302` path, and edge caches are
  invalidated.
- **Documented residue:** DynamoDB PITR keeps deleted items for the PITR
  window, which we choose (7 days suggested). This is stated in the user-facing
  privacy note.
- Per-type retention rules (for example call recordings) are a `retention`
  attribute that sets the purge marker's TTL.

### Backup, PITR and export

- DynamoDB PITR (7–35 days, restoring to a new table). S3 versioning plus
  Object Lock in governance mode for 30 days. Optional cross-Region replication
  of `raw/` to Glacier Deep Archive for disaster recovery (about $0.50/month
  per 500 GB, **verify** the Sydney rate). No AWS Backup for S3, which would
  cost $21–30/month.
- **Export:** `POST /v1/exports` starts a Standard flow in which `jobs-worker`
  streams raw EML objects into mbox or zip files, plus JSON for metadata
  (threads, labels, people, summaries), and returns a presigned URL. RSS
  exports as JSON Feed or OPML.

### Observability

- Structured JSON logs (`slog`) with request, account and modseq fields.
- OpenTelemetry tracing in-process, exporting to X-Ray's OTLP endpoint
  **without the ADOT collector layer**, which added cold-start time last
  attempt (**verify** the direct-export setup for Lambda). The trace ID is
  propagated through SQS message attributes so intake can be followed end to
  end.
- About 10–15 alarms: API 5xx and p95 latency, DLQ depths, Lambda errors and
  throttles, Bedrock ledger at 80% and 100%, canary-not-seen, and a stale
  modseq-conflict rate. Up to 3 dashboards are free. Logs-based metrics rather
  than high-cardinality custom metrics.
- **Canary:** ses-mail's hourly canary mail is looked up via
  `GET /sys/v1/accounts/{canary}/messages?messageId=…`, reached through the IAM
  route.

### Feature extensibility: avoiding the monolith while keeping one binary

One Go module, with features as packages that the compiler and a linter keep
apart:

```text
kernel/            small, stable core: never imports features/
  protocol/        router, versions, error kinds, field selection, bulk-result helpers
  auth/            principal resolution, AccountScope, membership
  changes/         modseq commit helper (transact + CHG + publish nudge)
  blobs/           content-addressed storage, presign, signed cookies
  events/          in-process hooks + EventBridge publisher
  registry/        Feature interface: Routes(), SyncCollections(), Startup(), OnEvent()
features/
  accounts/  labels/  threads/  people/  search/  summaries/  files/
    api/           the ONLY package other features may import (types + interface)
    internal/      storage keys, handlers, logic (Go `internal/` enforces privacy)
types/             message types, each implements kernel MessageType
  email/  rss/     (dedupe key, Threader, detail schema, text extraction, export)
cmd/api, cmd/intake-worker, cmd/index-worker, cmd/rss-fetcher, cmd/jobs-worker
```

- **Isolation rules:** Go `internal/` packages plus `depguard` or
  `go-arch-lint` in CI stop feature X from importing feature Y's internals or
  table keys. Each feature owns its item prefixes, its table or tables, and its
  routes, and reaches other features only through their `api` interfaces. The
  kernel exposes extension points and never names a feature.
- **New message type** (for example SMS): add a `types/sms` package that
  implements `MessageType` (dedupe key, threading rules, `DETAIL#sms` schema,
  searchable text, export format), add its source adapter queue, and register
  it. The kernel and the email and RSS types are untouched.
- **New feature** (for example rules): a package that registers routes and
  `OnEvent("message.stored")` handlers.
- **Honest limits:**
  - It is still **one deployable per `cmd`**. A panic or a heavy dependency in
    one feature affects every route's cold start and availability.
  - The `api` function's IAM role is the union of what its features need.
  - Features can't be deployed independently.

  Mitigations: heavy dependencies and privileged permissions (Bedrock, purge
  bypass, Step Functions) stay in workers, a binary-size and init-time budget
  is checked in CI, and **the escape hatch is cheap**. Any route group can be
  split into its own Lambda later by adding an HTTP API route, because handlers
  depend only on kernel interfaces.

### IaC, environments and CI

- Terraform plus a Makefile, following the previous attempt and ses-mail
  (`environments/{_shared,test,prod}`, a state bucket script, SSM discovery,
  `aws_iam_policy_document`). Go cross-compiles arm64 binaries in seconds, so
  `make deploy ENV=test` from a laptop gives a real test environment quickly.
  `make get-token`, a generated test user and `make reset --dry-run` carry
  over.
- GitHub Actions with OIDC: each PR deploys to test and runs the unit tests,
  `golangci-lint`, `govulncheck`, tflint, checkov or trivy, gitleaks,
  markdownlint, cspell and the **independent protocol client suite**. A merge
  deploys prod. `terraform plan` output is posted on the PR.
- **Test-first in practice:**
  - Handlers are pure functions of the form
    `func(ctx, AccountScope, Req) (Resp, error)` over repository interfaces,
    with table-driven unit tests and in-memory fakes. Contract tests for the
    repositories run against the real test environment's DynamoDB.
  - The protocol spec (OpenAPI) drives schema-validation tests. A **separately
    written TypeScript client** (the future web client's SDK, not generated
    from the Go code) exercises `/v1` against the deployed test environment,
    including version-compatibility tests that replay recorded `v1` requests.
- **Zero-downtime schema change:** there's no DDL. Use versioned item shapes,
  read-both and write-new, lazy migration on read, backfills through
  `jobs-worker` with a Distributed Map scan, and GSIs added online. Lambda
  aliases let old and new code overlap safely, because the item formats are
  forward-compatible.

## Lambda inventory

All of these are **Go on `provided.al2023`, arm64**, built from one module with
one `cmd/` each. No Lambdas are needed for Cognito triggers, AppSync Events
handlers or schedules.

| Lambda | Trigger | Why it can't be a direct integration |
|---|---|---|
| `api` (512–1024 MB) | HTTP API (JWT and IAM routes) | The whole point of B: protocol logic, field selection, per-item bulk validation, modseq commit with retry loops, k-way merges, search post-processing and highlighting, presigning. The HTTP API has no DynamoDB integration. |
| `intake-worker` (512 MB) | SQS intake | MIME parsing, charsets, threading reservations and people. No managed service parses MIME. |
| `rss-fetcher` (256 MB) | SQS rss-poll (from Scheduler) | HTTP fetch with conditional GETs and XML or Atom parsing. |
| `index-worker` (256 MB) | SQS index (from Streams via Pipes) | Text cleaning, prompt assembly, the ledger, embed, PutVectors and the summary. *This could be Step Functions Express with direct Bedrock and S3 Vectors integrations. B keeps it in code for testability and prompt building.* |
| `jobs-worker` (512 MB) | SQS purge and jobs; Step Functions tasks | Multi-store hard delete, export packaging, mbox splitting for import, account setup handlers, key-age check, thread merge chunks. |

**Five functions, one codebase.** Compared with the previous attempt's roughly
28, the user-facing path is a single hop.

**Why Go rather than Rust:**

1. The previous attempt's proven Go code carries over directly: the streaming
   MIME parser, charset fallback, `textproc`, the S3 Vectors, embedding and
   summary clients, logging and tracing.
2. Cold starts on arm64 are about 50–150 ms with the AWS SDK initialised, which
   is plenty against the 1 s startup target.
3. Fast builds suit "deploy from laptop".
4. One person can maintain it.

Rust would trim init time to about 20–60 ms and memory slightly, but it would
mean rewriting the parser and libraries for a gain users wouldn't notice.

## Cost estimate

Scenario: 10 accounts, 5M messages, 500 GB of blobs, 3,000 messages a day
(about 90k a month), about 300k API requests a month, Sydney prices from the
research notes.

| Line | Idle / month | Normal / month |
|---|---|---|
| DynamoDB (20 GB storage, mostly in the 25 GB free tier; PITR $4.56; writes $1.60; reads $1.43) | ~$5 | ~$8–10 |
| S3 (500 GB, mostly Intelligent-Tiering or Glacier IR; PUTs ~$1) | ~$4–5 | ~$5–6 |
| S3 Vectors (10 × ~5 GB = $3.30 storage; PUTs batched ~$1–2; queries ~$0) | ~$3.30 | ~$4–5 |
| Lambda (api ~300k × 100 ms × 512 MB ≈ 15k GB-s; workers ≈ 15k GB-s) | $0 | ~$0.50 (often inside the free tier) |
| API Gateway HTTP API (300k × $1.29/M) | $0 | ~$0.40 |
| CloudFront Free plan (including WAF and Route 53) | $0 | $0 |
| AppSync Events (well under 1M operations) | $0 | ~$0.10–0.50 |
| SQS, Pipes, EventBridge Scheduler and bus | $0 | ~$0.30 |
| Step Functions (Standard, rare flows) | $0 | ~$0.10 |
| Cognito Essentials (fewer than 10k MAU) | $0 | $0 |
| CloudWatch (logs ~1–2 GB, 10–15 alarms, ≤3 dashboards) | ~$1.50 | ~$2.50–3.50 |
| **Infrastructure subtotal** | **~$14–15** (all data at rest, no service fees) | **~$21–26** |
| Bedrock (10 accounts × [Haiku 5.5 incremental summaries ~$2.50 + Titan ~$0.23]) | $0 | **~$27** (capped by the ledger and Budgets) |
| **Total** | **~$14–15** | **~$48–53** for 10 accounts (≈ **$5–6 per account**) |

- Against the concept's "$10–20 at normal personal use": a **single heavy
  account** comes to about $8–12 a month including AI. The 10-account figure is
  the scenario total. AI is the main variable, and halving summaries (skipping
  bulk mail) or using Nova Micro (about $0.75 per account) brings 10 accounts
  to about $30–35.
- **The cost of Lambda on every request is small in money:** about $0.90 a
  month for the API path (Lambda plus HTTP API) at 300k requests. The real cost
  is latency (see Responsiveness).
- **One-off Gmail import per account** (500k messages, 50 GB):

  | Item | Cost |
  |---|---|
  | DynamoDB writes (12.5M WRU) | ~$9 |
  | S3 PUTs (~700k objects) | ~$4 |
  | Lambda | ~$1 |
  | Step Functions | ~$1–2 |
  | S3 Vectors PUT | ~$1 |
  | Titan embeddings | ~$13 |
  | Haiku 5.5 summaries, every thread | ~$80–100 |
  | **Total, full** | **~$110–130** |
  | **Total, recent threads only or lazy summaries** | **~$30–45** |

## Responsiveness

| Path | Expected (warm) | Notes |
|---|---|---|
| Startup | ~150–300 ms server time | Parallel goroutines: account and member, labels, first 50 inbox threads (GSI query plus BatchGet). A cold start adds about 100–200 ms (Go init plus the first TLS to DynamoDB). Under 1 s even cold. |
| Open thread | ~100–250 ms | GSI1 query plus small bodies from DynamoDB, or parsed body objects from S3 fetched in parallel. Bodies already seen come from the browser cache (`immutable`). |
| Typical call (list page, bulk modify of 40) | ~50–150 ms | Bulk: one read, 1–2 transactions and one Events publish. |
| Search | ~0.4–1.5 s | Titan query embedding (~100–200 ms) + S3 Vectors hybrid (100 ms to ~1 s, full-text latency unpublished) + DynamoDB recheck (~20 ms) + highlighting (a few ms). Within 2 s. Exact-only searches take about 100 ms. |
| Intake to visible | ~2–6 s | SQS long-poll pickup (under 1 s) + S3 copy, parse and transaction (~0.3–2 s, plus a cold start) + nudge (~100 ms) + client sync (~150 ms). Comfortably inside 30 s. Indexing and summaries lag by minutes because of debouncing. |

**Cold-start exposure** is the main latency risk. *Every* API call runs Lambda,
and when a client opens with several parallel requests (startup, a thread, a
blob `302`), each concurrent request may land on a new cold environment. Go
keeps each cold start to about 100–200 ms, and HTTP API plus CloudFront add
about 20–40 ms on every call. That's acceptable under the concept's
"occasional slow first request after idle". Provisioned concurrency is
**rejected** because it's a standing cost. A cheap mitigation is a client
"warm-up" `HEAD /v1/ping` as the push WebSocket connects.

## How it fares against the concept

| Requirement | Verdict | Reason |
|---|---|---|
| Idempotent intake | ✅ | Conditional dedupe item in the same transaction, plus content-addressed S3 keys. Per-type keys come through `MessageType`. |
| Never lose a message | ✅ | ses-mail rule → our SQS (retention 4–14 days) → DLQ plus alarm. The raw message is copied to an Object-Locked bucket before the commit. |
| Delta catch-up from a partial view | ✅ | A `CHG` log on a serialised modseq gives exact ordering. Window semantics, tombstone horizon and `cannotCalculateChanges`. |
| Live updates within seconds | ✅ | AppSync Events nudge, published with IAM straight from the committing Lambda. No secret. |
| Mixed-type threads | ✅ | Message core plus `DETAIL#<type>`. A thread holds message IDs of any type. |
| Move, merge or split later | ✅ | `threadId` lives on the core item and in GSI1 only. Merges are chunked jobs with a modseq per chunk. |
| Hard delete, including derived data | ✅ | A purge worker covers DynamoDB, S3 versions (governance bypass), S3 Vectors, summaries and CloudFront invalidation. ⚠️ PITR residue up to the chosen window. |
| Export | ✅ | Raw EML is stored as is. mbox, zip and JSON export via a Standard flow. |
| Strict account isolation | ✅ | Kernel membership check, `AccountScope`-only repositories, a vector index per account, blob cookies scoped to the account path. ⚠️ Enforced in code rather than by IAM `LeadingKeys` (the API role spans all accounts). |
| Zero-downtime schema change | ✅ | No DDL. Versioned items, read-both and write-new, online GSIs. |
| One-person maintainability | ✅ | Five Lambdas, one language, no servers or patching, no secrets to rotate except the CloudFront key pair, which has an alarm. |
| Test-first ease | ✅ | The strongest of the candidates: plain Go handlers, local unit tests, an independent TypeScript protocol client. |
| Real test environment deployable from a laptop | ✅ | `make deploy ENV=test`, with Go building in seconds. |
| Region-portable | ✅ | All services are regional and in Sydney. The region comes from the environment. The `au.` Bedrock profile is region-specific config (each region uses its own geo profile). |
| Explicit protocol versions for late mobile apps | ✅ | `/v1` path with additive changes only, adapters for old majors and client-version telemetry. |
| HTTP caching not defeated | ✅ | Immutable blobs and bodies, ETag and `304` on GETs. |
| Features stay apart | ⚠️ | Enforced at compile time by packages and a linter, but they share a deployable, a cold start and an IAM role. |
| Close to zero idle cost | ⚠️ | No service fees, but about $14 a month of data at rest at full scenario size (true for every candidate). |
| Fewest Lambdas | ⚠️ | Five Lambdas, and Lambda on every request. Deliberately traded for testability and control. |
| Search: highlighting and filters | ⚠️ | Highlighting is approximate (computed in the API), date sort only within the top K, and S3 Vectors BM25 is five weeks old. |

## Strengths

- **The best protocol fit.** Every "Talking to clients" requirement maps to a
  plainly specified endpoint we control: field selection, per-item bulk
  results, the startup call, window sync and a fixed error set.
- **The best testability and debuggability:** ordinary Go, local unit tests, a
  separately written protocol client, and no resolver runtimes or VTL.
- **Real HTTP caching** and explicit `/v1` path versioning with adapter
  packages, which makes it the easiest of the candidates for slow links and
  late-updating mobile apps.
- **The serialised modseq commit is easy here:** a Go retry loop around a
  conditional transaction, which managed resolvers can't loop over.
- **The API Lambda adds value to search:** highlighting, date re-sort,
  mutable-state rechecks and thread grouping on top of S3 Vectors.
- **No long-lived secrets** for push (IAM publish) or for machine callers (IAM
  routes).
- **Portable:** the protocol and domain logic would move to containers or
  another cloud with little change.
- **Large reuse** of the previous attempt's Go code.

## Weaknesses and risks

1. **Lambda on every request.** Cold starts land on user-facing calls, possibly
   several in parallel at app open, plus 20–40 ms of HTTP API and CloudFront
   overhead on every call. The money is trivial. The latency is the risk, and
   provisioned concurrency would break the no-standing-cost rule.
2. **Monolith drift.** One binary, one cold-start budget and one IAM role for
   the API. "Features stay apart" relies on discipline plus linting rather
   than deployment boundaries. A careless dependency slows every route.
3. **S3 Vectors full-text maturity:** BM25 quality, no phrase or boolean
   syntax, unpublished latency, and highlighting we compute ourselves
   (approximate for stemming and phrases). The fallback (Tantivy on S3) is
   real work.
4. **We own more protocol surface**: spec, SDK, adapters and docs. There's no
   off-the-shelf GraphQL client cache (Apollo or urql), so optimistic updates
   and undo need our own client store. That's partly offset by owning the sync
   model end to end.
5. **Isolation is enforced in application code.** A bug in the kernel scope
   check could cross accounts. Mitigations: repository-level scoping, tests,
   and optional IAM session tags with `LeadingKeys` later.
6. **CloudFront Free plan limits:** 1M requests a month across the app, blobs
   and API; managed policies only; Free Tier accounts ineligible. The fallback
   is pay-as-you-go, which loses bundled WAF.
7. **AI cost dominates** the 10-account month and the import. It depends on the
   ledger and Budgets cap working as designed.

## Open questions / spikes to run before choosing

1. **Cold-start measurement:** a Go arm64 `api` with the AWS SDK, behind the
   HTTP API and CloudFront from Sydney. Measure p50 and p99 for cold, warm,
   and five parallel cold requests. Pass mark: startup under 1 s cold.
2. **S3 Vectors hybrid on a 500k-message account:** latency, BM25 relevance on
   real mail, combining filters with `queryTexts`, and whether returned
   full-text metadata is enough for good snippets.
3. **Modseq contention:** simulate an intake burst (a busy mailing list or RSS
   poll) concurrent with bulk user ops on one account, and measure conflict
   retries and p99.
4. **CloudFront Free plan in practice:** confirm the account is eligible,
   whether invalidations are included, what happens at the 1M-request
   allowance, and that signed cookies work under managed policies.
5. **AppSync Events IAM publish from Go:** confirm SigV4 HTTP publish to the
   Events endpoint and an `onSubscribe` DynamoDB membership check without
   Lambda.
6. **OTel direct export to X-Ray from Lambda without ADOT:** the cold-start
   cost and whether traces cross SQS.
7. **Lint enforcement of feature boundaries:** prototype `go-arch-lint` rules
   on a two-feature skeleton.

## What carries over from the previous attempt

- The **state and change-log pattern** (counter plus zero-padded change items
  in the same transaction, a TTL, and `cannotCalculateChanges`), re-keyed off
  the single account partition and with commits serialised by the counter
  condition.
- **Go code:** the streaming MIME parser, charset fallback and lossy flag,
  header forms, previews and truncation, `textproc`, the embedding, S3 Vectors
  and Bedrock summary clients, and `logging`, `tracing` and `awsinit`. The
  JMAP-specific `jmaperror` and `plugincontract` are dropped.
- **Blob ideas:** presigned and multipart uploads, CloudFront signed delivery
  with a key group, the key-age alarm and rotation runbook, pending-upload
  expiry, and soft delete followed by async cleanup.
- **The IAM SigV4 machine path** with a principal allow-list, simplified to one
  `/sys/v1` prefix.
- **`account.created` fan-out** so features set themselves up.
- **Terraform and Makefile layout**, SSM discovery, `make get-token`,
  `make reset --dry-run`, the generated test user, and the GitHub Actions
  checks from the email and libs repos.
- **Lessons applied:**
  - Five coarse Lambdas instead of about 28, with no Lambda-to-Lambda calls or
    API Gateway hairpins.
  - No ADOT collector layer.
  - Real Message-ID and SES-ID deduplication.
  - Full JWZ-style threading.
  - Push built from day one.
  - Per-thread summaries.
  - S3 versioning kept on, since uploads go through presigned PUT to
    `pending/`.
