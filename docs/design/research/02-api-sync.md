# 02 — Client-facing layer: API, sync and live updates

Research date: 2026-12-21. Region: ap-southeast-2 (Sydney).

Prices below are Sydney prices taken from the AWS Price List API regional offer
files (`pricing.us-east-1.amazonaws.com/offers/v1.0/aws/<service>/current/ap-southeast-2/index.json`),
publication dates: API Gateway 2026-12-10, AppSync 2026-09-11, Cognito
2026-11-19, CloudFront 2026-12-18, EventBridge 2026-12-10, Lambda/DynamoDB
current at fetch. Facts are from AWS docs/pricing pages fetched on 2026-12-21
unless a date is given. Items marked **(unverified)** are from memory or third
parties and should be checked before relying on them.

## Requirements recap (from CONCEPT.md "Talking to clients")

| # | Requirement | Short name |
|---|---|---|
| R1 | One call per screen; queries return items with client-chosen fields | screen-call |
| R2 | Bulk ops with per-item success/failure | bulk |
| R3 | Startup call (account, features, limits, labels, first inbox page) | startup |
| R4 | No general-purpose batching; independent parallel requests; HTTP caching not defeated | no-batch / cache |
| R5 | Delta catch-up from a client-held *partial* view; exact convergence; widen/narrow window | delta |
| R6 | Explicit protocol versions | versioning |
| R7 | Discovery (accounts, features, limits) | discovery |
| R8 | Live updates within seconds (incl. changes by background processing) | live |
| R9 | Small fixed set of error kinds, per request or per item | errors |
| R10 | Web first, mobile later; slow/unreliable connections | clients |
| R11 | Two caller kinds: people (login, MFA, invite-only) and trusted processes; both reach the same ops | auth |

Scale assumption used for cost estimates: ~10 accounts, ~300k API requests per
month in total, ~50k live-update deliveries per month, a few clients connected
~12 h/day (~100k connection-minutes per month). At this scale every option's
per-request cost is cents to low dollars; the deciding factors are standing
charges, Lambda count, and fit.

---

## 1. AWS AppSync GraphQL

### Capabilities relevant here

