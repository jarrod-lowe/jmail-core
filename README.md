# jmail-core

A personal messaging service on AWS: a universal inbox that starts with email and
adds other kinds of message later. It picks up where `ses-mail`, a separate project
that receives and sends the mail, hands over.

## Status (2026-12-30)

**Building has started, and nothing is deployed.** The repo is set up for
[rdk](https://github.com/jarrod-lowe/rdk), with an empty `test` environment.

- **Done:** the concept, four candidate architectures, the detailed architecture, and three spikes. The one that
  tested search and the one that chose the summary model have both been torn down. The third runs the design for
  rules, and never used AWS.
- **Decided:** search uses Amazon S3 Vectors, with broad filters split into date windows.
  [Nemotron Nano 3 30B writes the summaries](docs/design/spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26),
  with Nova Lite as the backup. The owner's open concern is that they may be too long.
  The architecture is candidate B, split by repository: this one is the core, and
  `jmail-email` (not created yet) will hold what is specific to email. The UI, and every decision
  about it, is in [`jmail-web`](https://github.com/jarrod-lowe/jmail-web).
- **Next, in order:**
  1. Follow the [implementation plan](docs/design/IMPLEMENTATION-PLAN.md), whose decisions are all made. It
     starts with what rdk needs, and its first goal measures the cold start.
  2. **`ses-mail` changes too.** jmail can't receive mail until it does. The
     [list, with scope and status](docs/design/architecture/SES-MAIL-CHANGES.md), is part of 0.1.

## Reading order

1. [CLAUDE.md](CLAUDE.md): the working rules. They apply to people too.
2. [CONCEPT.md](docs/design/CONCEPT.md): what it should do, and the requirements.
3. [architecture/](docs/design/architecture/README.md): the detailed architecture. Build from
   this. Its first page says which of its other pages you need.
4. [IMPLEMENTATION-PLAN.md](docs/design/IMPLEMENTATION-PLAN.md): the order to build it in, as goals
   and small pull requests, with what each needs from rdk.
   [RDK-REQUIREMENTS.md](docs/design/RDK-REQUIREMENTS.md) has those needs in full, for whoever extends rdk.
5. [SEARCH-DESIGN.md](docs/design/SEARCH-DESIGN.md): how search works.
6. [ARCHITECTURE-CANDIDATES.md](docs/design/ARCHITECTURE-CANDIDATES.md): the four candidates
   that were compared, and why B. The detailed architecture replaces it where they differ.

For more depth:

- [docs/design/research/](docs/design/research/): the research, and a longer
  [design for each candidate](docs/design/research/designs/) with a
  [review](docs/design/research/designs/REVIEW.md). Notes at the top say where newer
  decisions replace them.
- [docs/design/spikes/](docs/design/spikes/): the search spike's
  [results](docs/design/spikes/SEARCH-SPIKE-STATUS.md),
  [plan](docs/design/spikes/SEARCH-SPIKE.md) and
  [runbook](docs/design/spikes/SEARCH-SPIKE-RUNBOOK.md), and the
  [decision, results and plan of the summary model spike](docs/design/spikes/SUMMARY-SPIKE.md).

## Code

- [contract/](contract/README.md): what core and a message type agree on, as JSON Schemas and Go types. A Go module of
  its own, which the type repos use.

The rest is for spikes, in Python, and none is a base for production. The tests need no
AWS access: `make test lint` from each folder.

- [spikes/search/](spikes/search/): the search spike, kept as the exact record of what was
  tested.
- [spikes/rules/](spikes/rules/README.md): the rules spike. It runs [the rules
  design](docs/design/architecture/RULES.md) offline, on a realistic set of rules and invented mail.
- [spikes/summary/](spikes/summary/README.md): the summary model spike, finished. It
  imports a little of the search spike's code.
