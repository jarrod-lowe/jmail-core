# Candidate <letter>: <name>

All candidates use this exact section structure so they can be compared side by side.
Keep it at the level of a *general architecture option* (a few pages), not a detailed design.
Name concrete AWS services. Prefer the facts in the research notes; if you check something new on the web, cite it with a date.

## One-line pitch

## Philosophy and when you'd pick it

## Diagram

A Mermaid `flowchart LR` showing: sources (ses-mail queue, RSS scheduler), intake pipeline, stores, search/AI, API layer, push, clients, auth. Keep to ~25 nodes.

## Components by concern

A table or short subsection for each: Intake & idempotency · Raw/file storage · Metadata store & data model sketch (key entities: Message core + type detail, Thread, Label, Person/Address, Account, Change log) · Threading (incl. out-of-order arrival; room for move/merge/split) · People · Search (exact filters + full text + semantic; highlighting gap) · AI summaries & budget cap · Client API (one call per screen, bulk ops, startup call, versioning, errors) · Catch-up sync & live updates · Auth (people + trusted processes, per-account checks, invite-only) · Background work, retries & DLQs · Delete/trash/retention & hard delete of derived data · Backup, PITR, export · Observability · Feature extensibility (new message type, new feature without touching core) · IaC, environments & CI

## Lambda inventory

List every Lambda (name, language, why it can't be a direct integration). Recommend a language/runtime for this candidate and say why.

## Cost estimate

Standing (idle) cost per month and normal-use per month at: 10 accounts, 5M messages, 500 GB blobs, 3k messages/day. Plus one-off bulk Gmail import per account. Itemise briefly.

## Responsiveness

Expected latency for startup, open thread, typical call, search, intake-to-visible; cold-start exposure.

## How it fares against the concept

Bullet list of the concept's key requirements → ✅ / ⚠️ / ❌ with one-line reason. Include at least: idempotent intake, never lose a message, delta catch-up, live updates <seconds, mixed-type threads, move/merge/split later, hard delete, export, strict account isolation, zero-downtime schema change, one-person maintainability, test-first ease, real test env deployable from laptop, region-portable.

## Strengths

## Weaknesses and risks

## Open questions / spikes to run before choosing

## What carries over from the previous attempt
