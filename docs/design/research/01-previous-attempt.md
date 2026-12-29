# Research 01: Previous attempt (jmap-*) and ses-mail

Sources (read-only): `/Users/jarrod/git/jmap-service-core`, `/Users/jarrod/git/jmap-service-email`,
`/Users/jarrod/git/jmap-service-libs`, `/Users/jarrod/git/jmap-demo-webmail`, `/Users/jarrod/git/ses-mail`.
Last commits: core 2026-03-01, email 2026-03-11, libs 2026-03-08, webmail 2026-01-28, ses-mail 2026-02-04.

Note: `jmap-service-core/README.md`, `DESIGN.md` and `docs/TODO.md` are stale (they still say
"Phase 1 / hello-world"). `CLAUDE.md` files, terraform and code are the truth.

## 1. Previous attempt's AWS architecture

Repos:

- **jmap-service-core** (Go): JMAP protocol, session, dispatcher, blobs, accounts, plugin registry.
- **jmap-service-email** (Go): plugin providing Email/Mailbox/Thread methods, search indexing, summaries.
- **jmap-service-libs** (Go module, CI-tagged): tracing, logging, awsinit, jmaperror, dbclient,
  plugincontract, textproc (streaming text pipeline).
- **jmap-demo-webmail** (JS): fork of Fastmail's JMAP demo client (Overture + JMAP-JS), patched for
  bearer auth and polling.