- **APPSYNC_JS resolvers without Lambda.** Supported data sources for JS
  resolvers: DynamoDB, OpenSearch, Lambda, EventBridge, HTTP, Amazon RDS (Data
  API / Aurora), Amazon Bedrock, and None
  ([resolver reference](https://docs.aws.amazon.com/appsync/latest/devguide/resolver-reference-js-version.html)).
  So reads/writes to DynamoDB, publishing domain events to EventBridge,
  calling Bedrock (e.g. on-demand summary), and calling any SigV4-signed AWS
  HTTP API via the HTTP data source can all be done without Lambda.
- **Runtime limits** ([quotas](https://docs.aws.amazon.com/general/latest/gr/appsync.html)):
  10 functions per pipeline; 32 KB code per resolver/function; 1,000 loop
  iterations; 30 s request execution time; 5 MB resolver response; 10,000
  resolvers per request; query length 15,000 tokens; schema 1 MB; 10,000
  request tokens/s in ap-southeast-2. APPSYNC_JS is a restricted JS subset
  (no network calls of its own, no async/await, no arbitrary libraries; one
  data-source call per function) **(runtime restrictions: verify detail)**.
- **Pipeline resolvers** chain up to 10 functions (e.g. auth check → read
  account counter → TransactWriteItems → publish to EventBridge).
- **Multiple auth modes on one API**: Cognito user pools, IAM (SigV4), OIDC,
  Lambda authoriser, API key; per-field/type directives (`@aws_cognito_user_pools`,
  `@aws_iam`). This directly matches R11: people with Cognito JWTs, ses-mail /
  background jobs / tests with IAM roles, same schema.
- **Subscriptions** over managed WebSocket: triggered by a mutation through
  the API (any authorised caller). 200 subscriptions per connection
  (adjustable); 240 KB subscription payload; enhanced filtering set
  server-side in the subscription resolver; subscription invalidation
  (100 req/s per account) to kick clients off when access changes.
- **EventBridge native target**: an EventBridge rule can invoke an AppSync
  GraphQL mutation directly (IAM auth only, public APIs only, input
  transformer maps event → variables)
  ([EventBridge docs](https://docs.aws.amazon.com/eventbridge/latest/userguide/target-appsync.html)).
  A `None`-data-source "publish" mutation therefore gives **Lambda-free push**
  from any backend event: DynamoDB Streams → EventBridge Pipes → event bus →
  rule → AppSync mutation → subscribed clients.
- **Merged APIs**: up to 10 source APIs per merged API (adjustable). Fits the
  "small core + features" shape: each feature owns a source API (schema +
  resolvers) and the merged API is what clients see. Useful but optional.
- **Caching**: server-side cache is an hourly instance (cache.small
  $0.044/h ≈ **$32/month standing**) — avoid. Use client-side caching and
  immutable blob URLs instead.

### Pricing (Sydney)

| Item | Price |
|---|---|
| Queries + mutations | $4.00 / million |
| Real-time updates (broadcasts + WebSocket ops incl. connects) | $2.00 / million (metered per 5 KB) |
| Connection-minutes | $0.08 / million |
| Cache | $0.044–6.775 / hour (standing!) |
| Free tier | 250k ops, 250k real-time updates, 600k connection-min / month, first 12 months only |

Concept scale: 300k × $4/M = $1.20; 50k updates ≈ $0.10; connections ≈ $0.01.
**~$1.30/month, zero when idle.** No hourly component unless caching is on.

### Fit

| Req | Fit | Notes |
|---|---|---|
| R1 screen-call | Excellent | Field selection is native; nested resolvers return items, not IDs. Watch N+1: use DynamoDB BatchGetItem in a single function, or denormalise list items. |
| R2 bulk | Good | Mutation returning a list of per-item result unions (`ItemOk`/`ItemError`). DynamoDB BatchWriteItem (25) / TransactWriteItems (100) from JS; per-item conditional failure reporting needs care (transactions are all-or-nothing; BatchWrite returns unprocessed items but not condition failures). Larger fan-out → Step Functions Express via HTTP data source, or Lambda. |
| R3 startup | Good | One query with several root fields; each root field resolves in parallel. |
| R4 no-batch/cache | Mixed | No homemade batching (good), but GraphQL over POST is not CDN/HTTP-cache friendly. Mitigate: immutable content (raw messages, bodies, attachments) via S3 presigned URLs or CloudFront signed URLs; GraphQL only for metadata. |
| R5 delta | Good | `changes(since: State, collection, window)` query on a modseq GSI (see §6). |
| R6 versioning | Fair | GraphQL encourages additive evolution with `@deprecated`. For explicit majors: separate APIs (or Merged APIs) on separate custom domains/paths, plus a `protocolVersion` field in the startup response and a client-sent header checked in a pipeline function. |
| R7 discovery | Good | Part of startup query. |
| R8 live | Excellent | Subscriptions + EventBridge target = no Lambda. Connection-minutes are near free. |
| R9 errors | Good | `util.error(msg, errorType)`; partial results with `errors[]`; per-item errors in the schema. Need to define the fixed error-kind enum ourselves. |
| R10 clients | Good | Amplify / Apollo / urql on web and mobile; offline caches (Apollo, urql Graphcache) handle optimistic updates + rollback. Payload trimmed by field selection. Response compression via CloudFront in front if needed **(AppSync native gzip: unverified)**. |
| R11 auth | Excellent | Cognito + IAM on one API; resolver checks `ctx.identity` against account membership. |

### What needs Lambda

Nothing for CRUD, delta queries, push, Bedrock calls. Lambda still needed
for: complex per-item bulk logic beyond 10-function pipelines, MIME parsing,
search fan-out that can't be expressed as one HTTP call, presigned S3 URL
generation **(APPSYNC_JS has no crypto for SigV4 presigning — verify; the
usual pattern is a small Lambda or CloudFront signed cookies issued by a
Lambda)**.

### Gotchas

- Debugging APPSYNC_JS (no npm, bundling restrictions); test-first needs the
  `EvaluateCode` API or local evaluation tooling.
- 30 s hard limit; no streaming responses.
- EventBridge target doesn't work with Private APIs.
- Free tier expires after 12 months (irrelevant at this scale).

---

## 2. AWS AppSync Events (pub/sub WebSocket channels)

- Serverless WebSocket pub/sub. Publish over HTTP or WebSocket; subscribe over
  WebSocket. Channels grouped in namespaces (auth + handlers per namespace);
  wildcard subscriptions (`/ns/account123/*`). Auth: API key, IAM, Cognito,
  OIDC, Lambda ([docs](https://docs.aws.amazon.com/appsync/latest/eventapi/event-api-welcome.html)).
- Handlers: `onPublish` (transform/filter/reject) and `onSubscribe`
  (authorise/reject) in APPSYNC_JS. Since **2025-04-24** handlers can call
  data sources: Lambda (incl. "direct" mode with no handler code), DynamoDB,
  Aurora, OpenSearch, HTTP, and EventBridge
  ([What's New 2025-04-24](https://aws.amazon.com/about-aws/whats-new/2025/04/aws-appsync-events-data-source-integrations-channel-namespaces),
  [data sources](https://docs.aws.amazon.com/appsync/latest/eventapi/data-sources-chapter.html)).
  Bedrock as an Events data source: **unverified**.
- No built-in persistence/history — a client that reconnects gets nothing it
  missed; catch-up must come from the request API (fine: R5 handles it).
- Limits: 5 events per publish batch; 1.2 MB publish payload; 5 channel
  segments of ≤50 chars; 25 publishes/s per connection; 50 namespaces.
- Publishing from backend without Lambda: EventBridge **API destination** to
  the Events HTTP endpoint (API-key auth; API destinations can't SigV4) —
  $0.24/M in Sydney. No native EventBridge→Events target found. IAM-signed
  publish needs Lambda / Step Functions HTTP task.
- **Pricing (Sydney):** $1.00 per million operations (inbound publishes,
  outbound broadcasts, handler invocations, connects, subscribes, pings);
  $0.08 per million connection-minutes; free tier 250k ops + 600k
  connection-minutes for 12 months. Concept scale: well under $0.50/month.
- **Fit:** pure push channel only (R8). Cheaper per message than GraphQL
  subscriptions and decoupled from the request API, so it pairs with an HTTP
  (REST/HTTP API) request layer. Channel-per-account (`/acct/{id}`) with an
  `onSubscribe` check of the Cognito `sub` against account membership
  (DynamoDB lookup from the handler, no Lambda).
- **Gotcha:** API-key auth for the backend publisher means a long-lived secret
  (rotation requirement in CONCEPT); keep the API key scoped to a
  publish-only namespace and rotate via two keys. Alternatively IAM publish
  from a Step Functions HTTP task **(Step Functions HTTP task IAM signing to
  AppSync: unverified)**.

---

## 3. API Gateway (HTTP API, REST API, WebSocket API)

### HTTP API

- First-class AWS integrations without Lambda (subtypes): EventBridge
  PutEvents, SQS Send/Receive/Delete/Purge, AppConfig GetConfiguration,
  Kinesis PutRecord, Step Functions Start/StartSync/Stop
  ([reference](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-develop-integrations-aws-services-reference.html)).
  **No DynamoDB**, no response mapping. So reads basically need Lambda (or
  Step Functions Express sync, which is slower and costs more).
- JWT authoriser (Cognito or any OIDC) built in; IAM auth supported.
- **Sydney price:** $1.29/M (first 300M), $1.18/M after. No standing cost.
- Fit: a conventional REST/JSON API with a Lambda per route group (or a
  "Lambdalith"). Field selection via `?fields=` sparse fieldsets; bulk
  endpoints; GET endpoints are HTTP-cache friendly (ETag/`Cache-Control:
  private`, CloudFront for public-ish/immutable). Versioning via `/v1/` path
  or header — explicit and simple.

### REST API

- AWS service integrations with VTL mapping templates to **any** AWS API,
  including DynamoDB (GetItem/Query/TransactWriteItems), SQS, Step Functions,
  EventBridge, S3 — Lambda-free reads/writes are possible but VTL is
  unpleasant to test and has poor error handling.
- Cognito user pool authoriser or IAM; request validation; usage plans/API
  keys; per-method throttling.
- **Response streaming** for REST APIs (HTTP_PROXY / AWS_PROXY only) launched
  **2025-11-19**: up to 15 min integration timeout, >10 MB payloads; not
  with endpoint caching ([What's New](https://aws.amazon.com/about-aws/whats-new/2025/11/api-gateway-response-streaming-rest-apis)).
- **Sydney price:** $3.50/M first 1B (per price list 2026-12-10). Cache is
  hourly ($0.02/h for 0.5 GB ≈ $14.6/month standing) — avoid.

### WebSocket API

- Routes on a JSON property; `$connect`/`$disconnect`/`$default`; integrations
  may be Lambda, HTTP, or AWS services (e.g. DynamoDB PutItem via VTL to
  store connection IDs on `$connect`).
- Backend pushes with `POST @connections/{id}` (SigV4,
  `execute-api:ManageConnections`) — one call **per connection**; fan-out to
  an account's N devices requires querying stored connection IDs then N
  posts. In practice that's a Lambda (or Step Functions Map with the
  `apigateway:invoke` integration — **unverified that it works for
  @connections**).
- Idle timeout 10 min; max connection lifetime **2 h**
  ([overview](https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-websocket-api-overview.html)).
  Clients must send keep-alives and reconnect; stale connection cleanup is on
  us.
- **Sydney price:** $1.30/M messages (32 KB increments), $0.325/M
  connection-minutes. Free tier 1M messages + 750k minutes for 12 months.
- Fit: works, but it's the most hand-built push option. Prefer AppSync
  Events or GraphQL subscriptions.

---

## 4. Lambda Function URLs + response streaming, CloudFront in front

- Function URL: free HTTPS endpoint (only Lambda costs: $0.20/M requests;
  $0.0000133334/GB-s arm64 in Sydney). Auth `NONE` or `AWS_IAM`. Put
  CloudFront in front with **Origin Access Control** for Lambda URLs (OAC for
  Lambda since 2024 **(date from memory)**) so only CloudFront can invoke;
  validate the Cognito JWT in the function (or in a CloudFront Function with
  KeyValueStore-held JWKS **(CloudFront Functions JWT validation: feasible
  with crypto module; verify)**).
- Response streaming: Node.js managed runtimes (others via custom runtime /
  Lambda Web Adapter); up to 200 MB; first 6 MB uncapped then 2 MB/s;
  Sydney adds $0.008/GB streamed. Not in a VPC via function URLs
  ([docs](https://docs.aws.amazon.com/lambda/latest/dg/configuration-response-streaming.html)).
  Useful for streaming an AI summary or a long search result, not essential.
- **CloudFront flat-rate plans** (introduced 2025-11 per the
  [AWS blog](https://aws.amazon.com/blogs/networking-and-content-delivery/introducing-flat-rate-pricing-plans-with-no-overages);
  [docs](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/flat-rate-pricing-plan.html)):
  Free $0 (1M requests, 100 GB, 5 cache behaviours, WAF, CloudFront
  Functions, 5 GB S3 credit, up to 3 Free plans per account), Pro $15 (10M
  requests, KeyValueStore, CloudFront Functions network calls, access logs,
  50 GB S3 credit), Business $200 (custom cache/origin-request policies),
  Premium $1,000. **Gotchas:** custom cache policies and custom origin-request
  policies are Business+ only (Free/Pro use AWS managed policies only, e.g.
  `CachingDisabled`, `UseOriginCacheControlHeaders`,
  `AllViewerExceptHostHeader`); KeyValueStore needs Pro; accounts "using AWS
  Free Tier" are not eligible; one distribution and one apex domain per plan.
  Pay-as-you-go CloudFront remains an option (no standing cost) for anything
  the Free plan can't do.
- Fit: the cheapest and most flexible "write your own HTTP API" substrate
  (a Lambdalith with a router), but every request runs Lambda: cold starts
  (R: "occasional slow first request after idle is acceptable"), and Lambda
  code owns auth, validation, errors. Maximum control over HTTP caching
  (ETags, `Cache-Control`, 304s) and versioning.

---

## 5. AWS IoT Core MQTT over WebSocket as push

- Browser clients connect via MQTT over WSS with **SigV4** (credentials from
  a Cognito identity pool; max connection ~24 h) or a **custom authoriser**
  (Lambda per connect; 1–2 weeks)
  ([protocols](https://docs.aws.amazon.com/iot/latest/developerguide/protocols.html)).
  Per-user topic isolation needs IoT policies with policy variables, and for
  identity-pool users an `AttachPolicy` per identity (a Lambda on first login)
  — extra moving parts.
- Backend publish without Lambda: IoT Rules / `iot-data:Publish` — e.g.
  EventBridge Pipes can't target IoT directly **(unverified)**; Step
  Functions SDK integration `iotdata:publish` works **(verify)**.
- MQTT persistent sessions / QoS1 offer queued delivery for a reconnecting
  client (limited duration), which is nice but not needed given R5.
- **Sydney price:** $1.20/M messages (5 KB metering), $0.096/M
  connection-minutes, $0.18/M rules triggered + $0.18/M actions; new Direct
  Messages API $2.16/M. Pennies at this scale.
- Fit: workable and cheap, but IoT-specific auth/policy model and SDKs make
  it the odd one out for a web/mobile app. Rank below AppSync Events.

---

## 6. Delta sync ("changes since state") on serverless stores

### Core pattern (DynamoDB)

1. **Per-account modseq.** Every change to any syncable record (thread,
   message summary, label, person, account settings) stamps the record with
   `modseq` = next value of a per-account counter, and keeps a
   `collection` attribute.
2. **Change index.** GSI `PK = accountId#collection`, `SK = modseq`
   (or one GSI on `accountId`, `SK = modseq` for "all collections"). Query
   `modseq > since` with `Limit` → returns changed records (with requested
   fields) + `newState` + `hasMore`. Sparse projections keep it cheap.
3. **Tombstones.** Deletes (incl. permanent delete) leave a minimal tombstone
   (`id`, `collection`, `modseq`, `deleted=true`, no content) with a TTL
   (e.g. 30–90 days). If `since` is older than the oldest retained
   tombstone horizon (stored on the account), respond with a fixed error
   `cannotCalculateChanges` → client re-fetches its window. This satisfies
   "however long it's been away" cheaply.
4. **Partial views.** The client sends its window descriptor (e.g. "inbox,
   newest 500 threads" or "label X from date D") with `since`. Server returns
   (a) changed records that are in or enter the window, (b) ids that left the
   window or were deleted, (c) the window's new lower bound. Records in the
   window but unchanged aren't sent. Widening = ordinary paged query for the
   new range, then continue syncing with the same `state`. This is JMAP
   `Foo/changes` + `Foo/queryChanges` without JMAP framing.
5. **Exactness / ordering hazard.** With a counter bumped in one request and
   the record written in another, a writer that took modseq 10 can commit
   after another commits 11 — a client that synced to 11 would miss 10.
   Options:
   - **Optimistic serialisation per account** (recommended at this scale):
     read counter N, then `TransactWriteItems` { update account counter to N+1
     *condition counter = N*; put/update records with modseq N+1 }. One
     modseq per bulk operation; up to 100 items per transaction. On conflict,
     retry (client or Step Functions/Lambda retry; APPSYNC_JS pipelines can't
     loop-retry). Writes per account are low-rate, so contention is rare —
     except Gmail bulk import, which should use its own path.
   - **Sequencer from DynamoDB Streams**: writers write freely; a Lambda (or
     Pipes) on the stream assigns modseq in stream order per shard. Needs
     Lambda and loses read-your-writes on the modseq.
   - **Stable horizon**: changes queries only return up to `now − ε` worth of
     modseq; simple but probabilistic.
   - Note the per-item-results requirement (R2) vs all-or-nothing
     transactions: validate each item first (pipeline function reads current
     state, partitions items into OK/failed), then transact only the OK set.
6. **Live push = nudge, not data.** DynamoDB Streams → EventBridge Pipes
   (filter on `modseq` changes; $0.40/M) → bus → rule → AppSync GraphQL
   mutation `publishStateChange(accountId, state)` → subscription filtered
   by `accountId` (authorised in the subscription resolver). Client then
   calls `changes(since)`. Keeps payloads tiny, privacy-safe, and makes
   push loss harmless (next nudge or reconnect catches up). The same stream
   can feed AppSync Events via an API destination instead. Lambda count: 0.

### Support by API option

| Option | changes query | push nudge without Lambda |
|---|---|---|
| AppSync GraphQL | JS resolver Query on GSI; pipeline for counter+transact | Yes (EventBridge → mutation → subscription) |
| AppSync Events (+ HTTP API/REST) | needs Lambda (HTTP API) or VTL (REST) | Yes via API destination (API key) |
| HTTP API + Lambda | Lambda | Push via AppSync Events or GraphQL |
| REST API VTL | possible, painful | — |
| Function URL Lambdalith | Lambda | Push via AppSync Events |
| API GW WebSocket | — | No: @connections fan-out needs Lambda |
| IoT Core | — | Mostly (Rules/Step Functions), more setup |

Aurora Serverless v2 / DSQL alternatives: a `BIGSERIAL`/sequence in the same
transaction gives exact ordering trivially (still has the commit-order
caveat unless using a per-account lock row), and AppSync can reach Aurora via
RDS Data API resolvers. Standing cost: Aurora Serverless v2 can scale to 0
ACU (auto-pause) **(verify resume latency vs 1 s startup target)**; DSQL is
pay-per-use **(availability in ap-southeast-2: verify; covered by the
storage research stream)**.

---

## 7. Auth

### Cognito user pools (Sydney)

- **Tiers** ([pricing](https://aws.amazon.com/cognito/pricing/)):
  Lite (passwords, social/SAML/OIDC, TOTP/SMS MFA), **Essentials** (default
  for new pools: passkeys/WebAuthn, email MFA, passwordless OTP, managed
  login visual editor, access-token claim/scope customisation, refresh-token
  rotation), Plus (threat protection, adaptive auth).
- **Free tier: 10,000 MAU/month for Lite and Essentials, perpetual** (not
  12-month); Plus has none. Above: Essentials $0.015/MAU, Lite $0.0055/MAU
  (Sydney). **No per-pool or hourly charge.** SMS via SNS is extra — use
  TOTP/passkeys/email to stay free.
- Invite-only: `AllowAdminCreateUserOnly` + admin-created users (or a
  pre-sign-up trigger allow-list). Account provisioning on first login:
  post-confirmation / pre-token-generation trigger (Lambda), or lazily on the
  first startup call (an APPSYNC_JS conditional PutItem creates the account
  record if missing — no Lambda).
- Passkeys need a relying-party domain (managed login or custom domain)
  **(verify constraints)**.

### Machine auth

- **IAM SigV4** (recommended for ses-mail, background jobs, tests): free,
  no secrets to rotate (roles), works natively with AppSync (`@aws_iam`),
  API Gateway (IAM auth), Lambda URLs (`AWS_IAM`), AppSync Events, IoT.
  Cross-account (ses-mail in another account) via role assumption or
  resource policy.
- **Cognito client credentials (M2M)**: $0.00225 per token issued (Sydney),
  **no free tier**. With 1 h tokens a continuously running process costs
  ~720 tokens ≈ $1.62/month each — small but not zero, and clients must
  cache tokens. Use only for future third-party "scoped tokens" (scripts, AI
  assistants), where scopes map to access-token claims.
- Later "scoped tokens for scripts/AI assistants": Cognito M2M app clients
  with custom scopes, or an AppSync Lambda authoriser for opaque personal
  access tokens stored hashed in DynamoDB.

---

## Comparison summary

| Option | Standing cost | Lambda needed for CRUD | Live push | HTTP caching | Versioning | Sydney $/M req |
|---|---|---|---|---|---|---|
| AppSync GraphQL | None (unless cache) | No | Built in, Lambda-free via EventBridge target | Poor (POST) | Additive; majors = separate APIs | 4.00 |
| AppSync Events | None | n/a (push only) | Core purpose | n/a | Namespaces | 1.00 per op |
| API GW HTTP API | None | Yes (no DynamoDB integration) | Add AppSync Events | Good (GET) | Path | 1.29 |
| API GW REST API | None (unless cache) | No, via VTL (painful) | Add AppSync Events | Good (GET) | Path/stage | 3.50 |
| API GW WebSocket | None | Yes for fan-out | 2 h max conn | n/a | Route | 1.30 msg |
| Function URL + CloudFront | None (Free plan or PAYG) | Yes, everything | Add AppSync Events | Best control | Path/header | ~0.20 + compute |
| IoT Core MQTT/WSS | None | Some (auth setup) | Yes | n/a | Topic | 1.20 msg |
| Cognito Essentials | None, 10k MAU free forever | Optional triggers | — | — | — | — |

All options are in ap-southeast-2 (AppSync, AppSync Events, API Gateway,
Lambda, IoT Core, Cognito confirmed via endpoint list / Sydney price files).

---

## Recommendation: plausible client-layer stacks

**A. AppSync-centric, near-zero Lambda (best fit for "minimise Lambda").**
AppSync GraphQL (Cognito + IAM auth) with APPSYNC_JS resolvers straight to
DynamoDB, EventBridge and Bedrock; pipeline resolvers for modseq-stamped
writes; `changes`/`windowChanges` queries on a modseq GSI; live updates via
DynamoDB Streams → Pipes → EventBridge → AppSync mutation → filtered
subscription (state nudge). Immutable content served by S3 presigned /
CloudFront signed URLs (one small Lambda to mint them). Optional Merged API
per feature. Lambda only for genuinely computational work. Cost ≈ $1–2/month
at use. Risks: APPSYNC_JS limits and testability; GraphQL defeats HTTP
caching for metadata; explicit majors need separate APIs.

**B. HTTP/REST + Lambda request layer, AppSync Events for push.**
API Gateway HTTP API (JWT + IAM auth) or CloudFront → Lambda Function URL
(OAC) in front of a small number of TypeScript/Python Lambdas implementing a
purpose-designed JSON protocol (`GET /v1/startup`, `GET /v1/threads?fields=`,
`POST /v1/threads:bulkUpdate`, `GET /v1/changes?since=&window=`). AppSync
Events channel per account for nudges (onSubscribe handler checks membership
via DynamoDB; backend publishes via EventBridge API destination). Most
conventional, best HTTP caching and explicit `/v1` versioning, easiest to
test-first; costs more Lambda invocations (still < $1/month) and cold starts.

**C. Hybrid: AppSync GraphQL for reads/sync + subscriptions, HTTP endpoints for
special cases.** GraphQL for screen queries, bulk mutations, changes and
subscriptions (as A); a separate HTTP API/Function URL for things GraphQL is
bad at: uploads/downloads (presigned S3), streaming AI summaries (Lambda
response streaming), and cacheable GETs. Keeps A's Lambda-light core while
avoiding forcing everything through GraphQL.

Avoid: API Gateway WebSocket (2 h connections, hand-built fan-out), IoT Core
(auth model mismatch), any hourly cache (AppSync/API Gateway), Cognito Plus,
and Cognito M2M tokens for internal callers (use IAM).

## Sources (fetched 2026-12-21)

- AppSync pricing: <https://aws.amazon.com/appsync/pricing/>
- AppSync endpoints and quotas: <https://docs.aws.amazon.com/general/latest/gr/appsync.html>
- AppSync JS resolver reference: <https://docs.aws.amazon.com/appsync/latest/devguide/resolver-reference-js-version.html>
- AppSync Events overview: <https://docs.aws.amazon.com/appsync/latest/eventapi/event-api-welcome.html>
- AppSync Events data sources: <https://docs.aws.amazon.com/appsync/latest/eventapi/data-sources-chapter.html>
- AppSync Events data source integrations (2025-04-24): <https://aws.amazon.com/about-aws/whats-new/2025/04/aws-appsync-events-data-source-integrations-channel-namespaces>
- EventBridge AppSync target: <https://docs.aws.amazon.com/eventbridge/latest/userguide/target-appsync.html>
- API Gateway pricing: <https://aws.amazon.com/api-gateway/pricing/>
- HTTP API integration subtypes: <https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-develop-integrations-aws-services-reference.html>
- REST API response streaming (2025-11-19): <https://aws.amazon.com/about-aws/whats-new/2025/11/api-gateway-response-streaming-rest-apis>
- WebSocket API overview: <https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-websocket-api-overview.html>
- Lambda response streaming: <https://docs.aws.amazon.com/lambda/latest/dg/configuration-response-streaming.html>
- CloudFront flat-rate plans: <https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/flat-rate-pricing-plan.html>
- IoT Core protocols: <https://docs.aws.amazon.com/iot/latest/developerguide/protocols.html>
- Cognito pricing: <https://aws.amazon.com/cognito/pricing/>
- AWS Price List API, ap-southeast-2 offer files for AmazonApiGateway, AWSAppSync, AmazonCognito, AWSIoT, AmazonCloudFront, AWSLambda, AWSEvents, AmazonDynamoDB
