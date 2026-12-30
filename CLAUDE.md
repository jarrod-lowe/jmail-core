# Working rules

Start with [README.md](README.md) for what this is, its status and the reading order.

## Privacy

- **This repo is public.** Never commit personal mail or anything derived from it that
  could identify it, profile or SSO names, email addresses or
  credentials. Aggregates (counts, rates, times, costs) are fine.
- **AWS account IDs may appear only where rdk puts them:** its deployment files, what it generates, and its
  pipeline's logs. They can't be hidden in a public repo that deploys (the owner, 2026-12-27), so nothing may
  depend on them being secret. Don't write them anywhere else.
- **Never read personal mail into a conversation:** no bodies, subjects, addresses,
  search queries made from mail, or model replies about it. Work with aggregates only.
  Mask 12-digit account IDs in anything shown.
- **Prefer Australia for personal mail** (in-Region models or `au.` profiles). Going
  outside is fine when there's a real need: say why, and ask the owner first. What is
  already approved is in [CONCEPT.md](docs/design/CONCEPT.md#region).

## AWS

- **Get the owner's explicit approval before anything that writes or spends:** AWS
  writes, `terraform apply`, starting builds, and Bedrock calls. Reading status is fine.
- Email summaries use Nemotron Nano 3 30B (Nova Lite is the backup). For other AI work, plan
  on Claude Haiku 4.5. Haiku 5.5 isn't available to this account.

## Design

- **Never use another repo's storage directly** (tables, buckets, indexes, parameters). Go through an
  entry point its owner provides, so nobody depends on how it is stored. A short-lived link from the
  owner's endpoint is fine, and so is reading an address the owner publishes in SSM.
- **One DynamoDB table for each repo, always in single-table design:** generic `PK` and `SK` keys with a
  prefix for each kind of row, even when the table holds only one kind so far.
- **AWS names are the ones rdk makes:** `<repo>-<env>-<name>`, such as `jmail-core-<env>-api`. The environment
  is in every name, as test and prod share an account until go-live.
- **Core supports any client, and designs none.** State what core stores, takes, gives and guarantees, never how a UI
  looks, words or times things.
- **"The rules engine itself must remain very, very simple.** Complexity is in crafting the rules themselves, and
  individual points of complexity in plugins" (the owner, 2026-12-31). The engine is `internal/kernel/rules/rules.go`. Mail,
  threads and safety checks stay out of it.
- **Cognito does the login.** Don't write login code, and don't assume a login was defined in Cognito, as
  federation comes later.

## Changes

- **Write tests first.** In `spikes/search/`, `spikes/summary/` and `spikes/rules/`, run `make test lint`
  before pushing.
- **Changes go through a pull request.** Codex reviews it (👀 while it works, 👍 if it has
  nothing to say); if no review starts, comment `@codex review`. Reply to every comment,
  and fix it or explain why not. The owner merges.
- When a decision changes, update the document that states it, and mark older ones as
  superseded instead of rewriting them.