| Concern | Service / approach | Evidence |
|---|---|---|
| API layer | API Gateway **REST API** (v1), regional, OpenAPI body, Cognito authorizer for users + AWS_IAM (SigV4) for machines; duplicate route sets (`/jmap` vs `/jmap-iam/{accountId}`, `/upload` vs `/upload-iam`, etc). Custom domain via ACM. X-Ray on stage. | `jmap-service-core/CLAUDE.md`, `terraform/modules/jmap-service/apigateway.tf`, `openapi.yaml` |
| Dispatch | One `jmap-api` Lambda parses the JMAP request, builds a dependency graph of method calls (result references), and **synchronously Lambda-invokes a per-method plugin Lambda** (parallel where independent). Plugin registry stored as DynamoDB items `PLUGIN#/PLUGIN#<id>` mapping method -> Lambda ARN. | `internal/plugin/invoker.go`, `internal/dispatcher/{dispatcher,graph}.go`, commit `c6dcf0e` |
| Compute | Go on `provided.al2023`, ARM64, 256 MB default. **Core 11 Lambdas** (get-jmap-session, jmap-api, blob-upload, blob-download, blob-delete, blob-cleanup, blob-confirm, blob-alloc-cleanup, account-init, key-age-check, core-echo). **Email 16 Lambdas** (one per JMAP method: email-get/query/set/import/changes, mailbox-get/set/changes, thread-get/changes, searchsnippet-get, plus email-index, email-cleanup, blob-delete, account-init, mailbox-cleanup). Plus ses-mail's `jmap_deliverer` (Python). ~28 Lambdas total, every one with the ADOT collector layer. | `cmd/*`, `terraform/modules/*/lambda*.tf`, `collector.yaml` |
| Storage | DynamoDB on-demand, PITR, single-table **per repo** (core table: accounts, plugins, blob metadata; email table: emails, mailboxes, threads, state, change log, address tokens). Email table PK = `ACCOUNT#{id}` for everything, with 3 **LSIs** (`RCVD#..`, `MSGID#..`, `THREAD#..#RCVD#..`). Streams NEW_AND_OLD_IMAGES. | `jmap-service-email/terraform/modules/jmap-service-email/dynamodb.tf`, `internal/dynamo/keys.go`, `internal/email/keys.go` |
| Files/blobs | S3 blobs bucket (versioning *suspended* for the PUT-upload extension; lifecycle deletes pending blobs after 7 days). Upload: API GW POST (small) or custom `Blob/allocate` -> presigned S3 PUT (incl. multipart) -> S3 event -> `blob-confirm`. Download: Lambda returns 302 to **CloudFront signed URL** (OAC, key group; 300 s expiry; daily key-age-check Lambda + alarm at 180 days; 3-phase zero-downtime rotation runbook). Delete: mark `deletedAt` -> DynamoDB Stream -> `blob-cleanup`. Email/import splits MIME parts into separate blobs. | `core/terraform/.../s3.tf`, `cloudfront.tf`, `docs/operations/key-rotation.md`, `docs/extensions/upload-put.xml` (author's own Internet-Draft "JMAP Direct Upload") |
| Search | **Semantic only**: Bedrock Titan Embeddings v2 (1024-d) -> **S3 Vectors**, one index per account (`acct-{id}`), ~4K-char chunks via libs `textproc/chain`, metadata (mailboxIds, keywords, from, to, subject, receivedAt) for filtering. Address filters (from/to/cc/bcc) via DynamoDB `TOK#` prefix entries. Other filters/sorts return `unsupportedFilter/Sort`. In `cmd/email-query/main.go` the vectorSearcher is still wired as `nil` ("until S3 Vectors + Bedrock infrastructure is deployed"). | `jmap-service-email/docs/plans/search-indexing-design.md`, `internal/search/vector.go`, `cmd/email-query/main.go:483` |
| AI | Bedrock Claude Haiku 4.5 via an **application inference profile** (cost tagging) for a ≤256-char **per-email** summary (not per-thread), generated in `email-index`, optionally overwrites `preview`. Log-metric alarm on summary failures. | `internal/summary/client.go`, `terraform/.../iam.tf:208` |
| Auth | Cognito User Pool (hosted domain, test user created by terraform), JWT `sub` = accountId. Post-Authentication trigger -> `account-init` -> publishes `account.created` to plugin SQS queues. Machines: IAM SigV4, with per-plugin `clientPrincipals` allow-list in the registry item. | `core/cmd/account-init`, `jmap-service-libs/docs/plugin-interface.md` |
| Push/live | **Never implemented.** Session `eventSourceUrl` deliberately renamed to look unimplemented (commit `ac77351`) then removed (`e12c849`). Webmail patched to poll when no eventSourceUrl (branch `poll`, `cf40812`). | git logs |
| Background jobs | SQS + DLQ (maxReceive 3, 14-day DLQ, alarm on depth) for blob-delete, search-index, mailbox-cleanup, account-events; DynamoDB Streams for email-cleanup (soft delete -> hard delete) and blob-cleanup. EventBridge scheduled rule for key-age-check. | `jmap-service-email/terraform/.../sqs.tf`, README |
| Config discovery | Core publishes SSM params `/jmap-service-core/{env}/...` (API URL, table name/ARN); plugins and ses-mail read them in terraform. Plugins register by writing a DynamoDB item into core's table (the one sanctioned cross-repo write). | `ssm_parameters.tf`, `ssm_discovery.tf`, `registration.tf` |
| Observability | slog JSON, OTel -> ADOT Lambda layer -> X-Ray, CloudWatch dashboards, 19+ alarms, log anomaly detectors (10), resource groups. | `core/terraform/.../cloudwatch_*.tf` |
| IaC / tooling | Terraform, Makefile (`make plan/apply ENV=test`), S3 state bucket auto-created by script, `AWS_PROFILE=ses-mail`, test & prod envs (`terraform/environments/{_shared,test,prod}`). GitHub Actions CI only in email + libs (fmt, mod, test, lint, vulncheck, license, apidiff, auto-tag, Dependabot auto-merge). | Makefiles, `.github/workflows` |
| Tests | Go TDD with dependency inversion; Python e2e against deployed env using independent `jmapc` client (`make jmap-client-test`); `make reset` with `--dry-run`; `make get-token`. | `core/CLAUDE.md` |

Rough diagram:

```text
                       ┌──────────── Cognito (JWT) ─────────────┐
 Browser (demo webmail)│                                        │ PostAuth trigger
   │  poll (no push)   ▼                                        ▼
   └──> API Gateway REST ──> get-jmap-session λ           account-init λ ──> SQS (per plugin) ──> email account-init λ
           │  /jmap, /jmap-iam/{acct}                                                         (default mailboxes)
           ├──> jmap-api λ (dispatcher, graph, parallel) ──Lambda Invoke──> email-get / email-query / email-set /
           │        │                                                       email-import / *-changes / mailbox-* /
           │        └── plugin registry (core DDB)                          thread-* λ  ──> email DDB (1 PK/account, 3 LSIs)
           ├──> blob-upload / blob-download / blob-delete λ                     │   ▲
           │        │            │ 302                                          │   └─ calls back into core via API GW (SigV4)
           │        ▼            ▼                                              │      for blob read/write
           │     S3 blobs ◄── CloudFront (signed URLs)                          ├─> SQS search-index ─> email-index λ ─> Bedrock Titan ─> S3 Vectors
           │        │ S3 event -> blob-confirm λ                                │                              └─> Bedrock Haiku (summary) -> DDB
           │        └ DDB stream -> blob-cleanup λ                              ├─> SQS blob-delete ─> blob-delete λ ─> core API
           │                                                                    └─> DDB stream ─> email-cleanup λ
 ses-mail: SES→S3→SNS→SQS→Pipes(router λ)→EventBridge bus→SQS→jmap_deliverer λ ──SigV4──> /jmap-iam/{acct}
                                                                 (Blob/allocate → presigned PUT → Email/import)
```

## 2. What worked and what hurt

### Worked well (evidence of maturity)

- **Change tracking design** (`jmap-service-email/internal/state/`): per account per type a counter item
  `ACCOUNT#{id} / STATE#{Email|Mailbox|Thread}` and change-log items
  `ACCOUNT#{id} / CHANGE#{type}#{0000000042}` (objectId, created/updated/destroyed, TTL). Writes go in
  the **same TransactWriteItems** as the data change (`BuildStateChangeItems`, Email/import bundles email +
  thread + mailbox counters + state into one transaction, commit `1aea740` "atomic"). `/changes` queries the
  change log by SK range after `sinceState`; a gap (older than TTL) returns `cannotCalculateChanges` so the client
  reloads. Default change retention **7 days** (`DefaultRetentionDays`). Simple, cheap, correct.
- **Streaming, low-memory MIME handling**: Email/import streams the blob, parses MIME, re-encodes parts as
  separate blobs via multipart presigned PUTs (`2ec430c`, `39602cf`); charset decoding with Latin-1 fallback and
  `isEncodingProblem`; truncation flag (`isTruncated`); preview by characters.
- **Async deletion pattern**: soft delete (`deletedAt`) -> stream/SQS -> real cleanup; DLQs + alarms + runbook.
- **Blob delivery**: presigned S3 PUT for large uploads, CloudFront signed URLs for downloads, key rotation
  runbook + key-age alarm. Upload quota, pending-blob expiry.
- **Machine path via SigV4 on API Gateway** with explicit principal allow-list.
- **Event subscription** (`account.created` -> plugin queues) for feature isolation.
- **Shared libs module** with CI and auto-tagging reduced boilerplate (`awsinit` 15 lines -> 3).
- Dev conveniences: `make reset` (dry-run), `make get-token`, terraform-created test user, jmapc e2e tests.
- Cost-tagged Bedrock inference profile; summary failure alarm.

### Pain points / problems (evidence)

- **Lambda sprawl and call depth**: ~28 Lambdas, one per JMAP method. A client call goes APIGW -> jmap-api λ ->
  Lambda Invoke -> method λ -> (for blob content) back through APIGW -> core blob λ -> S3. Every hop can cold
  start, and every function carries the ADOT collector layer (known to add cold-start time). Mitigations had to
  be added: `Warm DDB connections for speed` (`e799afa`: dummy GetItem at init), `Parrelellise thread ddb`
  (`3ec3df3`), parallel plugin dispatch (`c6dcf0e`), a `ColdStart` span in libs. No measured numbers were found
  in the repos.
- **JMAP envelope overhead**: result references, dispatcher graph, `nil` reference handling (`593f872`,
  `ef23dc5`), per-call error tuples — complexity that CONCEPT.md now explicitly drops.
- **Custom extensions needed anyway**: own Internet-Draft for direct upload (`upload-put.xml`), `Blob/allocate`;
  demo webmail had to drop extensions (`bcc853c`) and be patched for bearer auth and polling.
- **Push never delivered**; client fell back to polling.
- **Idempotency gap**: design docs require Message-ID dedup, but `cmd/email-import/main.go` generates a fresh
  UUID per import and has **no dedup check** (no "duplicate"/"dedup" code in import or repository). ses-mail's
  deliverer retries up to 3 times and allocates a new blob each attempt, so a timeout-after-commit would create
  a duplicate email and an orphan blob. Core did add handling for a DDB conflict on Blob/allocate (`b964e0c`).
- **Threading incomplete**: only first `In-Reply-To`; no References, subject fallback, or out-of-order merge
  (README TODOs). Thread counts on mailboxes stubbed.
- **Hot partition / size risk in the data model**: every item for an account (emails, membership, state
  counters, change log, tokens) shares PK `ACCOUNT#{id}` and the table has **LSIs**, which impose a **10 GB
  item-collection limit per partition key** and prevent the partition from splitting. With ~500k messages
  carrying bodyStructure/headers per item this is a real ceiling. All writes for an account also serialise on
  the single `STATE#Email` counter (read-then-transact; conflicts retried).
- **Search was half-built**: semantic-only via S3 Vectors; no keyword/full-text index, no highlighting; vector
  search not wired into Email/query in main; S3 Vectors query latency 100–800 ms noted; limit of 10k
  indexes/bucket noted. No OpenSearch was ever used (so no OpenSearch standing cost).
- **Summaries per email**, not per thread as CONCEPT.md wants.
- **Cross-repo coupling**: plugins discover core via SSM and write registration rows into core's table;
  ses-mail registers itself as a "plugin" in the JMAP table and must know JMAP account IDs and mailbox IDs in
  its routing rules (CONCEPT.md explicitly wants this reversed).
- **Docs drift**: core README/DESIGN/TODO stale; CI only on two of four repos.
- S3 versioning had to be *suspended* on the blob bucket for the PUT extension ("version multiplication
  attacks"), which conflicts with the new requirement to protect raw messages against accidental deletion.

### Standing cost notes

- No VPC, no NAT, no OpenSearch, no EC2/ECS anywhere: standing cost is near zero by construction.
- Fixed-ish costs that do exist: CloudWatch dashboards (~$3/month each; ses-mail ARCHITECTURE.md says its
  ~$3/month total is "primarily dashboard cost"), 19+ alarms (~$0.10 each), 10 log anomaly detectors, Secrets
  Manager secret (CloudFront key, $0.40/month), KMS keys in ses-mail ($1/month each), Cognito (free tier),
  CloudWatch Logs ingestion from ADOT/X-Ray.
- No bills or measured costs were found. Embedding cost noted as ~$0.00002/1K tokens (Titan v2).

## 3. ses-mail handover interface (as it is today)

Pipeline (`ses-mail/docs/ARCHITECTURE.md`, `terraform/modules/ses-mail/*.tf`):
SES receipt rule (spam/virus/SPF/DKIM/DMARC) -> **raw MIME written to S3**
`ses-mail-storage-{account-id}-{env}/emails/{sesMessageId}` (lifecycle `email_retention_days`, default **90
days**; noncurrent versions 30 days; objects tagged with routing result) -> SNS -> SQS -> **EventBridge Pipes**
with router enrichment Lambda (DynamoDB rules: exact -> normalised -> wildcard domain -> global) ->
**custom EventBridge bus** `ses-mail-email-routing-{env}` -> per-action rules -> handler SQS queues -> Lambdas.

JMAP delivery (`terraform/modules/ses-mail/jmap.tf`, `lambda/jmap_deliverer.py`, commit `c7d732b`):

- Conditional on `var.jmap_deployment` (`prod|test|null`); discovers JMAP API URL from SSM
  `/jmap-service-core/{env}/api-gateway-invoke-url`.
- EventBridge rule on bus: `source=ses.email.router`, `detail-type="Email Routing Decision"`,
  `detail.actions.deliver-to-jmap.count > 0` -> SQS `ses-mail-jmap-deliverer-{env}` (retention 4 days,
  visibility 60 s, **maxReceiveCount 3 -> DLQ** `ses-mail-jmap-deliverer-dlq-{env}`; EventBridge target retry 2,
  max age 1 h, same DLQ).
- `jmap_deliverer` Lambda (Python 3.12, 128 MB, 60 s, batch size 1, max concurrency 10,
  ReportBatchItemFailures). For each target: GET raw object from S3, SigV4 `POST {api}/jmap-iam/{accountId}`
  `Blob/allocate` (custom `https://jmap.rrod.net/extensions/upload-put`), stream PUT to presigned URL, then
  `Email/import` with `mailboxIds` and `receivedAt = now()` (not the SES timestamp). Publishes
  `SESMail/{env}` metrics `JmapDeliverSuccess/Failure`.
- Event `detail` payload shape (from `lambda/sample-router-output.json` and `router_enrichment.py:455-490`):

```json
{
  "originalMessageId": "<SES message id = S3 key suffix>",
  "ses": { "notificationType": "Received",
           "mail": { "timestamp", "source", "messageId", "destination": [...],
                     "headers": [{"name","value"}...], "commonHeaders": {...} },
           "receipt": { "recipients", "spamVerdict", "virusVerdict", "spfVerdict",
                        "dkimVerdict", "dmarcVerdict",
                        "action": {"type":"S3","bucketName","objectKey"} } },
  "actions": {
    "deliver-to-jmap": { "count": 1, "targets": [
        { "target": "recipient@domain", "destination": "<JMAP accountId>",
          "mailboxIds": ["inbox"], "metadata": {...} } ] },
    "forward-to-gmail": {...}, "bounce": {...}, "store": {...}
  }
}
```

- Routing rules live in ses-mail DynamoDB `ses-mail-email-routing-{env}`:
  `PK=ROUTE#<addr>`, `SK=RULE#v1`, `actions: [{type, target, mailboxIds?}]` — multi-action supported, so
  "forward-to-gmail AND deliver-to-jmap" (needed for side-by-side running) already works (`09c6210`).
- ses-mail registers a row in the JMAP core table (`clientPrincipals` = deliverer role) to be allowed to call.

What the new design changes (per CONCEPT.md): ses-mail should hand over recipient address, not account ID or
mailbox. The cheapest evolution is to keep the EventBridge-rule -> SQS pattern but have the rule target a queue
**owned by jmail** (or an EventBridge bus/API destination owned by jmail), with the payload carrying
bucket/key (or a copy), recipient(s), SES verdicts and headers. Because the source S3 object expires (90 days),
jmail must copy raw MIME into its own immutable store on intake. Retry/DLQ semantics today: 3 receives then DLQ
on ses-mail's side; 4-day retention covers jmail outages up to 4 days.

Outbound (today): no programmatic "send on behalf of" API. ses-mail has (a) **SES SMTP credentials** created by
`smtp_credential_manager` (DynamoDB stream on routing table -> IAM user -> SMTP password, KMS-encrypted) for
Gmail "send as"; (b) an SES configuration set with event destinations -> SNS (`sns-outbound.tf`) ->
`outbound_metrics_publisher` Lambda for delivery/bounce/complaint metrics; (c) `bouncer` and `canary_sender`
use `ses:SendRawEmail`. Outbound for jmail is to be designed; the likely shape is jmail calling SES
`SendRawEmail` (or handing a raw MIME + envelope to ses-mail via queue) and consuming the configuration-set
events.

Canary: Step Functions + `canary_sender` hourly, tracks in DynamoDB; extension to confirm arrival in jmail is
a CONCEPT.md requirement (`canary` branch exists).

IaC/conventions: Terraform with Makefile (`plan`, `show-plan`, `apply`, `validate`, `outputs`, `clean`,
`clean-all`, `layers`, `package`), `ENV=test|prod`, `AWS_PROFILE=ses-mail`, S3 state bucket
`terraform-state-{account-id}` auto-created, `terraform/environments/{_shared,test,prod}`,
`join_existing_deployment` lets test share prod's SES ruleset in the same account (deploy prod first),
`aws_iam_policy_document` not `jsonencode`, naming `ses-mail-<thing>-${env}`, Python 3.12 Lambdas at 128 MB
with shared layers, Powertools logger, X-Ray, Step Functions in YAML, SSM runbooks, AppRegistry. No GitHub
Actions CI in ses-mail.

## 4. Reusable components worth carrying forward

- **State/change-log pattern** (counter + zero-padded change items, written in the same transaction, TTL,
  `cannotCalculateChanges` on gap). Re-key to avoid one hot partition per account.
- **jmap-service-libs**: `textproc` (utf8clean, htmlstrip, splitter/chunker/combiner, streaming chain) is
  protocol-independent and directly useful for search/summary input; `logging`, `tracing`, `awsinit`,
  `dbclient` reusable if staying on Go. `jmaperror`/`plugincontract` are JMAP-specific (drop or rework).
- **Email parsing code** in `jmap-service-email/internal/{email,charset,headers,snippet}` (streaming MIME
  parser, charset fallback, header forms, preview by characters, body truncation).
- **Blob subsystem ideas**: presigned PUT (incl. multipart), CloudFront signed URL downloads, key-age alarm +
  rotation runbook, pending-blob lifecycle expiry, soft-delete -> async cleanup.
- **Embedding + S3 Vectors client** (`internal/embeddings`, `internal/vectorstore`) and Bedrock summary client
  with application inference profile.
- **Makefile + Terraform layout** (`_shared` + per-env dirs, state bucket script, SSM parameter discovery,
  `make reset --dry-run`, `make get-token`, terraform-managed test user), GitHub Actions CI from email/libs
  (fmt, lint, vulncheck, license check, Dependabot automerge).
- **Demo webmail client** ideas (optimistic UI, undo/redo, virtualised list) are from Fastmail's Overture/JMAP-JS
  and are JMAP-bound; ideas carry forward, the code probably does not.
- **ses-mail integration hooks**: the `deliver-to-jmap` action type, EventBridge bus rule -> SQS pattern,
  multi-action rules, canary.

## Architecture-relevant takeaways

1. Avoid per-method Lambdas and Lambda-to-Lambda/API-GW-hairpin calls; they drove cold-start and latency
   mitigations. A few coarse Lambdas (or direct service integrations: API GW/AppSync -> DynamoDB, EventBridge
   Pipes, Step Functions) fit the "limit Lambda" instruction.
2. Avoid a single partition key per account with LSIs (10 GB cap, hot counter) for 500k messages / account.
3. Push needs a real design (API GW WebSocket, AppSync subscriptions/Events, or IoT Core) — it was never built.
4. Search needs both keyword and semantic; the S3 Vectors + Titan approach is near-zero standing cost but
   semantic-only and 100–800 ms per query; keyword search was never solved serverlessly.
5. Intake idempotency must be real (Message-ID / SES message ID key with conditional write), since ses-mail
   retries 3x and copies.
6. ses-mail -> jmail contract should be an SQS queue (or EventBridge target) owned by jmail, with recipient
   address + S3 location; jmail copies raw MIME into its own versioned/object-locked store.
