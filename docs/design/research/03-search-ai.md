# Research 03: search and AI options for Jmail Core

Researched 2026-12-21. Region: ap-southeast-2 (Sydney). Prices are USD and
come from the AWS Price List API offer files for ap-southeast-2 (pulled
2026-12-21) unless marked otherwise. "Per account" means one account with
about 500k messages and 50 GB of files.

> **Partly superseded (2026-12-25, and 2026-12-26 for the summary model).**
>
> - **Summary model:** this account can't use Claude Haiku 5.5 for the
>   foreseeable future. Read every Haiku 5.5 cost below with
>   [7f, re-costed for Haiku 4.5](#7f-re-costed-for-haiku-45-2026-12-25).
>   Haiku 4.5 is out too, as too expensive. **The owner chose Nemotron Nano 3 30B**,
>   with Nova Lite as the backup
>   ([2026-12-26](../spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)): about $1 a month
>   and $37 an import. Each summary is made from the whole thread, not by updating the
>   last one as 7d supposes, so the monthly cost rises with long threads.
> - **Search:** the search spike has since run. How search works now, with
>   several vectors a message, our own merge and a reranker, is in
>   [SEARCH-DESIGN.md](../SEARCH-DESIGN.md).

## TL;DR

- **The big change since mid-2025:** **Amazon S3 Vectors** went GA in
  December 2025. Sydney is a supported Region. On **2026-11-16** it added
  **full-text BM25 and hybrid (BM25 + vector, fused with RRF)** search on
  `ENHANCED` indexes. It also has metadata pre-filtering (up to 40 KB of
  filterable metadata per vector, 100 filter constraints per query) and
  strongly consistent writes. It costs almost nothing at our scale and has
  no standing charge. Its gaps: **no highlighting, no sort by date, no
  filter-only queries, no aggregations, no partial metadata updates.** So it
  needs a partner (DynamoDB) for listing and exact-filter-only queries, and
  the API has to do its own highlighting.
- **OpenSearch Serverless "NextGen"** (GA **2026-05-28**) now **scales to
  zero**. That makes it the first managed engine with full search features
  (highlighting, sorting, aggregations, hybrid) that costs nothing when idle.
  The catches: a **10–30 s cold start** (third-party tests measured
  13–16 s), $0.281/OCU-hr in Sydney, a fixed 10-minute idle timeout, and a
  steady trickle of indexing keeps it awake. Realistically **$40–60/month**
  with batched indexing, or about **$200+/month** with trickle indexing.
- **Aurora PostgreSQL Serverless v2** with auto-pause (0 ACU) fits the
  features best: tsvector, GIN, `ts_headline`, pgvector and SQL filters, with
  transactional hard delete. But it resumes in **about 15 s**, and a constant
  arrival stream keeps it awake: **at least $73/month at 0.5 ACU**, and more
  once HNSW indexes need RAM. It breaks the $10–20 target unless writes are
  batched, and even then search hits cold resumes.
- **Aurora DSQL** has **no extensions (no pgvector), only B-tree indexes
  (no GIN, so no practical full-text search)**. It's fine for metadata but
  not for search.
- **Bedrock Knowledge Bases:** not a good fit. They're built around S3
  documents and sync jobs, with no hybrid search on S3 Vectors and only 1 KB
  of custom metadata. They add little over calling S3 Vectors directly.
- **DynamoDB → OpenSearch zero-ETL** needs an OpenSearch Ingestion pipeline,
  which has a **minimum of 1 OCU at $0.262/hr, about $191/month standing**.
  Ruled out.
- **AI:** In Sydney, **Claude Haiku 5.5** (released 2026-10-07, **$0.10 /
  $0.50 per MTok** list price) is available through the **`au.` geo profile,
  which routes only to Sydney and Melbourne**. Amazon Nova Micro, Lite and
  Pro and **Titan Text Embeddings V2** run **in-Region**. Titan V2 costs
  **$0.026/MTok** in Sydney. Cohere Embed English and Multilingual v3 run
  in-Region. Embed v4 is global-only. Nova Multimodal Embeddings is
  us-east-1 only. Backfill per account comes to about **$15 for
  embeddings** plus about **$80–100 for thread summaries on Haiku 5.5**
  (about $25 on Nova Micro. Nova batch would be about $13, but mail may leave
  Australia: see 7c).
- **Budget cap:** As of re:Invent (2026-12-01), **AWS Budgets can hard-block
  Bedrock** at the account level by updating an SCP when a budget hits 100%.
  Bedrock Gateway has per-principal caps, but it's a gated preview.
- **Step Functions** has an optimised `bedrock:invokeModel` integration
  (with S3 input and output), and since **March 2026** it has SDK
  integrations for **S3 Vectors**. The whole embed → index pipeline can run
  without Lambda.

---

## 1. Amazon S3 Vectors

| Item | Finding | Source |
| --- | --- | --- |
| Status | GA Dec 2025, "40x the scale of preview". | [What's New 2025-12](https://aws.amazon.com/about-aws/whats-new/2025/12/amazon-s3-vectors-generally-available) |
| Sydney | Yes, endpoint `s3vectors.ap-southeast-2.api.aws`. | [Regions/quotas](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-regions-quotas.html) |
| Full-text and hybrid | BM25 full-text on up to 10 "full-text searchable" metadata keys per index (100 KB each), and hybrid with RRF fusion, all through one `QueryVectors` call. `ENHANCED` index mode only. Analyzers: a standard one plus about 10 language analyzers (English included). All commercial Regions. | [What's New 2026-11-16](https://aws.amazon.com/about-aws/whats-new/2026/11/s3-vectors-hybrid-search), [QueryVectors API](https://docs.aws.amazon.com/AmazonS3/latest/API/API_S3VectorBuckets_QueryVectors.html), [DevelopersIO test](https://dev.classmethod.jp/en/articles/s3-vector-hybrid/) |
| Metadata filtering | `ENHANCED` mode pre-filters, applying the filter before the ANN search, for good recall on selective filters. Operators include `$eq`, `$in`, ranges and `$startsWith`. Up to 100 constraints per query, counted per value. | [Pre-filtering blog](https://aws.amazon.com/blogs/aws/amazon-s3-vectors-now-supports-metadata-pre-filtering-for-higher-recall-on-filtered-searches) |
| Limits (current page) | 10k indexes per bucket and 10k buckets per Region. 2B vectors per index. Up to 4,096 dims. Metadata: 100 KB total and 40 KB filterable per vector (`ENHANCED`), 50 keys, 2 KB per filterable string value. Top-K up to 10,000, 100 results per page. 1,000 Put/Delete requests per second per index, 2,500 vectors per second per index, 500 vectors per PutVectors. Query text up to 1,024 characters. | [Limitations](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-limitations.html) |
| Consistency | Writes are strongly consistent and immediately queryable. | [S3 Vectors guide](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors.html) |
| Latency | AWS says "sub-second" for infrequent queries and "as low as 100 ms" for frequent ones. No published full-text latency. | S3 Vectors guide |
| Delete | `DeleteVectors` by key, strongly consistent. The storage is managed, so there are no segments or merges for us to purge. Delete is a single API call per batch of 500, which suits hard delete well. | API docs |

**Sydney pricing** (from the Price List API):

- storage $0.066/GB-month
- PUT $0.219/GB (128 KB minimum per call)
- queries $2.70 per million
- query processing $0.0043/TB for the first 100k vectors, $0.0021/TB from
  100k to 10M vectors, and $0.0004/TB above that
- full-text bytes processed $0.000117/TB
- data returned $0.01/GB (500 KB free per query)

(US East: $0.06, $0.20 and $2.50, per [S3 pricing](https://aws.amazon.com/s3/pricing/).
A June 2026 cut reduced query charges by up to 80% for large indexes:
[What's New 2026-06](https://aws.amazon.com/about-aws/whats-new/2026/06/s3-vectors-reduces-query-charges-80-percent-large-indexes).)

**Cost at our scale (per account):** one vector per message, 1,024-d
float32 (4 KB), plus about 1.5 KB of filterable metadata and about 4 KB of
average body text in a full-text key (text counts twice if it's also
filterable). That's about 10 KB per message, so about **5 GB, or
$0.33/month**. Backfill PUTs come to about **$1.10 one-off**. Queries are
effectively free: 500k vectors × about 5.5 KB is about 2.75 GB scanned, a
few millionths of a dollar per query plus $2.70 per million requests.
Dropping to 512 or 256 dims halves the vector bytes again.

**Fit for our search:**

- Exact filters (sender, recipient, date range, type, label, read, flagged):
  stored as filterable metadata and pre-filtered. The 2 KB per-value cap and
  40 KB total are plenty.
- Person matches any address: **expand the person to their addresses at
  query time** with `$in`, rather than storing person IDs. That way merging
  people never forces a re-index. It costs one constraint per address,
  within the 100 limit.
- Free text: BM25 on `subject`, `body`, `from_display` and so on. **No
  highlighting is returned.** The API layer must highlight, by tokenising the
  returned text or the stored body and wrapping the query terms. That's
  simple for terms, but approximate for stemming and phrases.
- Semantic and hybrid: native.
- Results as threads: store `threadId`. Group by thread in the API, or keep a
  separate thread-level index with one vector per thread, built from the
  thread summary embedding.
- **Gotchas:**
  - Ranking is by relevance only. You can't sort by date, can't run a
    filter-only query (a vector or text is required), and can't count or
    aggregate. Exact-filter-only views such as "label:X sorted by date" must
    come from DynamoDB.
  - **There's no partial metadata update.** Thread-level, mutable fields
    (labels, read, flagged) mean re-putting every message vector in the
    thread when they change (GetVectors, then PutVectors with the same key).
    It's cheap, but it's write amplification and an eventual-consistency
    window. The alternative: keep mutable state out of S3 Vectors, query with
    the immutable filters plus over-fetch (top-K up to 10k), then
    post-filter against DynamoDB. A hybrid is to store labels but treat them
    as a hint, re-checking against DynamoDB.
  - The full-text query language is basic: no documented phrase or boolean
    syntax, and tokenisation splits codes like "B-213".
  - Hybrid isn't available through Bedrock Knowledge Bases (as of the
    DevelopersIO write-up).
- **Isolation:** one vector index per account (10k per bucket), so account
  separation is enforced by IAM and resource ARNs. Hard-deleting an account
  means `DeleteIndex`.

## 2. OpenSearch

### 2a. OpenSearch Serverless (classic and NextGen)

- **Classic collections:** the documented minimum is 1 OCU for indexing and
  1 OCU for search (0.5 OCU × 2 with standby replicas). At **$0.281/OCU-hr**
  in Sydney that's 2 OCU, about **$410/month**, or about $205/month for a
  single OCU without standby replicas.
  ([Capacity limits](https://docs.aws.amazon.com/opensearch-service/latest/developerguide/serverless-scaling.html))
- **NextGen collections**, GA **2026-05-28**
  ([What's New](https://aws.amazon.com/about-aws/whats-new/2026/05/amazon-opensearch-serverless-next-generation-generally-available/)):
  - Search and vector collection types.
  - Compute and storage decoupled.
  - **Scale to zero** when the collection group's minimum OCU is 0.
    ([docs](https://docs.aws.amazon.com/opensearch-service/latest/developerguide/serverless-scale-to-zero.md))
  - The idle timeout is **10 minutes, not configurable**, applied across
    all collections in the group. Search and indexing sleep and wake
    independently.
  - On wake it provisions **2 search workers** or **1 indexing worker**.
  - Docs say "expect 10–30 s" on the first request.
  - Billing is per second.
  - DevelopersIO (Tokyo, Dec 2026) measured cold first searches of
    **12.8–15.7 s** (one at 4.5 s) and warm medians of **0.4–0.5 s**. Hot
    storage was about $0.36/GB-month in Tokyo.
    ([write-up](https://dev.classmethod.jp/articles/opensearchserverless-nextgen/))
  - NextGen indexes reject the `engine` field and default to 32x vector
    compression.
  - NextGen may not yet be supported by the Bedrock KB Retrieve API,
    according to AWS blog notes.
  - Sydney: "all commercial Regions where OpenSearch Serverless is
    available". Serverless is in Sydney, so NextGen should be too. Confirm
    with the regional services list.
- **Features:** all of it. Highlighting, BM25, hybrid with normalisation,
  k-NN with filters, sorting, aggregations, `delete_by_query`, and
  per-account index or document-level security.
- **Cost model at our scale (estimate, Sydney):**
  - Each search session keeps 2 search OCU awake for about 10–11 minutes,
    about **$0.10 per wake**. Twenty sessions a day is about $60/month.
  - Indexing: hundreds of messages a day per account, across tens of
    accounts, would keep indexing awake almost all the time. 1 OCU (if a
    "worker" is 1 OCU) is about **$205/month**. **Batched hourly indexing**
    (about 11 minutes awake per hour, 4.4 hours a day) is about $37/month.
  - Total: about **$40–100/month**, depending on search frequency and
    batching. That's over budget, and every first search after idle takes
    10–30 s, which breaks the "< 2 s" target unless we keep it warm (and
    pay for 2 OCU around the clock, about $410/month).
- **Delete:** `delete` and `delete_by_query`. Segments merge in the
  background. On managed storage, AWS owns the physical purge timing.

### 2b. Managed OpenSearch (domains)

- The cheapest is `t3.small.search` at **$0.056/hr, about $41/month**, plus
  EBS at $0.162/GB-month. Realistically you need `t3.medium.search` ($0.112/hr,
  about $82/month) or larger for 10M+ docs with vectors, and that's
  single-AZ with no HA.
- It's an always-on instance, so it violates "no permanent compute".
  Ruled out on cost and principle.

### 2c. DynamoDB → OpenSearch zero-ETL

- Runs through an OpenSearch Ingestion (OSI) pipeline, with a **minimum of
  1 OCU** (AWS recommends 2 or more for push sources) at **$0.262/OCU-hr**.
  That's about **$191–382/month standing, on top of** the OpenSearch target.
  ([OSI scaling](https://docs.aws.amazon.com/opensearch-service/latest/developerguide/ingestion-scaling.html))
- Ruled out. If we use OpenSearch, push documents from Step Functions or
  Lambda instead.

## 3. Aurora PostgreSQL Serverless v2 and Aurora DSQL

### 3a. Aurora PostgreSQL Serverless v2 with auto-pause

- **Scale to zero:** min ACU 0. `SecondsUntilAutoPause` ranges from 300 s to
  86,400 s. **Resume takes up to about 15 s** (AWS); community tests measured
  about 12 s.
  ([docs](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-serverless-v2-auto-pause.html),
  [blog](https://aws.amazon.com/blogs/database/introducing-scaling-to-0-capacity-with-amazon-aurora-serverless-v2))
- **Sydney pricing:** **$0.20/ACU-hr** (Standard) or $0.26 (I/O-Optimized).
  Storage $0.11/GB-month plus I/O at $0.22 per million (Standard), or
  $0.248/GB-month (I/O-Optimized). Backup $0.023/GB-month.
- **Features:** the best fit of any option.
  - `tsvector` with GIN, `websearch_to_tsquery`, and **`ts_headline`
    highlighting**.
  - **pgvector** (0.8.x, with HNSW, iterative scans, and `halfvec`).
  - Exact filters and "person matches any address" through joins.
  - Thread or message results through `GROUP BY` or window functions, all
    in one SQL statement.
  - Hard delete is transactional (`ON DELETE CASCADE` takes rows, the
    tsvector and the embedding together). VACUUM removes them physically.
- **Access without a VPC Lambda:** the RDS **Data API** supports Aurora
  PostgreSQL Serverless v2. Step Functions can call `rds-data:ExecuteStatement`
  through an SDK integration, and AppSync can use it as a data source.
- **Cost gotchas:**
  - Intake from tens of accounts at hundreds of messages a day means a write
    every few minutes, which **prevents auto-pause**. The floor is
    0.5 ACU × 730 h = **$73/month**.
  - HNSW over millions of vectors wants RAM. 20 accounts × 500k × 1,024-d
    `halfvec` is about 20 GB of index, which implies 8–16+ ACU while
    searching, or about $1.60–3.20/hr.
  - Mitigations: queue writes and flush hourly, use 256-d embeddings, and
    use per-account partial indexes or partitioning. Even then, the first
    search after a pause waits about 15 s.
- **Storage:** about 5–8 GB per account (text, tsvector, vector and
  metadata), so for 20 accounts about 100–160 GB, which is **$11–18/month**
  of storage alone.
- **Verdict:** functionally excellent and the simplest to reason about, but
  it can't reliably meet $10–20/month with "no idle cost" at our arrival
  rates. It's a candidate if the budget flexes to about $80–150/month.

### 3b. Aurora DSQL

- **No PostgreSQL extensions at all, so no pgvector.**
  ([unsupported features](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/working-with-postgresql-compatibility-unsupported-features.html))
- `CREATE INDEX ASYNC` syntax has **no `USING` clause**, so it's B-tree
  only. No GIN or GiST, so no indexed full-text search.
  ([CREATE INDEX](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/create-index-syntax-support.md))
- Other limits: 3,000 rows modified per transaction, a 1-hour connection
  limit, and OCC retries.
- **Sydney pricing:** $9 per million DPUs (first 100k DPUs per month free).
  Storage $0.36/GB-month (first GB free). PITR storage $0.11/GB-month.
  Truly zero idle cost.
- **Verdict:** a possible metadata or relational store (an alternative to
  DynamoDB for exact filters, with SQL joins for person → addresses). Not a
  search engine. Storage costs 3x DynamoDB's.

## 4. Bedrock Knowledge Bases

- **Vector stores:** OpenSearch Serverless (classic, so 2+ OCU standing
  unless NextGen, whose KB support is unclear), **S3 Vectors** (near zero),
  Aurora PostgreSQL (Serverless v2 standing costs as above), Neptune
  Analytics, Pinecone, Redis Enterprise, MongoDB Atlas.
  ([KB setup](https://docs.aws.amazon.com/bedrock/latest/userguide/knowledge-base-setup.html),
  [S3 Vectors + KB](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-bedrock-kb.html))
- KB itself has no standing fee. You pay for the vector store, the embedding
  calls and any parsing.
- **Fit for per-account filtering:** metadata filters work, either one KB
  per account or one shared KB filtered on `accountId`. With S3 Vectors as
  the store, custom metadata is limited to **1 KB and 35 keys**, with **no
  hybrid search**. Hybrid only works on RDS, OpenSearch Serverless and
  MongoDB.
- **Why not:**
  - Ingestion is sync-job based from S3 documents with `.metadata.json`
    sidecars, so latency is minutes and operations are coarse.
  - We don't control chunk IDs, so hard delete depends on deleting the
    source and re-syncing.
  - It returns no highlighting.
  - It can't do date sorting or exact-only queries.
  - It adds a layer over S3 Vectors that we can call directly.
- It may be useful later for "ask my inbox" RAG, but not as the search
  engine.

## 5. Self-managed index files on S3, queried from Lambda

All of these have **zero standing cost**. Lambda compute is billed only per
query. Each account owns its own index files, which gives strong isolation.
The cost is engineering effort and the cold path.

| Engine | Full text and highlighting | Vectors | Writes and merge | Delete purge | Cold query at 500k docs |
| --- | --- | --- | --- | --- | --- |
| **Tantivy** (Rust) | BM25, phrase and boolean queries, **SnippetGenerator highlighting**, fast fields for filters and sort | None (pair with S3 Vectors) | Single writer per account (for example SQS FIFO `MessageGroupId=account`). Commit new segments to S3 and merge periodically. | Delete by term = tombstone. **Physical removal needs a merge.** Schedule "purge merge" within N hours of a hard delete. | A full index of about 1–3 GB, depending on stored fields. Downloading to `/tmp` takes 5–15 s cold. The Quickwit-style "hotcache + S3 range reads" gets you under 1 s but is significant work. Keep a small "recent" segment plus yearly segments. |
| **SQLite FTS5 + sqlite-vec** | BM25, `highlight()` and `snippet()`, full SQL filters | `vec0` brute force (ANN still experimental). 500k × 256-d float is about 0.5 GB to scan in about 0.3–1 s; int8 or binary quantisation shrinks it. | The whole-file database doesn't suit S3. Use a per-account delta database plus periodic compaction upload, or EFS. EFS needs a VPC Lambda, and Bedrock then needs a NAT or interface endpoints at about $7–10/month each. | `DELETE` then `VACUUM`. Easy. | Downloading a 2–5 GB database to `/tmp` is too slow cold. Needs sharding by year. |
| **LanceDB / Lance** | Native inverted index (BM25) with SQL-style pre-filters. No built-in highlighting. | IVF-PQ or HNSW, with filters | Native S3 with conditional-put commits (current docs say no DynamoDB commit store is needed; older docs disagree). Append fragments, then compact and reindex periodically. | Deletion vectors. **Physical purge needs `compact` + `cleanup_old_versions`.** | Reads index partitions over range GETs. Typically a few hundred ms to about 2 s cold. Best "single library does hybrid on S3" option. |
| **DuckDB FTS / vss** | FTS index **must be rebuilt** on changes, with no incremental updates | HNSW persistence is experimental | Poor fit for a streaming inbox | n/a | Not recommended |

Sources: [LanceDB storage docs](https://docs.lancedb.com/storage.md),
[S3 conditional writes blog](https://aws.amazon.com/blogs/storage/building-multi-writer-applications-on-amazon-s3-using-native-controls).
The Tantivy, SQLite and DuckDB characteristics come from the projects'
documentation and are well established, not re-verified today.

**Verdict:** viable, especially as **Tantivy for full text with
highlighting, plus S3 Vectors for semantic search**, or LanceDB alone. But
it means owning segment management, merges, purge guarantees and cold-start
tuning. That's a lot for "one person can run it", and it puts Lambda on the
search path, which the brief wants to minimise. Keep it as a fallback if S3
Vectors full-text proves too weak.

## 6. DynamoDB for exact filters

- It's the natural home for listing and exact-filter views: the inbox by
  label sorted by date, unread or flagged, by thread, by sender or person,
  and by type. Use sparse GSIs, for example
  `PK=acct#label#<labelId>, SK=<lastMessageAt>#<threadId>`, plus a
  `PK=acct#addr#<address>` index on sender and recipient. "Person matches
  any address" = query each address and merge, k-way by date. That's fine
  for a handful of addresses.
- It can't do combined arbitrary filters well (each extra predicate becomes
  a FilterExpression scan over a key range), and it has no full-text or
  vector search. So:
  - **Exact-only queries** go to DynamoDB.
  - **Any query with text or meaning** goes to the search engine, with the
    exact filters pushed down as metadata filters, and is optionally
    re-checked against DynamoDB for mutable state (labels, read, flagged).
- On-demand pricing means no standing cost. Streams → EventBridge Pipes →
  Step Functions drives indexing.
- Zero-ETL to OpenSearch: see 2c (about $191/month or more standing).

## 7. Bedrock AI in ap-southeast-2

### 7a. Availability from Sydney

Sources:
[Regional availability page](https://docs.aws.amazon.com/bedrock/latest/userguide/models-region-compatibility.html)
(parsed 2026-12-21) and the
[Haiku 5.5 model card](https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-anthropic-claude-haiku-5-5.html).

| Model | In-Region | Geo (`au.` = Sydney + Melbourne) | Global |
| --- | --- | --- | --- |
| Claude Haiku 5.5 (2026-10-07) | – | Yes | Yes |
| Claude Sonnet 5.5, Opus 5.5, Sonnet 5, Opus 5, Sonnet 4.6, Haiku 4.5 | – | Yes | Yes |
| Claude Fable/Mythos 5.x | – | – | Yes only (and **require 30-day retention**) |
| Amazon Nova Micro, Lite, Pro (v1) | **Yes** | Yes | – |
| Amazon Nova 2 Lite | – | – | Global only |
| Titan Text Embeddings V2 | **Yes** | – | – |
| Titan Multimodal Embeddings G1 | Yes | – | – |
| Cohere Embed English / Multilingual (v3) | **Yes** | – | – |
| Cohere Embed v4 | – | – | Global only |
| Nova Multimodal Embeddings | Not offered from Sydney (us-east-1 only) | | |
| Open-weight (gpt-oss-20b/120b, Qwen3, Mistral, Gemma 3, DeepSeek, etc.) | Yes (in-Region) | | |

- The **`au.` geo profile** for Claude Haiku 5.5 routes **only to
  ap-southeast-2 and ap-southeast-4** (per the model card). AWS advises
  calling `GetInferenceProfile` to verify destinations, and not relying on
  the prefix alone. Avoid `apac.` and `global.` if content must stay in
  Australia.
- Haiku 5.5 on bedrock-runtime is In-Region only in eu-west-2. Everywhere
  else it goes through a geo or global profile.

### 7b. Data use

- Bedrock doesn't store or log prompts or completions, doesn't use them to
  train any models, and doesn't share them with model providers.
  ([Data protection](https://docs.aws.amazon.com/bedrock/latest/userguide/data-protection.html))
- With cross-Region inference, data is stored in the source Region but
  processed in the destination Region (within the geography for geo
  profiles).
- **New in 2026: data-retention modes.** Set the account or Bedrock Project
  to `none`. Models that need retention, such as Claude Fable 5/5.1 and
  OpenAI's proprietary models, are then **blocked**, while Haiku, Sonnet,
  Nova, Titan and gpt-oss run with zero retention. Enforce it with an SCP.
  ([Data retention](https://docs.aws.amazon.com/bedrock/latest/userguide/data-retention.html),
  [Security blog](https://aws.amazon.com/blogs/security/enforce-zero-data-retention-on-amazon-bedrock-with-bedrock-projects-and-service-control-policies/))
  This meets "stays within AWS and not used for training".

### 7c. Pricing per million tokens (Sydney)

| Model | Input | Output | Batch | Notes |
| --- | --- | --- | --- | --- |
| **Claude Haiku 5.5** | $0.10 (list) / about $0.11 (`au.` geo) | $0.50 / about $0.55 | **Not supported on Bedrock** (per model card) | Prompts over 100k tokens cost 5x. New tokenizer uses about 30% more tokens than Haiku 4.5. Adaptive thinking is on by default, so **turn it off or use low effort** for summaries or output tokens grow. Cache reads $0.01. List price per [Claude docs](https://platform.claude.com/docs/en/models/haiku-5-5/overview). Geo +10% per third-party trackers; confirm on [Bedrock pricing](https://aws.amazon.com/bedrock/pricing/). |
| Claude Haiku 4.5 | about $1.10 (geo) | about $5.50 | Yes, through a CRIS profile, at 50% | 10x Haiku 5.5's price. Written off here at first, but it is the Haiku this account can use (7f) |
| Claude Sonnet 5.5 | $2 (list) | $10 | – | For occasional "deep" summaries only |
| **Nova Micro** (in-Region) | $0.037 | $0.148 | $0.0185 / $0.074 | Price list |
| **Nova Lite** (in-Region) | $0.063 | $0.252 | $0.0315 / $0.126 | Price list |
| Nova Pro (in-Region) | $0.84 | $3.36 | $0.42 / $1.68 | Price list |
| **Titan Text Embeddings V2** (in-Region) | **$0.026** | – | No batch in Sydney (not in the batch table) | 256, 512 or 1,024 dims. 8k-token input. |
| Cohere Embed v3 (in-Region) | about $0.10 (list; Marketplace) | – | – | Not in the Bedrock price file. Confirm. |

Batch support for Sydney comes from the
[batch-inference table](https://docs.aws.amazon.com/bedrock/latest/userguide/batch-inference-supported.html).
Nova Micro, Lite, Pro and Nova 2 Lite get batch through cross-Region
profiles. **From Sydney the only one for Nova is `apac.`**, so mail may leave
Australia: an option for the owner (corrected 2026-12-25). Claude Haiku 4.5, Sonnet 4.5/4.6 and Opus 4.5/4.6/5 do too.
**Haiku 5.5 and Titan Text V2 don't have batch in Sydney.** Batch is 50% off
(per the [2024 What's New](https://aws.amazon.com/about-aws/whats-new/2024/08/amazon-bedrock-fms-batch-inference-50-price)
and the price file). Bedrock also now has **Flex** service tiers for some
models (Nova Pro flex = the batch price), which halves cost without batch
jobs.

### 7d. Cost estimates (per account)

Assumptions:

- 500k messages at about 1,000 cleaned tokens each (bodies truncated and
  quoted text stripped).
- About 200k threads.
- Summaries per thread: input about 2.8k tokens (the thread's messages plus
  a 300-token prompt), output about 150 tokens.

**Backfill (one-off):**

| Item | Tokens | Haiku 5.5 (`au.`) | Nova Micro | Nova Micro batch | Nova Lite batch |
| --- | --- | --- | --- | --- | --- |
| Embeddings (Titan V2, one per message) | 0.5 B | **$13** | | | |
| Embeddings with chunking (about 1.5 tokens per token) | 0.75–1.5 B | $20–39 | | | |
| Thread summaries, input | about 0.56 B (Haiku 5.5: about 0.73 B with its tokenizer) | $80 | $21 | $10 | $18 |
| Thread summaries, output | about 30 M (about 39 M) | $21 | $4.4 | $2.2 | $3.8 |
| **Total, summaries + embeddings** | | **about $115** | **about $38** | **about $25** | **about $35** |

With Nova batch, mail may leave Australia (7c).

Options:

- Summarise only threads newer than N years, or summarise lazily on first
  open, and embed the summary instead of the body for old threads. That cuts
  the backfill by 5–10x.
- With Haiku 5.5, about $100 per account × tens of accounts is
  $1,000–2,000 one-off. Most users won't import 20 years, but the budget cap
  matters here.

**Steady state:** 300 messages a day = 9k messages a month.

- Embeddings: 9 M tokens = **$0.23/month**.
- Incremental thread summary per new message (previous summary plus the
  new message, about 1.5k tokens in and 200 out):
  - Haiku 5.5: 13.5 M × $0.11 + 1.8 M × $0.55 = **about $2.50/month**.
  - Nova Micro: about $0.75/month.
- Skipping summaries for bulk or notification mail roughly halves these.
- Query embeddings are negligible.
- Tens of accounts: **about $25–60/month of AI in total**, which scales
  with use.

### 7e. AI budget caps

1. **AWS Budgets with a "block Bedrock" action** (re:Invent 2026-12-01). When
   an account-level budget reaches 100%, Budgets updates an SCP to deny
   Bedrock inference until the next period. It needs AWS Organizations.
   Account level only.
   ([docs](https://docs.amazonaws.cn/cost-management/latest/userguide/budgets-action-block-bedrock.html))
2. **Bedrock Gateway** (gated preview): per user, role or group, with dollar
   and rate caps over daily or monthly windows. Not GA, so don't depend on it.
3. **App-level ledger (recommended in addition):** before each call, the
   step does an atomic DynamoDB `UpdateItem ADD tokens` with
   `ConditionExpression tokens < cap`, per account per month. Step Functions
   can do this without Lambda, and on failure it defers the work to a queue.
   This is the only way to get **per-account** caps and graceful
   degradation, such as skipping summaries while still indexing.
4. Bedrock service quotas (TPM and RPM) and per-principal cost allocation
   tags (April 2026) for visibility.

### 7f. Re-costed for Haiku 4.5 (2026-12-25)

Haiku 5.5 isn't available to this account for the foreseeable future
([spike status](../spikes/SEARCH-SPIKE-STATUS.md)), so this planned on Haiku 4.5
(since [ruled out](../spikes/SUMMARY-SPIKE.md#what-the-owner-decided-2026-12-25) for summaries). These
are **estimates**: 7d's token counts at 7c's prices, not measurements. Haiku 5.5 is
listed for the account, but its tokens-a-minute quota is still 0 (checked
2026-12-25).

**What has been measured** is the previous system (jmap), which already summarises
the owner's mail with Haiku 4.5: one summary for each email, not each thread, of at
most about 256 characters. From CloudWatch, 2026-02-08 to 2026-12-25:

| | jmap, measured, per email | Assumed here, per thread |
| --- | --- | --- |
| Calls | 16,195 | 200,000 (import) |
| Tokens in, average | about 1,180 | 2,800 (import), 1,500 (each new message) |
| Tokens out, average | about 20 | 150 (import), 200 (each new message) |

That is about $2 a month ($2.61 in November), worked out at list price and not
taken from a bill. A rise in calls on 22 to 24 December is unexplained. When this was
written, neither Nova model had been tried, nor any model on whole threads;
[spike 9](../spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26) has since done both.

**Import, one-off:** 200k threads × 2,800 tokens in = 560M, and × 150 out = 30M.
These are 7d's counts before the 30% it adds for Haiku 5.5's tokenizer.

| Model | Input | Output | Total |
| --- | --- | --- | --- |
| Haiku 5.5, as in 7d | 730M × $0.11 = $80 | 39M × $0.55 = $21 | about $100 |
| **Haiku 4.5** | 560M × $1.10 = $616 | 30M × $5.50 = $165 | **about $780** |
| Haiku 4.5, batch (half price) | $308 | $82.50 | about $390 |
| Nova Lite | 560M × $0.063 = $35 | 30M × $0.252 = $7.60 | about $43 |
| Nova Lite, batch | $18 | $3.80 | about $21 |
| Nova Micro | 560M × $0.037 = $21 | 30M × $0.148 = $4.40 | about $25 |
| Nova Micro, batch | $10 | $2.20 | about $13 |

**At 40 tokens out**, for the one-sentence summaries the owner chose on 2026-12-25: the
import is 560M in and 200k × 40 = 8M out, and a month is 13.5M in and 9,000 × 40 = 0.36M
out. The tables above and below keep the first, longer assumption. The last four models
were added the same day, at the price list's rates. Nano and Qwen are listed under the
`mantle` endpoint, and are assumed to cost the same on the ordinary runtime.

| Model | $ per million, in / out | Import | Each month |
| --- | --- | --- | --- |
| **Haiku 4.5** | 1.10 / 5.50 | $616 + $44 = **about $660** | $14.85 + $1.98 = **about $17** |
| Nova Lite | 0.063 / 0.252 | $35.28 + $2.02 = about $37 | $0.85 + $0.09 = about $0.94 |
| Nova Micro | 0.037 / 0.148 | $20.72 + $1.18 = about $22 | $0.50 + $0.05 = about $0.55 |
| Nemotron Nano 3 30B | 0.062 / 0.247 | $34.72 + $1.98 = about $37 | $0.84 + $0.09 = about $0.93 |
| GPT-6 Luna (US), in reserve | 0.11 / 0.55 | $61.60 + $4.40 = about $66 | $1.49 + $0.20 = about $1.68 |
| Nemotron Super 3 120B | 0.15 / 0.67 | $84 + $5.36 = about $89 | $2.03 + $0.24 = about $2.27 |
| Qwen3 Next 80B | 0.144 / 1.236 | $80.64 + $9.89 = about $91 | $1.94 + $0.44 = about $2.39 |

Half-price batch would make the import about $330 on Haiku 4.5, $19 on Nova Lite, $18 on
Nemotron Nano or $11 on Nova Micro.

**Short summaries alone don't fix the import cost**, because input dominates. At
jmap's 20 tokens out, Haiku 4.5 would still cost $616 + (4M × $5.50 = $22) =
**about $638**.

Summarising only recent threads, or on first open, cuts any of these by 5 to 10
times (7d): about $80 to $160 on Haiku 4.5.

**Each month, per account:** 9,000 messages × 1,500 tokens in = 13.5M, and × 200
out = 1.8M.

| Model | Working | Total |
| --- | --- | --- |
| Haiku 5.5, as in 7d | 13.5M × $0.11 + 1.8M × $0.55 | about $2.50 |
| **Haiku 4.5** | 13.5M × $1.10 = $14.85, plus 1.8M × $5.50 = $9.90 | **about $25** |
| Nova Lite | 13.5M × $0.063 + 1.8M × $0.252 | about $1.30 |
| Nova Micro | 13.5M × $0.037 + 1.8M × $0.148 | about $0.77 |

Skipping bulk mail roughly halves each. With embeddings ($0.23 an account), ten
accounts come to about **$125 to $250 a month** on Haiku 4.5, or $6 to $10 on
Nova Micro. (7d's monthly Haiku 5.5 figure left out the extra 30% of tokens.)

**Where each may run:** Nova Micro and Lite, both Nemotrons and Qwen3 Next are offered in
Sydney itself.
Haiku 4.5 is offered through the `au.` profile, which stays in Sydney and
Melbourne. Batch in Sydney itself is offered for Nemotron Nano (half price) and Qwen3 Next (price
not checked). Nova batch, at half price, uses the `apac.` profile, so mail may leave
Australia: an option for the owner. It may not work here: the organisation blocks five of
the profile's Regions, and AWS says a profile fails if any is blocked, unless the policy
exempts it (not tested).
Haiku 4.5's batch goes through a cross-Region profile (7c); confirm that `au.` is
accepted.
Batch jobs can take a day, so batch suits the import and not live mail. This
account can use both Nova models, at 200 requests and 200,000 tokens a minute each
(checked 2026-12-25), so this import would take about 47 hours at best on Nova. Nemotron and
Qwen have 100M tokens a minute. The comparison of
the models is in [SUMMARY-SPIKE.md](../spikes/SUMMARY-SPIKE.md).

**Outside Australia, compared on 2026-12-25:** GPT-6 Luna through the `us.` profile was
in reserve, and wasn't needed. AWS
keeps its flagged traffic for up to 30 days, against our 7-day "gone for good" rule, and a
retention setting of `none` may block it (7b; untested). Its `global.` profile is a little cheaper (about
$60 and $1.53), but the organisation's policy may block some of its destinations. Nova 2
Lite (about $200 an import), Haiku 4.5 through `global.` (9% cheaper) and Haiku 5.5 (no
quota, global included) weren't added.

**Embeddings:** the spike projected about $7 to embed and load 500k messages,
against $13 for embedding alone in 7d. See
[SEARCH-DESIGN.md](../SEARCH-DESIGN.md#what-was-measured).

## 8. Step Functions → Bedrock without Lambda

- **Optimised integration** `arn:aws:states:::bedrock:invokeModel`. The
  `Body` holds up to 256 KiB inline, or `Input`/`Output` can point at S3 for
  bigger payloads. Works with inference-profile ARNs, and so with `au.`
  profiles. There's also an optimised `createModelCustomizationJob.sync`.
  ([docs](https://docs.aws.amazon.com/step-functions/latest/dg/connect-bedrock.html))
- **Batch** (`CreateModelInvocationJob`) has no optimised integration. Use
  the AWS SDK integration `aws-sdk:bedrock:createModelInvocationJob` and poll,
  or EventBridge job-state events.
- **SDK integrations added in March 2026** (28 services, more than 1,100
  actions) include **S3 Vectors** (`PutVectors`, `QueryVectors`,
  `DeleteVectors`).
  ([What's New 2026-03](https://aws.amazon.com/about-aws/whats-new/2026/03/aws-step-functions-sdk-integrations))
  Watch that embeddings are passed as float32, and the 256 KiB state
  payload limit, which a 1,024-float JSON array easily fits.
- So **DynamoDB Stream → EventBridge Pipes → Express Step Functions → Bedrock
  (Titan embed and Haiku summary) → S3 Vectors PutVectors + DynamoDB update**
  needs no Lambda. Lambda is still useful for MIME parsing, text cleaning
  and highlighting.
- The thread-summary prompt needs the thread's text. Step Functions can
  `GetObject` through the SDK integration, but string assembly in JSONata is
  limited. A small Lambda to "build the prompt" is pragmatic.
- Express workflows cost about $1 per million requests plus duration, which
  is negligible. Standard workflows cost $25 per million state transitions,
  so use Standard only for the backfill orchestrator with Distributed Map.

---

## Candidate search + AI stacks

### Stack A: "S3-native, zero standing" (recommended to explore first)

- **Exact filters and listing:** DynamoDB (on-demand, GSIs).
- **Text and semantic search:** **S3 Vectors `ENHANCED` index per account**,
  with hybrid BM25 + vector, metadata pre-filters (type, from and to
  addresses, date, label hints) and a `threadId` stored for grouping.
  Optionally a second index per account of thread-summary vectors for
  "results as threads".
- **Highlighting:** done in the API layer from the returned text.
- **Mutable state:** labels, read and flagged are re-checked against
  DynamoDB.
- **AI:** Titan Text Embeddings V2 (in-Region, 512 or 1,024 dims) and
  **Claude Haiku 5.5 through `au.`** for summaries, with thinking off or low
  effort. Nova Micro or Lite in-Region is a fallback or cheaper tier.
- **Orchestration:** Pipes → Express Step Functions, calling Bedrock and S3
  Vectors directly.
- **Delete:** `DeleteVectors` plus a DynamoDB delete plus S3 delete. All
  immediate, with no merge purge.
- **Cost:**
  - Standing: about **$0**.
  - Per account per month: S3 Vectors about $0.35, DynamoDB a few dollars,
    AI about $2.50.
  - Backfill per account: about $115 (Haiku 5.5, full) or about $25–35
    (Nova batch, or summarising only recent threads).
- **Risks:**
  - BM25 quality and query syntax (no phrases or highlighting).
  - Write amplification on label changes if labels are stored in vectors.
  - Exact-only queries need DynamoDB access-pattern design.
  - The full-text feature is only 5 weeks old.

### Stack B: "Postgres for everything, paused when idle"

- **Search and data:** Aurora PostgreSQL Serverless v2 (min 0 ACU), with
  tsvector, GIN, `ts_headline`, pgvector HNSW (`halfvec`, 512 dims) and SQL
  filters. Accessed through the **Data API** from Step Functions and the API.
- **AI:** as in Stack A.
- **Intake:** write-behind queue flushed every 15–60 minutes so the cluster
  can pause.
- **Delete:** a transactional cascade. The easiest delete story of all.
- **Cost:**
  - About **$75–150/month** for tens of accounts: a 0.5–2 ACU floor while
    awake, 8+ ACU bursts for vector search, and $11–18 of storage.
  - About $15–30/month for a single user with batched writes, but with
    about 15 s cold searches.
- **Risks:** misses the cost target and the cold-start latency target at
  multi-account scale. HNSW RAM sizing.

### Stack C: "Full OpenSearch, scaled to zero"

- **Search:** OpenSearch Serverless NextGen collection group (min 0 OCU),
  one index per account or an `accountId`-routed shared index. Full
  highlighting, hybrid, sorting and aggregations, so it can serve
  exact-filter views too (DynamoDB stays the source of truth).
- **Indexing:** pushed from Step Functions in **batches** (hourly, say) to
  let indexing OCUs sleep.
- **AI:** as in Stack A. Optionally the OpenSearch neural plugin with
  Bedrock connectors, but that's more moving parts.
- **Cost:** about **$40–60/month** with batched indexing and light search.
  About $200+/month if indexing trickles. About $410/month if kept warm.
- **Risks:** 10–30 s first-search latency after 10 minutes idle (which will
  be most searches for a personal inbox), an over-budget standing pattern,
  and "results within minutes" coupled to the batch interval.

### Fallback: Stack A′ "self-managed full text"

Swap S3 Vectors full-text for **per-account Tantivy segments on S3** (with
highlighting and phrases) queried by an ARM Rust Lambda, keeping S3 Vectors
for semantic search. Or use **LanceDB** for both. Standing cost is still
about $0, plus Lambda-per-search. Adopt it only if S3 Vectors BM25 proves
inadequate.

### Rough monthly totals: search + AI (tens of accounts, steady state)

| Stack | Standing (idle) | Typical month (about 10 active accounts) | Search latency |
| --- | --- | --- | --- |
| A: DynamoDB + S3 Vectors + Bedrock | about $0 | about $5 search/storage + about $25 AI = **about $30** (about $3–5 for a single user) | About 100 ms – 1 s |
| B: Aurora SV2 + Bedrock | $0 if truly idle, but it rarely is | **about $100–175** | About 50–300 ms warm, about 15 s cold |
| C: OpenSearch NextGen + Bedrock | about $0 + storage | **about $65–85** | About 0.5 s warm, 10–30 s cold |

The single-user figures are what matter against the "$10–20/month" target.
Only Stack A fits comfortably.

## Open questions to verify before choosing

1. S3 Vectors full-text: phrase and boolean support, English stemming
   quality, latency on 500k-doc indexes, and whether filters combine with
   `queryTexts` (they're documented for vector queries; the API accepts
   both). A quick spike is worth it.
2. Whether `PutVectors` with an existing key fully replaces the vector and
   its metadata (assumed yes).
3. Haiku 5.5 `au.` per-token price on the Bedrock pricing page (assumed +10%
   over list).
4. OpenSearch NextGen: confirm Sydney availability and what a "worker" is in
   OCUs.
5. Titan V2 vs Cohere Embed v3 Multilingual retrieval quality for mixed-
   language mail.
