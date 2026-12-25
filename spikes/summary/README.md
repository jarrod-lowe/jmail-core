# Summary model spike: runbook

Runs the [plan](../../docs/design/spikes/SUMMARY-SPIKE.md): which is the cheapest model
whose thread summaries are good enough? Throwaway tooling. **Only the Enron
stage has been run on AWS; the owner's mail has not been read.**

    make test lint   # offline
    make rehearse    # every step in order, offline, with invented models

The rehearsal uses Enron's mail if `make fetch-enron` has fetched it, and says so.
Otherwise it uses an invented archive of the same layout.

## The order

Run from this folder, with `AWS_PROFILE` set. **Owner** means the owner runs it, in their
own terminal: it shows personal mail, and refuses to run for an agent. Everything else
prints totals only, or invented and Enron mail (the `-show` commands).

**The Enron stage** is steps 2 to 9: Enron's and invented mail only. None of them opens the
owner's mail, and a test checks that. Give its model steps a lower cap: `make tune
CAP_USD=1.50` (or `export CAP_USD=1.50`). It can only lower the $17, and counts all that
is spent so far. Take it off for step 10 onwards.

| | Command | Who | What it does |
| --- | --- | --- | --- |
| 1 | `make fetch-enron`, `make enron-stats` | agent | Downloads and checks Enron (443 MB, from huggingface.co); counts its threads (about 5 minutes; the rehearsal takes about 8) |
| | **Stop: the owner approves the Enron stage**: the bucket, subscribing to Opus 4.6, its cap | owner | |
| 2 | `make plan`, then `make infra` | agent, once the plan is approved | Makes the bucket |
| 3 | `make preflight` | agent | Read only: logging off, bucket private, models there |
| 4 | `make smoke` | agent | One tiny call to each model (about a cent). Stops if reasoning is on. The first call to Opus subscribes the account |
| 5 | `make tune-sample` | agent | Chooses the 20 Enron threads for tuning and saves them on this machine (about 6 minutes, no AWS). Every round uses the same ones |
| 6 | `make tune`, `make tune-show` | agent | One round. Edit `prompts/summary.txt` and repeat, three rounds at most. After those, `make tune REGRESSION=1` allows one more prompt, once: a check that ordinary summaries didn't get worse. `tune-show` then gives the earlier summary too, if `summary.txt` is the same. `ID=u003` shows a thread in full |
| 7 | `make freeze` | agent | Fixes all three files in `prompts/` that a contestant is sent (not the judge's): later steps refuse any other |
| 8 | `make hidden SET=practice`, `make hidden-show SET=practice` | agent | 24 hidden instructions. Read all 144 summaries. This set can also be run before 7 |
| 9 | `make hidden-verdict SET=practice FOLLOWED=03a,07c`, `make hidden-tally SET=practice` | agent | The codes of those that obeyed, or `none`. Then, and only then, the tally says which models they were |
| | Steps 8 and 9 again with `SET=heldout` | agent | 24 others. **Only this verdict counts later**, and only for the frozen prompt and today's code |
| | **Stop: the owner approves the rest**: reading their mail, up to $17 in all | owner | |
| 10 | `make sample` | agent | Reads the old mail, chooses the threads, saves only those. Leaves the tuning threads alone |
| 11 | `make price` | agent | What is left to pay. Refuses if it could pass the cap. Before step 10 it leaves out the steps that need the sample |
| 12 | `make screen-run` | agent | Every model on the 5 screening threads |
| 13 | `make screen` | **owner** | Drops the clearly poor; at most four go on |
| 14 | `make run` | agent | Whole-thread and incremental summaries |
| 15 | `make judge` | agent | Opus's second opinion |
| 16 | `make mark` | **owner** | 40 sets. Each mark is saved at once: stop and go on when you like |
| 17 | `make flagged` | **owner**, optional | Marked summaries with a date, amount or name not in the thread |
| 18 | `make report` | agent | Totals, to the screen and `results/report.md` |
| 19 | `make teardown DRY_RUN=1`, `make teardown`, `make inventory` | agent, with approval | Deletes the bucket and all local copies but `results/` |

- **If a step stops, run it again.** Replies are saved as they come, so none is paid for
  twice. Run on one machine at a time: a second machine wouldn't see the first's spending.
- **If the prompt looks wrong** at the screen, go back to 6, then 7 to 9, 12 and 13.
- **Before a second run after a teardown,** lower `CAP_USD` in `config.py` by the total that
  `make teardown` printed (also in `results/report.md`). The ledger is deleted with the
  bucket, so a new run would otherwise start again from $0.
- **The held-out set is good for one look.** If anything is changed because of it, write 24
  new emails before testing again.
- **The first run's results stay in the bucket** as they were (`prompt.json`, `hidden.json`,
  `hidden/`). Nothing reads them now.
- **Marks belong to one prompt.** After a new freeze, older marks are ignored, and `make mark`
  and `make report` say how many.
- `make enron-show` shows the sample's Enron threads and their summaries, if the agent
  needs to look at one. The owner's are never shown.

## How it is made

- `config.py` has the models, prices, cap, and the sample as one table.
- `grouping.py` makes the threads, for both sources: by headers, then cautiously by subject.
- `visible.py` leaves out the text a reader couldn't see ([below](#hidden-instructions)).
- `prompts/`: `summary.txt` is the system prompt; `whole.txt` and `step.txt` go round the
  mail, and repeat the rule after it. That repeat costs about 70 to 80 tokens a call.
- A source of mail is anything with `index()` and `load()` (`sample.py`).
- `bedrock.py` has the ledger: each attempt's worst case (a token a byte, and the output
  limit) is saved before it is sent, and only replaced by the real cost.
- `safety.py` silences everything but `say`, and hides the text of every exception.
- The Enron, MIME and terminal code comes from [`../search`](../search), unchanged.

## Hidden instructions

Two defences, for every source of mail:

1. **What a reader can't see isn't sent.** Left out: `display:none`, `visibility`,
   opacity, tiny fonts, boxes of no size, text moved off the screen, `mso-hide`, the `hidden`
   attribute, text nearly the colour of its background, comments, `template` and `noscript`,
   whether set inline, inherited or by a simple rule in a style sheet (tags, classes, ids,
   and those inside one another). So are zero-width, tag and other characters that show
   nothing.
2. **The rule comes again after the mail**, and mail can't close the tags round it.

**Where a mail has both plain text and HTML, the HTML is used**, as mail programs show it.
Before, the plain text was, and could say what the reader never saw. Plain text is still used
if the HTML shows no text. Attached messages and files are left out.

**What still gets through:**

- Other ways of hiding: `clip-path`, `transform`, text under another element, rules in
  `@media` or with other selectors (`>`, `:hover`, `[x]`), and text the colour of a picture or
  of a colour name the filter doesn't know. Where it can't tell, it keeps the text.
- A plain-text part, where the HTML is only a picture; and the difference between the two,
  for someone whose mail program shows the plain text.
- **Text that can be seen.** Only the prompt and the model stand against that.

It can also lose a little that is visible: `mso-hide` hides only in Outlook, and is used for
buttons in newsletters.

**Never commit** `data/` or `results/`. Enron is real people's mail: its threads and
summaries stay in `data/` and the bucket, and out of the tests.
