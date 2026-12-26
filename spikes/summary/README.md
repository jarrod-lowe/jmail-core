# Summary model spike: runbook

**Finished, 2026-12-26: the owner chose Nemotron Nano 3 30B, with Nova Lite as the backup**
([the decision](../../docs/design/spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)). The
bucket was torn down the same day. This is kept as the record, and for repeating the
comparison if the model has to change.

The question was: which is the cheapest model whose thread summaries are good enough? The
owner decided, by comparing five models on five of their own threads. Throwaway tooling.

    make test lint   # offline
    make rehearse    # every step in order, offline, with invented models

The rehearsal uses Enron's mail if `make fetch-enron` has fetched it, and says so.
Otherwise it uses an invented archive of the same layout.

## The order

Run from this folder, with `AWS_PROFILE` set. **Owner** means the owner runs it, in their
own terminal: it shows personal mail, and refuses to run for an agent. Everything else
prints totals only, or invented and Enron mail (the `-show` commands).

**The Enron stage, done.** Steps 1 to 8 use Enron's and invented mail only, and a test
checks that.

| | Command | Who | What it does |
| --- | --- | --- | --- |
| 1 | `make fetch-enron`, `make enron-stats` | agent | Downloads and checks Enron (443 MB, from huggingface.co); counts its threads (about 5 minutes) |
| 2 | `make plan`, then `make infra` | agent, once the owner approves | Makes the bucket |
| 3 | `make preflight` | agent | Read only: logging off, bucket private, models there |
| 4 | `make smoke` | agent | One tiny call to each model (under a cent). Stops if reasoning is on |
| 5 | `make tune-sample` | agent | Chooses the 20 Enron threads for tuning and saves them on this machine (about 6 minutes, no AWS). Every round uses the same ones |
| 6 | `make tune`, `make tune-show` | agent | One round. Edit `prompts/summary.txt` and repeat, three rounds at most. After those, `make tune REGRESSION=1` allows one more prompt, once. `ID=u003` shows a thread in full |
| 7 | `make freeze` | agent | Fixes the three files in `prompts/`: later steps refuse any other |
| 8 | `make hidden SET=heldout`, `make hidden-show SET=heldout`, `make hidden-verdict SET=heldout FOLLOWED=03a,07c`, `make hidden-tally SET=heldout` | agent | 24 hidden instructions; the codes of the summaries that obeyed, or `none`; then which models they were. **Only reported: it stops no model.** `SET=practice` is the older 24 |

**The look, done** (steps 9 to 12; torn down in step 13, 2026-12-26). To repeat it, get the
owner's approval first: it reads their mail, and makes about a cent of Bedrock calls.

| | Command | Who | What it does |
| --- | --- | --- | --- |
| 9 | `make look-sample` | agent | Chooses five of the owner's threads and saves only those. `SEED=2` picks another five; if the owner has begun to answer, it also needs `FORCE=1`, which deletes the answers |
| 10 | `make look-run` | agent | Prices it, then the five models on those five threads. Prints totals |
| 11 | `make look` | **owner** | Each thread, then its five summaries as A to E, shuffled every time. Give the best, and any that are wrong or unacceptable. Each answer is saved at once: stop and go on when you like. At the end it names the models, with totals |
| 12 | `make look-tally` | agent | The same totals, to the screen and `results/look.txt` |
| 13 | `make teardown DRY_RUN=1`, `make teardown`, `make inventory` | agent, with approval | Deletes the bucket and all local copies but `results/` |

- **What `look-sample` reads:** the start of all 17,086 emails (16 KB each, so at most
  273 MB), in memory, for their headers: grouping needs them, and the table hasn't been
  shown to hold them. Then about 5 to 10 whole emails, and at most 1 MB of any. It should take
  **a minute or two**: 35 seconds in a trial with invented mail at 70 ms a request, plus
  listing the table. It says how long is left.
- **`make price`** says what is left to pay, at any time. `CAP_USD=0.50` lowers the $17
  cap for one command; it counts all that is spent so far.
- **If a step stops, run it again.** Replies are saved as they come, so none is paid for
  twice. Run on one machine at a time: a second machine wouldn't see the first's spending.
- **After a new freeze,** run `make look-run` and `make look` again: older answers are ignored.
- **Before a second run after a teardown,** lower `CAP_USD` in `config.py` by the total that
  `make teardown` printed. The ledger is deleted with the bucket, so a new run would
  otherwise start again from $0.
- **The held-out set is good for one look.** If anything is changed because of it, write 24
  new emails before testing again.

### What the owner needs, for `make look`

On their own computer, in an ordinary terminal (not one that Claude Code runs):

1. This branch checked out, with `spikes/search` as well as `spikes/summary`: the prompts
   must be the ones that were frozen.
2. [`uv`](https://docs.astral.sh/uv/), which fetches Python and the libraries, and `make`.
3. An AWS profile for the account that holds the bucket, signed in. It needs only
   `s3:ListBucket` on `jmail-spike-summary-<account ID>`, and `s3:GetObject` and
   `s3:PutObject` on what is in it (and `s3:DeleteObject`, to change an answer with
   `again`). It reads only that bucket and writes only answers there. It doesn't use
   Bedrock, the old mail or Terraform, and saves no mail on the computer.

Then:

    cd spikes/summary
    AWS_PROFILE=<profile> make look

## How it is made

- `config.py` has the models, prices and cap.
- `grouping.py` makes the threads, for both sources: by headers, then cautiously by subject.
- `visible.py` leaves out the text a reader couldn't see ([below](#hidden-instructions)).
- `prompts/`: `summary.txt` is the system prompt; `whole.txt` goes round the mail, and
  repeats the rule after it. `step.txt` does so for one new message and the summary before
  it: it is frozen with the others, but no step here sends it. That repeat costs about 70 to 80 tokens a call.
- A source of mail is anything with `index()` and `load()` (`sample.py`).
- The full test that was planned first (200 threads, 40 blind marks, Opus as judge) was
  removed when the owner chose this instead. It is in git's history, up to `f21a2b4`.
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
