# 05 — Aurora DSQL: DPU cost and PITR retention

Researched 2026-12-21 from documentation and price files only. No AWS resources
were created and no account calls were made.

> **Import totals superseded (2026-12-25).** The totals in "Effect on the import
> estimate" below include summaries at Haiku 5.5's price, which this account can't
> use. C's import is now given as about $26–42 before summaries: see
> [the candidates' costs](../ARCHITECTURE-CANDIDATES.md#cost-is-level-c-pays-a-few-dollars-more-for-storage).
> The DSQL figures themselves stand.

## Answers in brief

- **Q1 (cost).** The way DPUs are metered is now **published as formulas**, and two
  independent sets of measurements match those formulas. Write DPU is a fixed rate
  per byte written, and bytes written is roughly the bytes stored. A defensible
  estimate is therefore possible without a spike:
  - **Normal month:** about **30k–200k DPU**, so about **$0–1** after the 100k free
    DPU. Candidate C assumed ~$5.40.
  - **Bulk import:** about **$1–5 of DPU per account**. Candidate C assumed ~$13.50
    (1.5M DPU), and research 04 assumed ~$135 for all 5M messages.
  - The "ten times either way" uncertainty **narrows to about 2–3x**, and DPU stops
    being a cost risk that should affect the decision.
  - **Confidence: medium-high.** A spike is still worth doing to confirm bytes per
    message, but not to find out the order of magnitude.
- **Q2 (PITR).** The recovery period **can be configured from 1 to 35 days**, so 7
  days is supported. Setting it to 0 turns PITR off. Lowering it **moves the earliest
  recoverable time forward straight away**. A deleted cluster is kept for
  deletion time plus the recovery period, and you can shorten that.
  - AWS Backup for DSQL makes **full snapshot backups only** (no continuous or
    incremental backups) on your own schedule and retention. It isn't needed for a
    7-day horizon, and at 7 daily copies it would cost about 8x more than PITR.
  - **Confidence: high.**

## Sources

| Source | Date |
|---|---|
| [DSQL User Guide: How billing works](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/billing-metering.html) | fetched 2026-12-21; covers PITR and audit DPU, so updated on or after 2026-12-10 |
| [DSQL User Guide: Point-in-time recovery](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/point-in-time-recovery.html) | fetched 2026-12-21 |
| [DSQL User Guide: Using AWS Backup](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/aws-backup.html) | fetched 2026-12-21 |
| [AWS Backup: Feature availability](https://docs.aws.amazon.com/aws-backup/latest/devguide/backup-feature-availability.html) (DSQL row) | fetched 2026-12-21 |
| [Aurora DSQL pricing page](https://aws.amazon.com/rds/aurora/dsql/pricing/) | fetched 2026-12-21; no effective date shown |
| AWS Price List API, `AuroraDSQL` offer for ap-southeast-2 | publicationDate 2026-12-10T23:50:33Z |
| AWS Price List API, `AWSBackup` offer for ap-southeast-2 | publicationDate 2026-12-18T23:37:58Z |
| What's New: "Amazon Aurora DSQL now supports point-in-time recovery" (`/about-aws/whats-new/2026/12/aurora-dsql-point-in-time-recovery/`), 1–35 day window, off by default | 2026-12-10 (seen through aggregators dated 2026-12-10/11; the page itself wasn't fetched) |
| [Marc Bowes, "Aurora DSQL: How to spend a dollar"](https://marc-bowes.com/dsql-how-to-spend-a-dollar.html), measured CloudWatch DPU for a 12.5M-row load (author is on the DSQL team) | measurements dated 2025-06-01/02 |
| [Luca Agostini, "DynamoDB vs Aurora DSQL: latency and costs"](https://dev.to/lucaagostini/dynamodb-vs-aurora-dsql-latency-and-costs-of-a-serverless-workload-1ie2), measured DPU per put and get, 10 KB rows | posted Dec 20 (price list dated 2026-11-30, so 2026-12-20) |

### Sydney prices (Price List, 2026-12-10 and 2026-12-18)

| Item | Price |
|---|---|
| DPU | $9.00 per million (first 100k DPU a month free) |
| Storage | $0.36/GB-month (first 1 GB free) |
| PITR storage | $0.11/GB-month (not covered by the free tier) |
| PITR restore | $0.022/GB |
| AWS Backup, DSQL warm storage | $0.12/GB-month |
| AWS Backup, DSQL cold storage | $0.036/GB-month |
| AWS Backup, restore from warm | $0.024/GB |
| AWS Backup, logically air-gapped vault (warm) | $0.138/GB-month |

---

## Q1 — How DPUs are metered

From the billing page of the user guide:

```text
Total DPU = ComputeDPU + ReadDPU + WriteDPU (+ MultiRegionWrite, Stream, Audit when used)

ComputeDPU = CPU-seconds of query processing (summed across parallel work; includes planning)
WriteDPU   = max(Σ max(row_bytes, 128), 1024) × 0.00004883      ≈ 0.05 DPU per KB ≈ 51.2 DPU per MiB
ReadDPU    = max(Σ per-partition max(bytes, 128), 2048) × 0.00000183105   ≈ 1.9 DPU per MiB
```

- **Rows and indexes.** Each row written to the base table **and to every secondary
  index** counts on its own, with a floor of 128 bytes. So each extra index adds at
  least 128 B × 0.00004883 = **0.00625 DPU** to every row write that touches it.
- **Write minimum.** A transaction that writes anything is billed for at least
  1,024 bytes, which is **0.05 WriteDPU**.
- **Read minimum.** A transaction that reads is billed for at least 2,048 bytes, which
  is **0.00375 ReadDPU**. Each storage partition read is billed for at least 128 B.
- **Uniqueness checks.** Writes also incur reads, because DSQL reads the primary key
  index to check uniqueness.
- **Filtered rows.** Rows that are scanned and then filtered out are still billed.
- **Failed work.** Work done by aborted transactions, including OCC (optimistic
  concurrency) losers, is billed.
- **Background work.** The CloudWatch figures include background work (asynchronous
  ANALYZE, compaction) and BEGIN/COMMIT overhead. AWS doesn't put a number on these.
- **Measuring.** `EXPLAIN ANALYZE VERBOSE` prints a "Statement DPU Estimate"
  (Compute, Read and Write, with the transaction minimums). AWS says to use it as a
  rough guide only, not for billing.
- **Worked examples in the docs (us-east-1).**
  - Point read: 0.00675 DPU (3 ms of compute).
  - Single 100-byte insert: 0.062 DPU, mostly the 0.05 write minimum.
  - 100-row insert in one statement: 0.709 DPU, of which write is 0.625 and compute
    is 0.08.

### The formulas match published measurements

- **Agostini (10 KB row).** Measured a put at 0.504 write, 0.004 read and 0.007
  compute. The formula gives 10,240 × 0.00004883 = 0.500 write. Measured a get at
  0.019 read; the formula gives 10,240 × 1.83e-6 = 0.01875.
- **Bowes (12.5M rows in 1,000-row transactions).** Measured about 6.25 write DPU per
  transaction, which is about 128 B per row: the row floor. About 140 rows per total
  DPU. **Compute was about 8% of the total, and read about 4%.**
- **Conclusion.** For write-heavy work, DPU ≈ bytes written × 0.05 per KB, plus less
  than 10–20% for compute. The figures that could have been out by 10x are pinned
  down.

### The key link: write DPU follows storage

Bytes written for a new message (the row plus its index entries) is about the same
as the bytes that message adds to storage. Candidate C assumes **about 5 KB stored
per message including indexes**, so an insert costs **about 0.25 WriteDPU**.

For import DPU to be 10x higher than this, each message would have to write about
50 KB. In that case storage would also be 10x larger (about 250 GB, or about $90 a
month), and that would be the bigger problem. The only other ways to get more write
DPU than storage are:

- **Update churn.** Thread, label_count, thread_label and account_state rows are
  rewritten on every message.
- **Extra index entries.** Each costs at least 128 B.

Both are bounded, and both are counted below.

### Assumptions: rows and bytes per intake transaction (candidate C schema)

The design runs one transaction per live message. All of these are estimates.

| Item | Row-writes | Billed bytes (low–high) |
|---|---|---|
| `message` row (subject, preview, IDs) plus about 4 secondary index entries (dedup unique, thread, received_at, modseq) | 5 | 1,000–2,000 |
| `email_detail` (MIME summary, header refs; full headers in S3) | 1 | 300–1,500 |
| `message_address` about 3 rows, plus a reverse index on address | 6 | 770–1,200 |
| `email_ref`: own Message-ID plus about 1 placeholder | 2 | 260–400 |
| `thread` row rewrite plus 2 index entries (last_message_at, norm_subject) | 3 | 500–900 |
| `thread_label` re-key (delete plus insert) × 1–2 labels; `label_count` × 1–2 | 4–8 | 512–1,200 |
| `person`/`address` new rows (mostly already there, so `DO NOTHING`) | 0–2 | 0–400 |
| `change_log` 2–3 rows, `account_state`, `outbox` | 4–5 | 640–1,000 |
| **Total** | **25–32** | **about 4–8.6 KB, so 0.20–0.42 WriteDPU** |

- **Reads:** 20–40 point lookups across partitions at 128 B or more each, so about
  5–15 KB, or **0.01–0.03 ReadDPU**.
- **Compute:** 10–20 statements at about 3–10 ms each, so **0.03–0.2 ComputeDPU**.
  This is the softest number. PL/pgSQL triggers would raise it.
- **Later steps:** enrich and outbox completion add one more small transaction of
  **0.06–0.15 DPU** (the 0.05 write minimum plus a little).
- **Per live message:** **about 0.3–0.8 DPU** (a mid estimate is about 0.5).

### (a) Normal month: 10 accounts, 3k messages a day, 300k API calls

| Component | Low | High |
|---|---|---|
| Intake plus enrich, 90k messages × 0.3–0.8 | 27k | 72k |
| API reads: 300k calls × 0.01–0.08 (membership check plus list, changes or point reads; a list page of 50 threads is about 20–40 KB, which is 0.04–0.08 read plus compute) | 3k | 24k |
| API writes: about 10% of calls (flags, labels, moves) × 0.07–0.4 | 2k | 12k |
| Search final SQL step: about 10% of calls × 0.05–0.15 (unnest of 100 IDs, joined) | 1.5k | 4.5k |
| Maintenance sweeper every 5 minutes (8.6k runs × about 0.007–0.06), compaction, background ANALYZE, OCC retries (+10–30%) | 3k | 30k |
| **Total DPU** | **about 37k** | **about 143k** |
| **Cost after 100k free** | **$0** | **about $0.40** |

- **Pessimistic case.** Even at 3x the high case (about 430k DPU), the cost is
  about **$3**. So the DPU line is **$0–3**, not $5.40.
- **Earlier assumption.** C's "about 1.5M reads × 0.3 DPU" is about 10x the
  formula's figure for typical small reads.
- **Storage and PITR don't change.** With a 7-day window, PITR storage is cluster
  size plus writes in the window. That adds about 21k messages × about 6 KB, which is
  roughly 0.15 GB.
- **Effect on candidate C's normal month.** It moves from **about $29–33 to about
  $24–30** before AI. That is about the same as A and D, still with about $3 more of
  storage than DynamoDB. Idle cost (about $21) doesn't change, because idle is
  storage.

### (b) Bulk import: 500k messages per account, about 50 per transaction

Batching spreads the minimums and some of the churn over the batch. One thread or
label row can be touched several times in a batch.

- **Assumption: one charge per row per transaction.** This assumes DSQL bills the
  row version written at commit, so repeated updates to the same row inside a
  transaction are charged once. **The docs don't say this.** In the worst case each
  UPDATE is billed, and the high end below covers that.
- **Per message:**
  - New rows and indexes: about 4–8 KB, so 0.2–0.4 write.
  - Thread, label and change-log churn spread over the batch: 0.02–0.1.
  - Reads (reference and address lookups): 0.005–0.02.
  - Compute: 0.01–0.05. Bowes saw about 0.0006 compute per simple row; ours has more
    logic.
  - **Total about 0.24–0.57 DPU.**
- **OCC retries.** Import transactions that lose to live ones and are retried add
  +10–30%.
- **Per account:** 500k × 0.26–0.74 = **about 130k–370k DPU, or about $1.20–3.30**.
  Allowing for C's 5 KB per message being low (say 10 KB per message with full
  headers kept in the database) gives **about $5**.
- **Where 10x would come from.** It needs about 3 DPU per message, which means about
  60 KB written per message. That happens only if bodies or header JSON are stored in
  DSQL. The design keeps those in S3.
- **Effect on the import estimate.** C's DSQL import line falls from **about $13.50
  to about $1–5**. The lazy-summaries import total falls from **about $45–70 to about
  $36–62**, about the same as A (about $35–60). Full summaries become about
  $125–155.
- **Free tier.** Each AWS account gets 100k DPU free a month, and it can absorb part
  of one import.

### Does the earlier claim hold?

| Earlier claim | Verdict |
|---|---|
| Normal month about $29–33 before AI | **Changes slightly, to about $24–30.** DPU was overestimated about 5–10x. The figure now depends almost entirely on storage. |
| Import about $45–70 (lazy) | **Narrows to about $36–62**, the same band as A, B and D. |
| "Could be out by ten times either way" | **No longer holds.** The formula is published and matches measurements. Remaining uncertainty is about 2–3x on a line worth $1–5. |
| Research 04's "about $135 import for 5M messages" (about 3 DPU per message) | **About 5–10x too high** for this schema. |

### What still needs measurement (a small spike, not a cost risk)

- Real bytes per message including indexes, which settles both storage, the larger
  cost, and write DPU.
- Compute DPU of the full intake transaction, especially if triggers or PL/pgSQL are
  used.
- Whether repeated updates to one row in a transaction are billed once or per
  statement.
- The real OCC retry rate when import runs alongside live intake.
- One `EXPLAIN ANALYZE VERBOSE` pass, plus the CloudWatch `TotalDPU` for a
  1,000-message import, would settle all of these.

---

## Q2 — PITR retention and DSQL backup

### Native PITR (launched 2026-12-10)

- **Recovery period:** `recoveryPeriodInDays`, **1 to 35**, and **0 turns PITR off**.
  It is off by default. It can be set when the cluster is created
  (`aws dsql create-cluster --recovery-period-in-days 7` is the docs' own example) or
  changed later with `update-cluster`. It needs the
  `dsql:UpdateClusterRecoveryConfiguration` permission. A resource policy can deny
  that permission, to lock the setting.
- **How it works:** continuous backup of every change. You can restore to any
  nanosecond (with `timespec`) or millisecond (with `timestamp`) in the window.
  A restore always creates a **new cluster** with a new endpoint. A restore chain is
  limited to 25 successive restores.
- **Lowering the period:** "the earliest recoverable time moves forward right away".
  Older points are gone even if you raise the period again. Billing keeps only
  writes inside the new window.
- **Deleted clusters:**
  - A deleted cluster is kept in `DELETED` until **deletion time + recovery period**.
    You can restore it during that time, and only PITR storage is billed.
  - You can lower the period, or set it to 0, on a deleted cluster. Setting 0 deletes
    it for good straight away.
  - If PITR is off when the cluster is deleted, it is deleted for good immediately.
- **Cost:**
  - PITR storage = cluster size + writes in the window, at $0.11/GB-month in Sydney,
    measured hourly. Charges stop within an hour of turning PITR off.
  - A restore costs $0.022/GB and is billed only when it succeeds.
  - **The price per GB doesn't depend on the window.** A shorter window only cuts the
    incremental part.
- **Encryption keys:** a restored cluster shares data keys with its source. This
  matters for revoking a customer managed KMS key, and for any shredding design.
- **Effect on candidate C:** **set `recoveryPeriodInDays = 7`.** DSQL then meets the
  7-day "gone for good" horizon the same way DynamoDB does.
  - Data deleted from the live cluster can't be restored after 7 days.
  - Whole-cluster deletion is also gone 7 days later.
  - The "PITR may be fixed at 35 days" caveat in ARCHITECTURE-CANDIDATES.md and in
    C §Backup should be removed. C's "35 days" text becomes "7 days (configurable
    1–35)".

### AWS Backup for DSQL

- **What it does:** full cluster backups, on demand or on a schedule, with retention
  rules and lifecycle to cold storage. It supports cross-Region and cross-account
  copy, Vault Lock (WORM), and logically air-gapped vaults.
- **What it doesn't do:** the feature table says **no incremental backups, no
  continuous backup or PITR**, no item-level restore and no restore testing.
- **Restore:** always to a new cluster with default settings. You have to set PITR on
  the restored cluster yourself.
- **Retention:** set per backup plan rule, for example 7 days. You can also delete
  recovery points by hand, unless Vault Lock is in compliance mode.
- **Cost (Sydney):** $0.12/GB-month warm. Each backup is full, so daily backups kept
  for 7 days of a 25 GB cluster hold about 175 GB, or **about $21 a month**. Native
  PITR at 7 days costs **about $2.75**.
- **When to use it:** only for longer-term or off-account copies. It isn't needed for
  the 7-day horizon, and **any AWS Backup copies extend the deletion horizon to their
  retention**, so leave them off or keep them at 7 days or less.

### If 7 days hadn't been possible

This no longer applies; it is listed for completeness. The options would have been:

- Turn PITR off and use AWS Backup daily snapshots kept for 7 days. That gives a
  coarser RPO (up to 24 hours) and costs more.
- Accept 35 days and state it as the horizon.

Neither is needed.

### Confidence

- **Q2: high.** The DSQL user guide states the 1–35 range and the CLI flag explicitly,
  and the What's New summaries agree.
- **Q1: medium-high on the order of magnitude, medium on the exact figures.** The
  formulas are official and two measurements match them. The bytes per message and
  the compute assumptions above are my own estimates.
