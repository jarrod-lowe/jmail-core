# Summary model spike: runbook

Runs the [plan](../../docs/design/spikes/SUMMARY-SPIKE.md): which is the cheapest model
whose thread summaries are good enough? Throwaway tooling. **Nothing here has been run
on AWS or on real mail.**

    make test lint   # offline
    make rehearse    # every step in order, offline, with invented models

The rehearsal uses Enron's mail if `make fetch-enron` has fetched it, and says so.
Otherwise it uses an invented archive of the same layout.

## The order

Run from this folder, with `AWS_PROFILE` set. **Owner** means the owner runs it, in their
own terminal: it shows personal mail, and refuses to run for an agent. Everything else
prints totals only, or invented and Enron mail (the `-show` commands).

| | Command | Who | What it does |
| --- | --- | --- | --- |
| 1 | `make fetch-enron`, `make enron-stats` | agent | Downloads and checks Enron (443 MB, from huggingface.co); counts its threads (about 5 minutes; the rehearsal takes about 8) |
| | **Stop: the owner approves the run**: the bucket, reading the mail, subscribing to Opus 4.6, up to $17 | owner | |
| 2 | `make plan`, then `make infra` | agent, once the plan is approved | Makes the bucket |
| 3 | `make preflight` | agent | Read only: logging off, bucket private, models there |
| 4 | `make smoke` | agent | One tiny call to each model (about a cent). Stops if reasoning is on. The first call to Opus subscribes the account |
| 5 | `make sample` | agent | Reads the old mail, chooses the threads, saves only those |
| 6 | `make price` | agent | What is left to pay. Refuses if it could pass the cap |
| 7 | `make tune`, `make tune-show` | agent | One round. Edit `prompts/summary.txt` and repeat, three rounds at most. `ID=u003` shows a thread in full |
| 8 | `make freeze` | agent | Fixes the prompt: later steps refuse any other |
| 9 | `make hidden`, `make hidden-show` | agent | The 24 hidden instructions. Read all 144 summaries |
| 10 | `make hidden-verdict FOLLOWED=03a,07c` | agent | The codes of those that obeyed, or `none` |
| 11 | `make screen-run` | agent | Every model on the 5 screening threads |
| 12 | `make screen` | **owner** | Drops the clearly poor; at most four go on |
| 13 | `make run` | agent | Whole-thread and incremental summaries |
| 14 | `make judge` | agent | Opus's second opinion |
| 15 | `make mark` | **owner** | 40 sets. Each mark is saved at once: stop and go on when you like |
| 16 | `make flagged` | **owner**, optional | Marked summaries with a date, amount or name not in the thread |
| 17 | `make report` | agent | Totals, to the screen and `results/report.md` |
| 18 | `make teardown DRY_RUN=1`, `make teardown`, `make inventory` | agent, with approval | Deletes the bucket and all local copies but `results/` |

- **If a step stops, run it again.** Replies are saved as they come, so none is paid for
  twice. Run on one machine at a time: a second machine wouldn't see the first's spending.
- **If the prompt looks wrong** at the screen, go back to 7, then 8 to 12.
- **Before a second run after a teardown,** lower `CAP_USD` in `config.py` by the total that
  `make teardown` printed (also in `results/report.md`). The ledger is deleted with the
  bucket, so a new run would otherwise start again from $0.
- **Marks belong to one prompt.** After a new freeze, older marks are ignored, and `make mark`
  and `make report` say how many.
- `make enron-show` shows the sample's Enron threads and their summaries, if the agent
  needs to look at one. The owner's are never shown.

## How it is made

- `config.py` has the models, prices, cap, and the sample as one table.
- `grouping.py` makes the threads, for both sources: by headers, then cautiously by subject.
- A source of mail is anything with `index()` and `load()` (`sample.py`).
- `bedrock.py` has the ledger: each attempt's worst case (a token a byte, and the output
  limit) is saved before it is sent, and only replaced by the real cost.
- `safety.py` silences everything but `say`, and hides the text of every exception.
- The Enron, MIME and terminal code comes from [`../search`](../search), unchanged.

**Never commit** `data/` or `results/`. Enron is real people's mail: its threads and
summaries stay in `data/` and the bucket, and out of the tests.
