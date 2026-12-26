# jmail-core

A personal messaging service on AWS: a universal inbox that starts with email and
adds other kinds of message later. It picks up where `ses-mail`, a separate project
that receives and sends the mail, hands over.

## Status (2026-12-26)

**Design stage: nothing is built or deployed.**

- **Done:** the concept, four candidate architectures, and two spikes. The one that tested
  search and the one that chose the summary model have both been torn down.
- **Decided:** search uses Amazon S3 Vectors, with broad filters split into date windows.
  [Nemotron Nano 3 30B writes the summaries](docs/design/spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26),
  with Nova Lite as the backup. The owner's open concern is that they may be too long.
- **Next, in order:**
  1. The owner chooses a candidate (A to D; the reviewer leans to B).
     [No spike has to run first](docs/design/ARCHITECTURE-CANDIDATES.md#spikes-and-checks-for-the-build).
  2. Someone writes its detailed design.

## Reading order

1. [CLAUDE.md](CLAUDE.md): the working rules. They apply to people too.
2. [CONCEPT.md](docs/design/CONCEPT.md): what it should do, and the requirements.
3. [ARCHITECTURE-CANDIDATES.md](docs/design/ARCHITECTURE-CANDIDATES.md): the four
   candidates compared, what is decided, where the spikes stand, and
   [what is open](docs/design/ARCHITECTURE-CANDIDATES.md#open-for-detailed-design).
4. [SEARCH-DESIGN.md](docs/design/SEARCH-DESIGN.md): how search works, whichever
   candidate is chosen.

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

All of it is for spikes, in Python, and none is a base for production. The tests need no
AWS access: `make test lint` from each folder.

- [spikes/search/](spikes/search/): the search spike, kept as the exact record of what was
  tested.
- [spikes/summary/](spikes/summary/README.md): the summary model spike, finished. It
  imports a little of the search spike's code.
