# Review of candidates A–D

> **Superseded on search and on the summary model (2026-12-25).** The search spike
> has run, S3 Vectors was kept, and E is no longer the fallback. How search
> works now is in [SEARCH-DESIGN.md](../../SEARCH-DESIGN.md) and
> [what that means for each candidate](../../ARCHITECTURE-CANDIDATES.md#what-the-search-result-means-for-each-candidate).
> Haiku 5.5 isn't available to this account, so its costs here are too low: see
> [the new figures](../03-search-ai.md#7f-re-costed-for-haiku-45-2026-12-25).
> The list of spikes has changed too: see
> [where they stand](../../ARCHITECTURE-CANDIDATES.md#spikes-and-checks-for-the-build).
> The rest is kept as written on 2026-12-21.

Reviewer: critical architecture review, 2026-12-21. Inputs: `CONCEPT.md`,
research notes 00–04, and the candidates A–D. Web checks are cited inline with
the date they were made. Prices are for Sydney and come from the research notes'
price files unless stated otherwise.

## 0. Headline findings

1. **Two candidates have a real delta-sync correctness bug as written.** A
   (GSI3 "change index") and D ("sync GSI") read catch-up data from a
   **global secondary index, which is eventually consistent**. A client can
   see modseq/seq N+1 before N has reached the index, set `newState = N+1`,
   and never see N. That is the exact hazard the serialised counter was meant
   to remove. AWS docs: GSIs "are updated asynchronously, using an eventually
   consistent model ... your applications need to anticipate ... results that
   are not up to date", and GSIs support only eventually consistent reads
   ([DynamoDB GSI guide](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/GSI.html),
   checked 2026-12-21). **Fix:** read catch-up from a **base-table** item
   collection with `ConsistentRead=true`. That means B's `CHG` partition for
   A, and the `events` partition itself for D. C (one SQL snapshot) and B
   (base-table `CHG`) are correct, but B must state `ConsistentRead`.
2. **The per-account write hotspot is fine for live traffic and needs an
   "import mode" for the Gmail backfill.** See §1.1 for the numbers.
   Serialising every write for an account on one item or row gives about
   20–50 commits/s (DynamoDB) or about 10–30 (DSQL). That's ample against
   about 0.004 messages/s on average and bursts of 50. The backfill can't go
   one message per transaction through the counter. **D's "no counter item
   to contend on" is a relabelling:** the log tail is the same serialisation
   point. D can't fully take the import-mode escape hatch either, because
   its log is the source of truth.
3. **"Write imported history straight to GIR to avoid the ~$140 transition
   fee" (A, B, C, D) is wrong.** In Sydney a direct PUT to Glacier Instant
   Retrieval costs **$0.02 per 1,000 requests, the same as a lifecycle
   transition** (S3 price file, `APS2-Requests-GIR-Tier1` vs
   `APS2-Requests-Tier4`). GIR also bills at least 128 KB per object, and
   most email objects are smaller than that. **Correct policy:** keep objects
   under 128 KB in Standard, or in Intelligent-Tiering (which doesn't monitor
   or tier small objects). Put only large objects in GIR. Import PUT costs
   per account are about $8 (Standard) to about $30 (GIR, 1.5M objects), not
   $4–8.
4. **Hard delete has residue in more places than any candidate lists.**
   Covered: PITR. Missed by most:
   - ses-mail's own bucket still holds the raw MIME.
   - DLQs keep payloads, including headers, for up to 14 days.
   - DynamoDB Streams records live for 24 h.
   - CloudFront edge caches.
   - **Cross-Region replicas.** S3 does **not** replicate deletes of a
     specific version: "it doesn't delete the same object version from the
     destination buckets"
     ([S3 replication docs](https://docs.aws.amazon.com/AmazonS3/latest/userguide/replication-what-is-isnot-replicated.html),
     checked 2026-12-21).

   §3 sets one policy for all candidates.
5. **D's crypto-shredding is correct in principle but sets a durability trap.**
   Setting `keys` PITR to 7 days makes the shred horizon 7 days. It also makes
   the most critical table recoverable for only 7 days. Corruption of `keys`
   noticed on day 8 loses every encrypted payload that can't be rebuilt from
   raw MIME: user actions, people PII and summaries. And any further backup of
   `keys` pushes the shred horizon out again.
6. **All four bet equally on S3 Vectors full-text (five weeks old).** A is
   the most exposed: its fallback (Tantivy or SQLite FTS on S3) needs a
   Lambda on the search path, which undoes A's main argument, and its
   highlighting runs in APPSYNC_JS. B and C can swap search at query time in
   ordinary code. D can rebuild a new search projection from the log, but
   still needs the same Lambda.
7. **Verified claims.**
   - AppSync HTTP data sources can SigV4-sign calls to an arbitrary AWS
     service (`authorizationConfig.awsIamConfig.signingServiceName`). A's
     AppSync → S3 Vectors path is plausible but unproven: it still needs a
     spike for the float32 JSON body and the `.api.aws` endpoint
     ([AppSync HTTP resolvers](https://docs.aws.amazon.com/appsync/latest/devguide/tutorial-http-resolvers-js.html),
     checked 2026-12-21).
   - EventBridge rules can target an AppSync **GraphQL** mutation, with
     **IAM auth only**, on public APIs. A's and D's Lambda-free push works
     ([EventBridge AppSync targets](https://docs.aws.amazon.com/eventbridge/latest/userguide/target-appsync.html),
     checked 2026-12-21).
   - That target doesn't cover AppSync **Events** APIs, so B's and C's
     choice to publish from the committing Lambda is the right one for
     Events.
   - The 10 GB item-collection cap "does not apply to item collections in
     tables without local secondary indexes" (DynamoDB LSI guide, checked
     2026-12-21). D's "one partition per account, no LSIs" doesn't hit the
     size cap. It does keep the other half of the old lesson, a single hot
     write tail (§1.1).

## 1. Fact and logic check

### 1.1 Per-account serialisation point: throughput and the Gmail import

**DynamoDB facts used.** A partition is capped at about 1,000 WCU/s and
3,000 RCU/s. Transactions are limited to 100 items or 4 MB and cost twice the
WRU. Concurrent transactions on the same item fail with
`TransactionConflict`. Adaptive "split for heat" can't help a **monotonic**
sort key (always writing the tail), so a log or change partition keyed by an
increasing number keeps the per-partition ceiling.

**Live traffic.** 3k messages/day across 10 accounts is about 300 per account
per day. A 50-message burst (an RSS poll or mailing list) serialises in
1–5 s. **This is fine for every candidate.** One easy improvement for all:
make the intake queue **SQS FIFO with `MessageGroupId = accountId`**, or give
the Pipe/ESM a per-account concurrency of 1. Intake then never conflicts with
itself, and the only contention left is intake against user mutations.

**Effective commit rate per account (one writer, read-then-transact cycle):**

| Candidate | Cycle | Commits/s per account | Note |
|---|---|---|---|
| A | Lambda reads N → returns to SFN → SFN `TransactWriteItems` | **~5–15** | The longest window between reading N and committing, so the most conflicts under concurrency. Retries go back through the Lambda step. |
| B | GetItem N → TransactWrite in the same Lambda | ~20–50 | The claim of "hundreds of conditional writes a second" is the raw item ceiling, not a read-modify-write cycle. |
| C | DSQL transaction of about 10–20 statements; OCC on the `account_state` row | ~10–30 | Longer import transactions lose OCC races to short live ones. They're retried, which wastes work but is harmless. |
| D | ConsistentRead head query → TransactWrite with `attribute_not_exists(seq)` | ~20–50, **and** ≤1,000 WCU/s on the tail | The same serialisation as a counter. The log tail is the hotspot. |

**Gmail import, 500k messages per account, one message per commit:** about
3–28 h serialised, and it competes with live mail the whole time. **Every
candidate needs a batched import path:**

- **A, B (DynamoDB, state-based):** import mode.
  1. Write imported records with `BatchWriteItem` (half the WRU of
     transactions, about $4.50 instead of $9 per account), **not stamped
     into the change log**.
  2. Make threading idempotent per batch.
  3. Bump the counter once at the end and set a "reset horizon", so clients
     reload their windows once.

  A already describes this. B's "one modseq per batch" is ambiguous. If the
  counter is bumped *before* the batch's items land, a client syncing in
  between records state N+1 without them and misses them for good. B must
  choose one of two orders: (a) items first, then one transaction with the
  counter and a `CHG` item, or (b) A's invisible-import plus reset horizon.

  Throughput is then limited by the label GSI tail. Date-ordered import into
  `A#acct#L#archive` hits about 1,000 WCU/s, about 1,000 threads/s. Allow
  **about 15–60 min per account**. Lambda and threading work dominate.
- **C:** about 50 messages per transaction (about 600 rows, under 3,000 rows
  and 10 MiB), one modseq per transaction, one writer per account. That's
  about 2–5 transactions/s, so **about 35–90 min**. C's design is fine. It
  should state "one import writer per account".
- **D:** the import must go through the log.
  - D's "batched about 20 messages per transaction" **doesn't fit**. Each
    message writes the event plus about 6–8 inline view items (thread,
    message, label, `MSGID`, `ADDR`, dedupe), so the 100-item limit allows
    **about 10 messages per transaction**.
  - Tail ceiling: about 1.5 KB × 2 (transactional) per event, at 1,000
    WCU/s, is about 250–300 events/s. Realistically **1–3 h per account**.
  - **Mitigation:** pack a batch of events into one log item, a
    "commit/batch event" covering a seq range (up to 400 KB). Write import
    views non-transactionally and rebuild them from the log. Optionally
    suppress sync-index stamps for imported history, as D's own spike 5
    suggests.

### 1.2 Delta sync (see headline 1)

- **A:** `changes` queries GSI3 (`modseqPK = A#acct`, SK `modseq`), an
  eventually consistent index.
  - *Fix:* add a base-table change item per commit (`A#acct#CHG / modseq`)
    holding the list of changed IDs and kinds. Query it with
    `ConsistentRead`, then BatchGet the records with `ConsistentRead`.
  - APPSYNC_JS can do both, because DynamoDB data sources support consistent
    reads.
  - One item per commit also keeps a bulk mutation to one extra
    transaction item.
- **B:** correct design. It needs two fixes:
  - State `ConsistentRead=true`.
  - Write **one `CHG` item per commit with an ID list**, not one per
    record. Otherwise "one modseq covers a whole bulk chunk of up to roughly
    90 data items" doesn't fit in 100 transaction items alongside the CHG
    entries and the counter.
- **C:** correct. Same-snapshot read of `change_log` plus `account_state`.
  The best of the four.
- **D:** `changes` queries the sync GSI on `views`, which is eventually
  consistent, and `lastSeq` overwrites, so gaps can't even be detected.
  - *Fix:* query the **`events` partition** (`seq > since`,
    `ConsistentRead`, plaintext envelope only) to get the affected aggregate
    IDs, then BatchGet the views consistently.
  - This is also more "event-sourced". The sync GSI can stay for window
    *widening* only.

### 1.3 Candidate A specifics

- **AppSync → S3 Vectors** through an HTTP data source with IAM signing is
  supported in general (verified). Bedrock `InvokeModel` from AppSync is a
  supported data source. It's plausible, but a spike is still needed for the
  JSON shape, latency and error mapping.
- **EventBridge → AppSync mutation** (`publishStateChange`, None data source,
  `@aws_iam`) is supported as claimed (verified). The API must have IAM as
  an auth mode, and A already has it.
- **Commit window:** the Lambda builds `TransactItems` and SFN commits them,
  so the read→commit window is the widest of the four (§1.1). Also check the
  256 KB state limit for large thread rewrites.
- **Bulk sizing:** "about 45 threads per mutation" ignores the label counter
  items (`LBL#…` threadCount/unreadCount) and the remove-plus-add of `L#`
  index items. That's about 3 items per thread plus the shared counters,
  so **about 30 threads**.
- **Missing Lambda:** the import path needs mbox splitting or offset
  indexing (Distributed Map can't split an mbox). Add `import-split`, or fold
  it into `normalise-email`.
- **Signed-cookie window after delete** ("small window"): either check
  `deletedAt` on a Lambda path, as B does, or invalidate CloudFront paths
  and keep cookie lifetimes short (for example 15 min).
- **Fallback search (E)** behind "the same GraphQL field" means a Lambda
  resolver on the search path. Say so: it moves A toward B.
- **Merged API plus subscriptions plus EventBridge target:** not verified.
  Keep it on the spike list. A single API is the safe default.

### 1.4 Candidate B specifics

- "**A single item handles hundreds of conditional writes a second**": true
  for raw writes, misleading for read-modify-write transactions. The figure
  is about 20–50 a second per account (§1.1).
- **Bulk import "one modseq per batch"** ordering is ambiguous (§1.1).
- **Download check:** "Downloads are blocked as soon as a `deletedAt` is set,
  because signed-cookie access is checked against the blob's metadata on the
  `302` path". That contradicts "or the client uses the startup-issued
  signed cookie directly". A cookie holder skips the check. The truth is
  cookie lifetime plus CloudFront invalidation.
- **EventBridge API destination needs an AppSync API key:** correct for
  AppSync **Events**. The native EventBridge AppSync target is GraphQL-only
  (verified). Keep the decision and fix the reasoning.
- **Cost:** the CloudFront Free plan removes Route 53 ($0.50) and bundles
  WAF. That's fine, but say the fallback is pay-as-you-go at about $0 plus
  $0.50 for Route 53.
- **Thread membership on GSI1:** opening a thread straight after a move or
  merge may show stale membership. That's acceptable, but threading
  *decisions* must use base-table `TK#` items, which B already does.

### 1.5 Candidate C specifics

- **The 3,000-row cap** is handled correctly: chunked purge and merge with
  `merged_into` aliasing, and a bottom-up delete. Bulk user operations of
  "up to 500 items" in one transaction mean 500 threads × (thread +
  thread_label rows ± + label_count + change_log) ≈ 1,500–2,500 rows. That's
  close to the cap, so cap bulk at about 200 or chunk automatically (C says
  "chunks if over", which is fine).
- **Cold path:** Go init (about 50 ms) + local SigV4 token (no network) +
  TLS 1.3 to the public endpoint + Postgres startup and auth + about 4
  queries. 0.6–1.2 s cold is plausible but **unverified**. Parallel cold
  requests each pay the connect. Startup under 1 s cold is the spike's pass
  mark.
- **The DSQL feature set is very young:** FKs 2026-08-26, PL/pgSQL
  2026-11-19, triggers 2026-12-17 (4 days old), savepoints 2026-12-16, PITR
  2026-12-10 (11 days old). C uses FKs and savepoints, but no triggers.
  Keep it that way.
- **PITR window:** C says "35 days" and "up to 35 days". **It isn't
  established whether DSQL PITR retention is configurable.** If it's fixed
  at 35 days, C's hard-delete residue is five times the others'. Add a spike.
- **Cost:** DSQL storage at $0.36/GB × 25 GB is the right order. The
  25 GB assumption, about 5 KB per message including indexes with headers
  moved to S3, is the swing factor. At 10 KB per message it's about $18
  idle for DSQL alone.
- **The write skew note** (`SELECT … FOR UPDATE`) is correct and important
  for the threading lookups.

### 1.6 Candidate D specifics

- "**There is no counter item to contend on**": misleading. The head of the
  log is the serialisation point, with the same conflict behaviour, plus a
  monotonic-tail WCU ceiling.
- "**Batched about 20 messages per transaction**": exceeds 100 items once
  inline views are counted. About 10 is realistic (§1.1).
- **Peak rate:** "about 200 messages/s at 2–4 WRU each, which is under the
  1,000 WCU/s per-partition ceiling" leaves out the 2× transactional cost and
  the multiple events per message. The real ceiling is about 125–250
  messages/s, which is still adequate.
- **Size cap:** "Without LSIs, the 10 GB item-collection cap doesn't apply"
  is **correct** (verified). It doesn't contradict the old lesson on size.
  It keeps the hot-tail part (throughput, not size).
- **Shred horizon:** "deletes the message DEKs from `keys`, which shreds every
  copy … in PITR, and in the S3 export archive" is only true **after the
  `keys` PITR window** (7 days). D says so later. Fix the earlier sentence.
- **Durability trap** (headline 5): `keys` is a single point of total loss
  with a 7-day recovery window. Options:
  - Accept it and document it, since messages can be rebuilt from raw MIME.
  - Back up `keys` with the same 7-day horizon in a separate account through
    AWS Backup. That protects against table deletion, not slow corruption.
  - Keep user-action events (labels, read) in plaintext envelopes and
    encrypt only content and PII, which reduces what a key loss destroys.
- **Plaintext residue outside the log:**
  - `views` (PITR off, fine).
  - Summary *prompts written to S3* by the projector (they must be purged or
    expire within 1 day).
  - S3 Vectors full text (deleted, fine).
  - DynamoDB Streams 24 h.
  - The DLQs.

  The per-account KEK protects only the `events` table. **Read isolation on
  `views` is still resolver convention**, the same as A, so "strict account
  isolation ✅" should be ⚠️.
- **Summary append in ASL** ("Query-then-conditional-Put loop in ASL")
  duplicates the append protocol outside the shared library, so ordering bugs
  can creep in. Route it through `api` or a tiny `append` Lambda, or accept
  it and test it.
- **Import cost:** S3 PUTs "about 1.5M objects … straight to GIR ~$8" are
  about **$30** at the GIR PUT price. About $8 is the Standard price.
- **KMS:** $1–3 a month is a small standing fee, which conflicts with the
  "no KMS CMKs" line in the research's hidden-costs list. It's acceptable,
  but say so.

### 1.7 Cost normalisation

**Common assumptions** (apply to every candidate in the artifact):

- **Scenario:** 10 accounts, 5M messages, 500 GB blobs, 3k messages/day,
  300k API calls/month, 50k pushes.
- **Metadata size:** about 4–5 KB per message → **DynamoDB about 20–25 GB**.
  The always-free 25 GB covers it, so A, B and D pay about $0–1 for storage.
  For D: views about 15–20 GB, plus about 9 GB of events, about 30 GB
  total, about $1.50. **DSQL about 25 GB** (C's assumption, unverified).
- **PITR at 7 days** for every DynamoDB table that needs it. The DynamoDB
  price ($0.228/GB) doesn't depend on the window. DSQL PITR is $0.11/GB.
- **Blobs:** small objects (<128 KB) in Standard, large ones in GIR. About
  **$4–5/month** for 500 GB. Live PUTs about $1/month.
- **S3 Vectors:** 50 GB → $3.30/month. Batched PUTs.
- **AI, identical for all:** Titan V2 embeddings about **$2.30/month**, plus
  Haiku 5.5 (`au.`) incremental, debounced thread summaries at about
  $2.50/account/month → **$25**. Skipping bulk and notification mail halves
  that. Quote **$15–27**.
- **Import per account, AI:** Titan about $13. Haiku full history about
  $100, or about $10–20 lazy (summarise on open, or recent threads only).
  Haiku 5.5 has no batch in Sydney.

| | A | B | C | D |
|---|---|---|---|---|
| Idle / month (data at rest) | ~$14–16 | ~$14–16 | ~$21 | ~$14–16 (incl. KMS $1) |
| Normal / month, infra | ~$24–28 | ~$21–25 | ~$29–33 | ~$22–26 |
| Normal / month, total incl. AI $15–27 | ~$40–55 | ~$37–52 | ~$45–60 | ~$38–53 |
| One heavy account, total | ~$8–12 | ~$8–12 | ~$10–14 | ~$8–12 |
| Import per account, lazy / full summaries | ~$35–60 / ~$125–150 | same as A | ~$45–70 / ~$135–165 (DPU ±10x) | same as A |

Differences between A, B and D are inside the estimating error. **Cost
doesn't separate them.** C costs about $7/month more idle and normal at full
scale, because of DSQL storage. Every candidate meets "$10–20 at normal
personal use" for one heavy account, and none does for 10 heavy accounts
(AI is about half of that).

### 1.8 Hard delete versus PITR, versioning and Object Lock (all candidates)

| Copy | A | B | C | D | Policy for the artifact |
|---|---|---|---|---|---|
| DB point-in-time backups | DynamoDB PITR | DynamoDB PITR | DSQL PITR (configurable? spike) | `events` PITR (ciphertext), `keys` PITR (7 d), views off | **7 days** everywhere, stated as the horizon |
| S3 object versions | purge every version (governance bypass) | same | same | same | Object Lock **governance only, never compliance**. Purge lists versions explicitly. |
| Cross-Region replica (optional) | not handled | not handled | not handled | archive export (ciphertext) | Version deletes aren't replicated: the purge must delete in the replica too, or skip replication |
| S3 Vectors | `DeleteVectors` (no backups) | same | same | same | Immediate. The index must be rebuildable from S3 text (about $13 per account) |
| CloudFront edge and signed cookies | minutes | invalidation | signed URLs (short) | cookies | Short cookie TTL plus invalidation on purge |
| DLQs and queues | 14 d | 14 d | 4 d | 14 d | DLQ retention ≤ 7 d, or payloads without content |
| DynamoDB Streams | 24 h | 24 h | n/a | 24 h | Accept and document |
| ses-mail bucket raw copy | – | – | – | – | **Out of scope, but must be stated:** ses-mail lifecycle expiry (for example 7 days after handover) |
| Logs | – | – | – | – | Never log content. Set retention. |

"Deleted for good" = unreadable everywhere within **7 days**. D is the only
candidate that can make the DB-backup part instant (crypto-shredding), and
pays for it with the key-management complexity.

### 1.9 Shared S3 Vectors risk and the fallback (dropped E)

- **Dependence:** all four use S3 Vectors for every text and semantic query.
  The risks are BM25 quality on mail (codes, mixed languages), no phrases
  and no boolean syntax, latency on 500k vectors, no highlighting, and no
  date sort or counts.
- **Fallback E:** per-account Tantivy or SQLite-FTS5 segments on S3,
  partitioned (for example by year), queried by a Lambda with an `/tmp`
  cache. Ranged GETs mean no EFS or VPC is needed. The cost is about 0.5–1 GB
  of index per account, cold load time, and segment merges. It also makes
  hard delete harder: deleted documents stay in segments until they're
  rewritten.
- **Which candidate depends on it most:** A (the fallback breaks the
  "no Lambda on reads" thesis, and highlighting sits in APPSYNC_JS), then D
  (a projection makes the swap clean, but a new Lambda still serves it).
  B and C swap it in ordinary code.
- **Partial mitigation for all:** exact filters, label views and person
  filters already avoid S3 Vectors. Search degrades to "semantic plus
  filters" rather than failing.

## 2. Comparison matrix

Ratings: ✅ good, ⚠️ acceptable with caveats, ❌ weak. Where a rating
assumes the corrections in §4, the cell is marked "(fixed)".

| Criterion | A: AppSync-first | B: own HTTP protocol | C: DSQL relational | D: event-sourced |
|---|---|---|---|---|
| Standing / idle cost | ✅ ~$15, storage only | ✅ ~$15, storage only | ⚠️ ~$21 (DSQL storage 3x) | ✅ ~$15 (+$1 KMS) |
| Normal monthly (10 accounts, excl. AI) | ✅ ~$24–28 | ✅ ~$21–25 | ⚠️ ~$29–33 | ✅ ~$22–26 |
| Gmail import cost per account | ✅ ~$35–60 lazy | ✅ same | ⚠️ ~$45–70, DPU uncertain | ✅ same as A |
| Lambda count; on request path? | ✅ 4 (+import, export); only cookie/presign on path | ⚠️ 5; **every** request | ⚠️ 6; every request plus DB connect | ✅ 3 (+import, export); mutations and search only |
| Startup / open thread incl. cold | ✅ 150–300 ms, no cold start on reads | ⚠️ 150–300 ms warm, +150–300 ms cold, parallel colds | ⚠️ 0.6–1.2 s cold (unverified) | ✅ 150–400 ms, no Lambda on reads |
| Search capability and highlight | ⚠️ native hybrid; JS highlight; fallback needs Lambda | ⚠️ hybrid plus Go highlight, date re-sort | ⚠️ same as B, plus the best exact filters (SQL) | ⚠️ same as B; swap is a projection |
| Delta sync robustness | ❌ as written (GSI) → ✅ (fixed) | ✅ base-table CHG (state ConsistentRead) | ✅ one snapshot, the best | ❌ as written (sync GSI) → ✅ (fixed, read events) |
| Live updates | ✅ Streams→Pipe→EB→AppSync, no code | ✅ IAM publish to AppSync Events from code | ✅ same as B; best effort plus catch-up | ✅ same as A |
| Mixed-type threads; move, merge, split | ⚠️ procedural, chunked SFN | ⚠️ procedural, chunked jobs | ✅ SQL `UPDATE`s; chunk above ~1,400 | ✅ first-class events; views still chunked |
| Hard delete | ⚠️ cookie window; 7-day PITR | ✅ purge plus invalidation; 7-day PITR | ⚠️ chunked; PITR window may be fixed at 35 d | ⚠️ strongest in theory, most moving parts; key backup trap |
| Export / backup | ✅ EML plus JSONL | ✅ same | ✅ SQL makes ad hoc export easy | ✅ best (replayable log); views restore = replay (time unknown) |
| Account isolation strength | ⚠️ resolver convention, shared data-source role | ⚠️ `AccountScope` in code | ⚠️ code plus per-Lambda DB roles; no RLS | ⚠️ code, plus a KEK for events only |
| Schema evolution / zero downtime | ⚠️ no staged AppSync rollout; expand/contract | ✅ versioned items, Lambda aliases | ⚠️ DSQL DDL rules, migrate step, no `ALTER TYPE` | ⚠️ upcasters forever; projections rebuild cleanly |
| Testability and test-first | ❌ APPSYNC_JS plus JSONata plus Go; `EvaluateCode` | ✅ plain Go, local fakes, independent client | ✅ plain Go plus SQL; no local DSQL | ⚠️ deciders ✅, resolvers and ASL append ⚠️ |
| One-person operability | ⚠️ few parts, but logic spread across services | ✅ one language, SQS everywhere | ⚠️ young service, OCC tuning | ❌ projections, checkpoints, poison events, keys |
| Vendor coupling | ❌ protocol, auth and push all in AppSync | ✅ lowest | ⚠️ Postgres-ish SQL; DSQL limits | ⚠️ AppSync plus DynamoDB |
| Maturity risk | ⚠️ AppSync→S3 Vectors unproven | ✅ only the shared S3 Vectors risk | ❌ DSQL FKs 4 months, triggers 4 days, PITR 11 days old | ⚠️ home-grown crypto layer |
| Extensibility for new message types | ✅ type table plus normaliser plus interface | ✅ `MessageType` package | ✅ detail table plus package | ✅ new event type plus adapter |

## 3. Cross-cutting elements (present once in the artifact)

1. **Handover.** ses-mail's EventBridge rule → an **SQS queue jmail owns**,
   plus a DLQ. The payload carries the S3 location, the recipient addresses,
   verdicts and headers, and no account IDs. Recommend **FIFO, grouped by
   account**, or per-account concurrency 1. Intake never acknowledges before
   commit.
2. **Address → account mapping** lives in jmail (`ADDR#` items or an
   `address_route` table). Unknown addresses go to an "unrouted" DLQ with an
   alarm.
3. **Idempotency:** a per-type dedupe key (Message-ID or SES ID; RSS feed
   plus entry) under a conditional write or unique constraint, and
   deterministic S3 keys with `If-None-Match: *`.
4. **S3 raw and file store:** one bucket per environment, opaque keys
   prefixed by account, write-once, versioning plus **Object Lock governance**
   (30 days), a purge role holding `BypassGovernanceRetention`, lifecycle
   (abort multipart after 1 day, noncurrent expiry, pending-upload expiry),
   the **corrected tiering policy** (§0.3), and SSE-S3 with Bucket Keys.
5. **Blob delivery:** CloudFront plus OAC. Signed cookies or URLs under a key
   group (zero-downtime rotation), the private key in an SSM SecureString,
   a key-age alarm. Presigned PUT or multipart uploads with
   `content-length-range` and a quota check.
6. **Search:** an S3 Vectors `ENHANCED` index per account (hybrid BM25 plus
   Titan V2). Immutable filter metadata only; mutable state is re-checked
   against the DB. App-side highlighting, top-K date re-sort, no exact text
   counts. Fallback E.
7. **AI:** Bedrock **Titan V2 in-Region** plus **Claude Haiku 5.5 through the
   `au.` geo profile** (Sydney and Melbourne), thinking off, incremental
   debounced summaries, lazy summaries for imported history, a per-account
   monthly token ledger (conditional write), an **AWS Budgets
   "block Bedrock" SCP** account-wide, and Bedrock data retention `none`
   enforced by SCP.
8. **Auth:** Cognito Essentials (passkeys or TOTP, invite-only, no trigger
   Lambdas, account provisioned lazily on first startup and emitting
   `account.created`). IAM SigV4 for trusted processes, with a role → account
   allow-list. Membership checked per request.
9. **Background work:** SQS or Pipe DLQs everywhere, `maxReceive` about 5,
   alarms on DLQ depth and oldest-message age, `make redrive` runbooks, Step
   Functions **Standard plus Distributed Map** only for rare long flows
   (import, export, account delete, big merges).
10. **Delete policy:** a 7-day "gone for good" horizon (§1.8), trash as a
    label plus a TTL or scheduled purge, `deletedAt` hidden at once, purge of
    every store including vectors, summaries and object versions.
11. **Backup and export:** PITR at 7 days, S3 versioning plus Object Lock, no
    AWS Backup for S3 (too costly), an export job producing EML/mbox plus
    JSONL with a presigned link.
12. **Observability:** structured JSON logs (never content), X-Ray or OTel
    without the ADOT layer, about 12 alarms, ≤3 dashboards, and the ses-mail
    canary verifying arrival over the IAM path.
13. **Change feed shape:** a per-account gapless commit sequence, **read from
    a strongly consistent source**, a window-based `changes`, 90-day
    tombstones, `cannotCalculateChanges`, an import "reset horizon", and live
    push as a content-free nudge.
14. **Ways of working:** Terraform plus Makefile (`_shared`/test/prod plus
    personal dev environments), GitHub Actions with OIDC, a PR deploying to
    test plus an independent-client E2E suite, merge → prod, no VPC, NAT,
    provisioned concurrency or Secrets Manager.
15. **Region:** ap-southeast-2. Every service listed is available there.
    Model and profile IDs are configuration.

## 4. Corrections per candidate

### A

1. "`changes(since, window)`: queries GSI3 for `modseq > since`" → replace
   with a base-table per-commit change item (`A#acct#CHG / modseq`, a list of
   IDs) read with `ConsistentRead`. GSIs are eventually consistent and can
   expose N+1 before N.
2. "imported history goes straight to Glacier Instant Retrieval (GIR) at PUT
   time, which avoids the roughly $140 transition fee" → "direct GIR PUTs
   cost the same $0.02/1k as transitions. Keep objects under 128 KB in
   Standard or Intelligent-Tiering, and put only large objects in GIR".
3. "mutations take up to about 45 threads" → "about 30 threads", counting
   label counter items and the remove-plus-add of `L#` items.
4. "At hundreds of writes a day the contention is rare" → add "the
   read-in-Lambda, commit-in-SFN window limits an account to about 5–15
   commits/s. Serialise intake per account with SQS FIFO groups".
5. Lambda inventory: add an import splitter (mbox offset indexing), or say
   `normalise-email` does it.
6. "Signed cookies could still fetch a blob until the purge finishes" → add
   "short cookie TTL (about 15 min) plus CloudFront invalidation on purge".
7. "The fallback is Tantivy on S3 … behind the same GraphQL field" → add
   "through a Lambda resolver, putting a Lambda on the search path".
8. Cost: the S3 import line "$5–15" → about $10–30, depending on object
   count and class. Normalise to the §1.7 table.
9. Responsiveness: the search pipeline's latency (AppSync HTTP → S3 Vectors)
   is unverified. Mark it as a spike, as the text already does.
10. Hard delete: add replica, DLQ and ses-mail residue (§1.8).

### B

1. "a single item handles hundreds of conditional writes a second" → "about
   20–50 read-then-transact commits a second per account. Ample for live
   traffic".
2. Change log: specify `ConsistentRead=true`, and **one `CHG` item per commit
   holding the changed IDs**, so a bulk chunk fits within 100 transaction
   items.
3. "Bulk import uses a batch-per-modseq path" → state the order: write items
   first, then counter plus CHG atomically, or use an invisible import plus a
   reset horizon. Bumping the counter first loses changes.
4. "Downloads are blocked as soon as a `deletedAt` is set … checked … on the
   `302` path" → only for `302` users. Direct cookie holders are blocked by
   cookie TTL plus invalidation.
5. "Imported history goes straight into Intelligent-Tiering or Glacier
   Instant Retrieval at PUT time, which avoids the roughly $140 transition
   fee" → same correction as A.2. The import "S3 PUTs (~700k objects) ~$4" →
   about $4 in Standard or Intelligent-Tiering, about $14 in GIR.
6. The API-key reasoning against EventBridge is right for AppSync **Events**
   (the native EventBridge AppSync target is GraphQL-only, IAM-only). Remove
   the "(**verify**)" and cite it.
7. Hard delete residue: add DLQs (14 d), Streams (24 h), the ses-mail bucket,
   and replicas (version deletes aren't replicated).

### C

1. "DSQL PITR is turned on (… 35 days …)" → "retention configurability
   unverified. If it's fixed at 35 days, the hard-delete horizon is 35 days
   (versus 7 elsewhere)". Add a spike.
2. "Bulk import batches about 50 messages per transaction" → add "with
   **one import writer per account**. Parallel writers only conflict on
   `account_state`".
3. "`POST /v1/threads:bulk`: up to 500 items" → note the row arithmetic
   (about 3–5 rows per thread plus change rows). Cap at about 200, or
   auto-chunk with a modseq per chunk.
4. "bulk-imported history is written straight to GIR" → same tiering
   correction as A.2.
5. Responsiveness: "0.6–1.2 s cold" → mark it unverified. Note that parallel
   cold requests each pay the TLS and DB auth connect.
6. Maturity: list that FKs (Aug 2026) and savepoints (Dec 2026) are relied
   on, and **avoid triggers** (4 days old).
7. Cost: show the sensitivity. At 10 KB per message, DSQL storage is about
   $18/month alone.

### D

1. "There is no counter item to contend on" → "the log head is the
   serialisation point. It behaves like a counter, plus a ≤1,000 WCU/s
   monotonic-tail ceiling".
2. "`changes` … queries the sync GSI" → query the `events` partition with
   `ConsistentRead` for affected IDs, then BatchGet the views. A GSI can't
   guarantee "the client converges exactly".
3. "batched about 20 messages per transaction" → about 10, because the
   100-item limit includes the inline view items. Or pack many events into
   one log item.
4. "about 200 messages/s at 2–4 WRU each … under the 1,000 WCU/s ceiling" →
   with transactional doubling and about 2 events per message, about 125–250
   messages/s. Still adequate. Import takes about 1–3 h per account.
5. "deletes the message DEKs … which shreds every copy … in PITR, and in the
   S3 export archive" → "…once the `keys` PITR window (7 days) has passed".
6. Add the durability trade-off: `keys` has only 7 days of recovery. State
   the backup strategy, or limit encryption to content and PII.
7. "Strict account isolation ✅" → ⚠️: the KEK protects `events` only, and
   reads of plaintext `views` rely on resolver checks, as in A.
8. Import S3 PUTs "about 1.5M objects … straight to GIR ~$8" → about $30 in
   GIR, about $8 in Standard. Apply the tiering correction.
9. Summary prompts written to S3: add a 1-day lifecycle expiry and include
   them in purge.
10. KMS $1–3/month: call it out as the one small standing fee unique to D.
11. ASL append loop for `ThreadSummarised`: note the duplicated append
    protocol, or route it through shared code.

## 5. Recommendation

**Take forward B as the primary candidate, with C as the alternative behind
the same protocol.**

- B scores best on the criteria that are hardest to fix later:
  - testability and strictly test-first;
  - protocol control and versioning for late mobile apps;
  - HTTP caching;
  - delta-sync correctness (already base-table);
  - lowest vendor coupling;
  - swapping search engines in code if S3 Vectors full-text disappoints.

  Its one real cost is cold-start latency on user calls, which a spike can
  measure and close.
- **C shares B's whole shape:** HTTP API, coarse Go Lambdas, S3 Vectors,
  AppSync Events nudges, the outbox and SQS. Only the metadata store differs.
  So the decision becomes "DynamoDB or DSQL behind B's protocol and
  repository interfaces". DSQL wins on move/merge/split, people merge, ad hoc
  queries and the cleanest sync. It loses on idle cost (+$7), cold path
  (DB connect) and maturity. Choose after the spikes. Don't choose on paper.
- **A** is the right choice only if the cold-start spike shows B can't meet
  under 1 s and under 300 ms. It pays for that with the worst test-first
  story and the highest coupling.
- **D** isn't recommended as the base: its conceptual load is wrong for one
  maintainer. Borrow its ideas instead:
  - a per-commit change item listing the affected IDs, which is effectively
    a thin event log;
  - `correlationId`/`causationId` in commit records;
  - replay-style projection rebuilds for search (S3 text → vectors);
  - keeping the option of crypto-shredding later, for content fields only.

**Hybrids worth showing in the artifact:**

1. **B + A's enrichment pipeline:** replace `index-worker` with
   Streams → Pipe → Step Functions Express → Bedrock and S3 Vectors (no
   Lambda), keeping a tiny prompt-builder if JSONata is too awkward. It
   removes one Lambda at no cost to testability of the core.
2. **A's reads + B's commands** (AppSync JS for `startup`/`threads`/`thread`
   and push; one Go Lambda resolver for commands, search and sync). This is
   effectively D without event sourcing. It removes cold starts from reads,
   but splits logic across APPSYNC_JS and Go and keeps GraphQL coupling.
   Hold it in reserve if the B cold-start spike fails.

**Spikes, in order** (each about 1–3 days):

1. **S3 Vectors hybrid on one real 500k-message account.** Measure BM25
   relevance (codes, names, quoted phrases), latency p50/p99, filters with
   `queryTexts`, snippet quality from returned full text, and deletion.
   *This gates all four.* If it fails, plan E (index files), which favours
   B and C.
2. **Cold path from Sydney:** a Go arm64 `api` behind HTTP API + CloudFront,
   with 5 parallel cold requests, and the same with a DSQL connect plus 4
   queries. Pass mark: startup under 1 s cold, under 300 ms warm. This
   decides B vs A-reads and DynamoDB vs DSQL.
3. **Per-account commit serialisation and import mode:** a DynamoDB counter
   transaction against a DSQL `account_state` row. Run an intake burst plus
   bulk user operations plus 50k-message import batches, and measure
   commits/s, conflict rate and import time. Verify that the
   change-feed-from-base-table design gives zero missed changes under a
   randomised client poller.
4. **DSQL economics and limits:** DPU per message for import and for a day's
   API mix, bytes per message with indexes, and whether PITR retention is
   configurable. Run only if C is still in play after spike 2.
5. **AppSync Events:** an IAM SigV4 publish from Go, plus an `onSubscribe`
   membership check without Lambda. Measure end-to-end nudge latency.
6. *(Cheap paper checks)* the S3 object size distribution from a Takeout
   sample, to set the 128 KB tiering split and the import PUT cost; and
   ses-mail bucket lifecycle and DLQ retention, to meet the 7-day delete
   horizon.
