# Decisions from the human (2026-12-21)

> **Later decisions (to 2026-12-26) override some of these:**
>
> - **D4 is settled:** S3 Vectors is the search engine, and E isn't the fallback.
>   See [SEARCH-DESIGN.md](../SEARCH-DESIGN.md).
> - **D3 needs the owner's reconfirmation:** it was made at Haiku 5.5's price, and
>   this account can't use Haiku 5.5. On the model chosen since, it is about $37 an
>   account. See
>   [Summaries now dominate the cost](../ARCHITECTURE-CANDIDATES.md#summaries-now-dominate-the-cost).
> - E1 is done, and E4 was answered from documentation.
> - **Spikes 3, 5 and 7 are no longer spikes** (2026-12-25): they became
>   [checks for the build](../ARCHITECTURE-CANDIDATES.md#checks-for-the-build).
> - **The summary model is Nemotron Nano 3 30B**, with Nova Lite as the backup
>   ([2026-12-26](../spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)).

- Output: a published artifact page (diagrams + comparison matrix) AND a Markdown copy at docs/design/ARCHITECTURE-CANDIDATES.md.
- Language/runtime: open per candidate.
- Candidates: 4-5, broadly different, may include a riskier/unconventional one.
- Shortlist approved for design: A (Managed integrations: AppSync GraphQL + DynamoDB + S3 Vectors, minimal Lambda), B (Own HTTP protocol: CloudFront + HTTP API/one coarse Lambda + DynamoDB + AppSync Events push), C (Relational core: Aurora DSQL + outbox + S3 Vectors), D (Event-sourced: per-account append-only log, rebuildable projections).
- E (per-account SQLite/Tantivy index files on S3) dropped as a candidate; mention only as a search fallback if S3 Vectors full-text falls short.
- Ruled out (to list with reasons): Aurora Serverless v2, OpenSearch Serverless (classic + NextGen), managed OpenSearch, DynamoDB->OpenSearch zero-ETL, Bedrock Knowledge Bases, API Gateway WebSocket, IoT Core.

## Decisions on the candidates doc (2026-12-21)

- D2 accepted: 7-day "gone for good" horizon. ses-mail-owned data (its bucket) is out of scope for now.
- D3: summarise imported history up front for now (no extra code); a lazy summariser can be added later if wanted.
- D4: S3 Vectors bet decided by the search experiment (E1).
- D5: A's signed-cookie window is acceptable if stated.
- E1: wanted, but within practical cost/time/complexity. Asked how many messages are in the jmap system now.
- E2 (cold start): postponed until we know whether DynamoDB has a problem that needs resolving.
- E4 (DSQL cost / PITR window): answer by doc research if possible; otherwise postpone until we know it would solve a real problem.

## Search spike decisions (2026-12-21)

- The spike judges S3 Vectors against fixed pass marks only; no SQLite FTS5 comparison.
- Queries are generated (known-item) and model-judged; human review is optional.
- M8 judges S3 Vectors loading only; embedding time/cost is an import-planning figure.
- The spike runs in the ses-mail AWS account (where the old JMAP test data lives); the Haiku 5.5 `au.` token quota increase was requested there.
