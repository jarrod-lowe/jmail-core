# Search spike: status and handover (2026-12-24)

Where the search spike stands, so work can carry on from another machine or
session without rebuilding data or paying for model work again. Read with
[SEARCH-SPIKE.md](SEARCH-SPIKE.md) (the plan and marks) and
[SEARCH-SPIKE-RUNBOOK.md](SEARCH-SPIKE-RUNBOOK.md) (how to run it).

## Start here (for a person or agent taking over)

1. Read this page, then "Working rules carried over" below. They are not
   optional: the repo is public, and the data is the owner's personal mail.
2. Set up the machine ("Moving to another machine" below), then run
   `make spike-status` from `spikes/search/`. Expect the last run, finished and
   SUCCEEDED, and nothing running.
3. "Stage 2a: first results, and filtered search" below and "Filtered search in date
   windows" have the latest findings. **On 2026-12-25 the owner decided to
   keep S3 Vectors, with date windows, despite the red verdict**
   (ARCHITECTURE-CANDIDATES.md, "Decided"). **The spike is
   finished and was torn down on 2026-12-25:** the inventory found nothing left. The indexes,
   saved results and model replies are gone, so the commands below need a full rebuild first.
4. Ask the owner before anything that writes to AWS, starts a build, or calls
   Bedrock. Reading status and results metadata is fine.

Wider context: the spike tests the search part of the architecture in
[ARCHITECTURE-CANDIDATES.md](../ARCHITECTURE-CANDIDATES.md). Candidate B is the
lean there. Research notes are in [research/](../research/), and the concept is
in [CONCEPT.md](../CONCEPT.md).

## Where we are

**Stage 1 is AMBER (2026-12-24)** for the setup the owner chose, under the owner's rule:
see "The chosen setup: AMBER". The index's own hybrid is RED under either rule. What
follows is how it got there.

Stage 1 (personal mail from the old JMAP test environment) has run twice on
`main` (latest at 1887a98). Both runs were **RED** on the same two marks: meaning
search. Every other mark passes except M3 rare word and M5 snippets.

| | Run 1: one vector per message | Run 2: chunked (`chunks1-slice-4000-2-fixed-subj`) |
|---|---|---|
| M4 hybrid success@10, all styles | 64.8% | 69.2% (77.6% counting equally good answers) |
| paraphrase (hybrid) | 40% | 46% (mark ≥ 70%) |
| meaning (hybrid) | 60% | 64% (mark ≥ 70%) |
| sender (hybrid) | 44% | 58% |
| M1 warm p50 / p95 | 0.19 s / 0.47 s | 0.16 s / 0.26 s |
| M1 cold p95 (5 probes, 35 min idle) | 1.08 s | 0.99 s, none over 3 s |

Run 2, success@10 by search mode (n: keyword 150, paraphrase 50, meaning 100,
sender 50, filters 150, codes 50):

| mode | keyword | paraphrase | meaning | sender | filters | codes |
|---|---|---|---|---|---|---|
| text only | 87 | 6 | 14 | 26 | 89 | 74 |
| vector only | 81 | **58** | **78** | **62** | 82 | 22 |
| S3 Vectors hybrid | 87 | 46 | 64 | 58 | 88 | 72 |
| own fusion (our merge) | 89 | 38 | 61 | 48 | 89 | 72 |

Counting answers the model judged equally good, vector only reaches 70% on
paraphrase and 86% on meaning; hybrid reaches 58% and 69%.

**The finding:** both halves work, but the merge loses the vector half's wins on
natural-language queries. Vector only passes the meaning marks. Text (or hybrid)
is needed for keywords and codes. S3 Vectors' hybrid merge, and our own simple
merge, both drop vector's gains.

Other run 2 results:

- Cold searches: S3 Vectors itself answered in 0.18–0.27 s after 35 minutes idle,
  about the same as warm. The slow part of a cold search (about 0.7 s) is the
  Bedrock embedding of the query.
- M2 filters: precision 100%, recall 97–100%. Pass.
- M3: phrase 97%; codes, email, stemming and non-English 100%; rare word 84% (fail; the
  test has since changed, see "Rare words: 97.5%").
- M5 snippets: 26 ms p95 against a 5 ms mark (fail). This is our snippet code, not
  S3 Vectors. **Not worth fixing in the spike** (owner, 2026-12-24): the prototype stems
  every word of a body, each time, in pure Python. On made-up text, remembering stems
  between emails cut a 10,000-character body from 26 ms to 1.5 ms (p95, once warm), and
  a 32,000-character one from 84 ms to 10 ms, with identical snippets. The real
  highlighter should do that. The mark and the miss stand.
- M6: a 100-message thread is 207 vectors; a label change takes 3 gets and 1 put.
- M8: 1.15 chunks per message on average (p95 1, max 22); 2.15 vectors per message
  including subject vectors; a 500k-message first load would take about 18 h and
  cost about $7.43, mostly Bedrock embedding.
- Query generation: Haiku's queries passed the leakage guard at these rates:
  keyword 100%, paraphrase 34%, meaning 11%, sender 13%, filters 87%, codes 96%.
  The optional human review of misses has **not** been done.

## Merging and routing: results (2026-12-24)

The `merge` step (`searchspike/rescore.py`) re-scored run 2's 550 saved queries under
30 other ways of combining text and vector search, with no new searches or model
calls. Its result is saved in the spike bucket, and the report there shows it.

Success@10, as the verdict counts it (%):

| | keyword | codes | filters | sender | paraphrase | meaning | mean |
|---|---|---|---|---|---|---|---|
| mark | 90 | 85 | 90 | 85 | 70 | 70 | 80 |
| S3 Vectors hybrid (now) | 87.3 | 72 | 88.0 | 58 | 46 | 64 | 69.2 |
| merge, k = 1, vector weight 0.7 | 88.0 | 66 | 87.3 | 58 | 58 | 77 | 72.4 |
| **split** (codes to hybrid, others to that merge) | 88.0 | 70 | 88.0 | 58 | 58 | 77 | **73.2** |
| best router (any stopword: vector, else hybrid) | 87.3 | 72 | 88.0 | 60 | 52 | 74 | 72.2 |
| held out (picking the best on other queries) | 87.1 | 69.3 | 87.3 | 56.9 | 55.8 | 76.4 | 72.1 |
| ceiling: any saved list found it | 90.7 | 76 | 92.7 | 68 | 58 | 79 | |

Counting answers the model judged equally good, split scores 96.7 keyword, 80 codes,
97.3 filters, 60 to 64 sender, 70 paraphrase and 86 meaning.

- **Merging fixes meaning.** Split beats hybrid by 13 points there (95% interval 6 to
  20) and by 12 on paraphrase (4 to 22), and costs codes 2 (0 to 6). Meaning passes
  its mark held out too.
- **Merging can't fix paraphrase, codes or sender.** The right message is in none of
  the three saved top 10s often enough: their ceilings are 58, 76 and 68, all under
  the marks. Merging already gets paraphrase to its ceiling. The next section looks
  below the top 10.
- **The usual k = 60 was the trap.** On 10-long lists its weights only switch between
  the two lists; k = 1 mixes them.
- Split was added after seeing the merges and routers on these queries, so its own row
  is the most flattering. The held-out row is the fairer guide.

## Deeper lists: results (2026-12-24)

The `deep` step (`searchspike/deepen.py`) searched the same 550 queries again for 100
results from each of text, vector and hybrid. Its result is saved and in the report.
The verdict is still **RED**: this section isn't an input to it.

How often a right answer is in the first N results (%):

| | keyword | codes | filters | sender | paraphrase | meaning |
|---|---|---|---|---|---|---|
| mark (first 10) | 90 | 85 | 90 | 85 | 70 | 70 |
| text or vector, first 10 | 90.7 | 76 | 92.0 | 70 | 58 | 78 |
| text or vector, first 20 | 94.7 | 78 | 96.0 | 84 | 64 | 86 |
| text or vector, first 50 | 98.0 | 82 | 98.7 | 84 | 70 | 90 |
| text or vector, first 100 | 98.0 | 88 | 100 | 88 | 78 | 97 |

Vector alone does nearly as well on the natural-language styles:

| vector alone | first 10 | first 20 | first 50 | first 100 |
|---|---|---|---|---|
| paraphrase | 58 | 64 | 70 | 78 |
| meaning | 78 | 84 | 88 | 95 |

How to read it:

- **Merging deeper lists doesn't help.** No split candidate gets paraphrase above 58%
  at any depth. Held out, paraphrase scores 55.8 and meaning 75.5.
- **Ranking is much of the problem.** Many of the missing answers sit between 11th
  and 100th, so a reranker over the first 100 could in principle pass paraphrase. It
  would have to put about 9 in 10 of the answers it is given into the top 10 (70 out
  of 78). Over the first 50 it would have to be perfect.
- **It isn't the whole problem.** About 22% of paraphrase answers aren't in the first
  100 at all. With only 50 paraphrase queries, the 78% is loose too: its 95% interval
  is roughly 65 to 87.
- **Codes and sender have less room.** Both reach 88% within 100, against marks of 85.

**S3 Vectors' hybrid ranking changes with `topK`.** Asked for 100 results, only 23.1%
of its top 10s matched those M4 saved when asking for 10 (text 79.8%, vector 59.8%).
Its own top-10 success on meaning fell from 64% to 52%. Records added or removed since
M4, and approximate search, could account for some of this; the cause isn't
established. In practice:

- Ask hybrid for exactly the number of results wanted, and fetch deeper candidates
  from text and vector.
- Don't compare the `deep` rows for hybrid, or for codes in split (which returns
  hybrid's top 10), with run 2's.

The step took about 35 minutes or more from a cloud session, at 3 to 4 seconds a
query. Its lists are saved (`deep-runs.json`, beside `m4-runs.json`), so a rerun only
re-scores them.

## Judged top 10: results (2026-12-24)

"Accepted" here is not the "equally good" figure elsewhere on this page: that one
judged only the top result of each miss, so it is lower (split on paraphrase: 70%
there, 90% here).

The `judge-top` step (`searchspike/judgetop.py`) took the 87 paraphrase, meaning and
sender queries that hybrid or split missed, and asked Haiku 4.5 whether the owner would
accept each result in the top 10s that missed. Strict counts only the email each query
was made from, or an accepted near duplicate. Accepted adds the misses with a result
the judge would accept. Always quote the two side by side.

| | n | strict, top 10 | accepted, top 10 | accepted, top 3 |
|---|---|---|---|---|
| paraphrase, hybrid | 50 | 46% | 90% | 76% |
| paraphrase, split | 50 | 58% | 90% | 72% |
| meaning, hybrid | 100 | 64% | 93% | 84% |
| meaning, split | 100 | 77% | 97% | 92% |
| sender, hybrid | 50 | 58% | 96% | 90% |
| sender, split | 50 | 58% | 94% | 88% |

Each call also hid two controls: the query's own email, which the judge should accept,
and another query's (a decoy), which it should reject.

| | queries judged | own email accepted | decoy accepted | results accepted per query |
|---|---|---|---|---|
| paraphrase | 27 | 77.8% | 0% | 3.8 |
| meaning | 37 | 86.5% | 0% | 4.0 |
| sender | 23 | 65.2% | 0% | 6.0 |

**The verdict stays RED.** The plan's rules count strict only.

- **Many "misses" had an email in the top 10 that the judge would accept.** This is
  provisional, and the accepted figures may be too high:
  - About 4 to 6 results are accepted per judged query, so the queries are often too
    vague to have one right answer.
  - A miss has up to ten chances of a wrong accept.
  - The decoys were unrelated emails, so 0% accepted doesn't show how the judge
    treats near misses.
- **The judge also rejects right answers:** 22% of paraphrase, 14% of meaning and 35%
  of sender targets. It sees only the first 1,200 characters of each email, and some
  queries may fit their target loosely. Either could be part of it; the cause isn't
  established.
- **Split gains little on the accepted figure:** nothing over hybrid on paraphrase, and
  4 points on meaning (95% interval 1 to 8). On strict it gains 12 and 13.

The step cost $0.73, against an estimate of $0.56.

## The owner's check (2026-12-24)

The owner judged 20 of the same results without seeing the judge's verdicts:

- of 10 the judge accepted, the owner accepted 8 (95% interval 49% to 94%);
- of 10 the judge rejected, the owner accepted 4 (17% to 69%).

So the judge isn't clearly too generous: it errs both ways. Split's strict 58% on
paraphrase needs 6 of its 16 rescued queries to be right to reach the 70% mark. That
is likely at this rate, but 20 results can't prove it.

**What the owner noticed:** many of the results they refused matched only one part of a
search with two or more. (Made-up example: "boiler service quote for the beach house"
finds a boiler service quote for another house.) A single embedding blurs the parts
together, and nothing in the pipeline checks that a result satisfies all of them. That
is what a reranker, which reads the query and email together, is meant to do.

## The chosen setup: AMBER (2026-12-24)

Pass rate under the owner's rule, set-aside queries counted as fails:

| Style | Mark | Index's hybrid | Chosen | Chosen minus hybrid (95%, paired) |
| --- | --- | --- | --- | --- |
| keyword | 90 | 96.7 | 96.7 | 0 |
| codes | 85 | 100 | 100 | 0 |
| filters | 90 | 96.7 | 96.7 | 0 |
| sender | 85 | 76 | 86 | +10 (0 to 20) |
| paraphrase | 70 | 66 | 80 | +14 (2 to 28) |
| meaning | 70 | 73 | 84 | +11 (5 to 18) |
| overall | 80 | 84.7 | 90.6 | |

- **Amber for one reason now:** M5 snippets. M3 rare word was the other, at 84% against 90%.
  It passes at 97.5% since its test was corrected (next section). M5 is
  snippets (too slow, in our own code).
- **Reranking ordinary keyword and filters queries does no harm under this rule.** On the
  strict count it loses a little on keyword: 85.3%, against 88% for split (-2.7 points,
  -5.3 to -0.7).
- 169 lookups skip the reranker. The other 381 queries were sent.
- With 50 candidates a request took 0.32 s (p50) and 0.45 s (p95) from where the step ran.
  M1's latency doesn't include it.
- The added grading calls changed no earlier outcome. This cost $0.36 of reranking and
  $0.12 of grading.

## Rare words: 97.5%, after a corrected test (2026-12-24)

M3 rare word scored 84% (42 of 50) against a 90% mark. A read-only look at the misses
found that the test was at fault more than the search:

- **All 8 misses were letter runs cut from tokens inside URLs**, which nobody would type.
  The sampler took the alphabetically first run of letters found in no other message.
- Only 14 of the 50 cases were whole words in visible text. All 14 were found.
- On fresh samples, today's search finds:

  | Words sampled | Found in the top 10 |
  | --- | --- |
  | Any word in visible text, including beside a dot, apostrophe, colon or hyphen | 376 of 400: 94% (95% interval 91 to 96) |
  | Standalone words, first sample | 196 of 200: 98% |
  | Standalone words, second sample | 296 of 300: 99% |

- **What still misses:** 15 of the 24 misses in the 400 were words joined to another by a
  dot or an apostrophe, which the index treats as one token.
- **No query change fixes the original misses.** Putting matches in the exact (unstemmed)
  fields first, every time, harms stemming: 10 of 20 falls to 3 of 20. Doing it only when 3
  or fewer messages match exactly gains 1 to 2 points. Not adopted.
- For production, indexing a second copy of the text, split at dots and apostrophes, might
  fix the joined words. It is untested.

**The owner then changed the sampler**, after it had missed its mark. The verdict uses 200
random words from visible text (SEARCH-SPIKE.md, M3), and the mark is unchanged.
Re-measured on 2026-12-24:

- new sampler: **97.5% of 200** (95% interval 94 to 99);
- original sampler, kept in the report beside it: 84% of 50, a miss.

That is a little above the 94% of the diagnosis, whose sample allowed for 91 to 96. Read it
as the mid-90s. `make spike-local STEP=m3 STAGE=stage1 LLM=haiku-4-5` remakes M3 alone if it
goes stale, with no model call.

## Stage 2a: first results, and filtered search (2026-12-25)

The run finished cleanly: 122,972 messages, 255,141 vectors. The verdict is **RED**, for M2's
two filter marks only (below). Speed passes (warm p95 0.44 s, cold p95 0.87 s), as does the
projected cost of loading 500k ($1.44).

**The chosen setup still finds the right email with Enron added.** Every personal mark
passes, under the agreed rule:

| Style | Mark | Hybrid, agreed | Chosen, stage 1 | Chosen, stage 2a |
| --- | --- | --- | --- | --- |
| keyword | 90 | 93.5 | 96.7 | 95.5 |
| codes | 85 | 100 | 100 | 100 |
| filters | 90 | 99.5 | 96.7 | 99.0 |
| sender | 85 | 76.0 | 86 | 86.0 |
| paraphrase | 70 | 68.0 | 80 | 72.0 |
| meaning | 70 | 72.0 | 84 | 81.0 |
| overall | 80 | 84.8 | 90.6 | 88.9 |

- **Sender and paraphrase pass narrowly**, on 50 queries each: 95% intervals 74 to 93 and 58
  to 83. Paraphrase is down 8 points on stage 1, which is within that noise. The top-up
  changed some styles' queries between stages.
- **The Enron mark is amber:** 75.8% of 120 (mark 80%, red under 65%; interval 67 to 83),
  against 69.2% for the index's own hybrid. 16 queries were set aside, counted as fails.
- **Spend:** Claude $6.67 for stage 2a ($3.44 in the run, $3.23 grading), reranking $0.98.

**M2 is red in its own right, and ranking can't change that:** restrictive recall 47.6%
(mark 100%), text plus filter recall 73.3% (mark 95%, red under 85%). A read-only diagnosis
reproduced both:

- **Restrictive recall is a real limit of S3 Vectors.** A vector query with a filter
  silently returns only part of the matches once more than roughly 100 to 300 vectors match.
  Up to 100, all 24 trial filters were complete; at 300, none of 12. A larger top-K (to
  10,000) or another form of filter changes nothing, and the index is already `ENHANCED`.
  Stage 1 never ran this measure. A 17,751-vector index of one vector a message was not
  affected. AWS promises "high recall" with filters, not complete recall; no documented
  threshold was found.
- **It affects ranking too:** recall@10 against an exact search was 82% for on-topic queries
  in the 16 folders affected (58% off-topic). No M4 filters query was lost to it so far.
- **Text plus filter recall is mostly the test.** All 58 misses of 217 come from three
  cases: two used a stopword, and one a word only ever joined to others by a dot, apostrophe
  or colon. The other 159 were all found. Leaving out stopwords alone gives 81%.
- **M3 rare word (84.2% of 400):** words still unique score 93.5% of 245. The 155 that Enron
  also holds score 69.7%, nearly all outranked, not lost.

**What it means for production.** ARCHITECTURE-CANDIDATES.md element 7 already lists by
filter from the database, never from S3 Vectors, and gives each account its own index. What
stays exposed is a search by meaning with a filter that matches hundreds of messages. An
index per account isn't a fix by itself: a large account would be bigger than this index.
Measured workarounds, all complete on the 20 test filters: split the query into date windows
of at most 100 vectors (about 8 queries a search), or pass message IDs from the database, 50
at a time (about 8). The cost grows with the number of matches.

The marks have not been changed. Any change to them is the owner's decision.

**What the plan's rule says, and why it doesn't fit.** Red means "use E (index files per
account) for full text and filters, and keep S3 Vectors for semantic search". Here filtered
*text* search was complete for every word the index holds, and filtered *semantic* search is
what fails, so E would replace the part that works. The plan also says not to run step B
after a red. **The owner decided on 2026-12-25 to depart from the rule:** keep S3
Vectors with the workaround, which was tested first (next section). E is not built.

## Filtered search in date windows: it works (2026-12-25)

**Splitting a broad filter into date windows meets every mark, fixed before the run.** 100
personal meaning, paraphrase and sender queries, each with a date range of every size:

| Vectors matched, up to | 100 | 300 | 1,000 | 3,000 (no mark) |
| --- | --- | --- | --- | --- |
| Recall@10 against exact, one plain query | 99.9% | 99.5% | 88.1% | 86.6% |
| Recall@10 against exact, windows (mark 95%) | 99.9% | 99.5% | 99.4% | 98.7% |
| Right email in the reranked top 10, plain | 98% | 99% | 92% | 84% |
| Right email in the reranked top 10, windows | 98% | 99% | 92% | 88% |
| The same, exact search | 98% | 99% | 92% | 88% |
| Right emails lost against exact (mark 2 of 100) | 0 | 0 | 0 | 0 |
| Search part p95, windows (mark 1.2 s) | 0.17 s | 0.19 s | 0.20 s | 0.28 s |
| Queries a search, windows | 2 | 4.5 | 12 | 32 |

- **The gain in right emails shows only at 3,000** (+4 points, 1 to 8). Up to 1,000,
  reranking hides the plain query's gaps, though its lists are still missing results.
- **A window isn't guaranteed complete:** 0.3 to 0.8% of windows came back short in the three
  larger sizes. No right email was lost by it. Listing must still come from the database.
- **Limits:** one search at a time, date ranges only, and nothing over 3,000 matches. The
  sample rules out a loss over about 4 points at each size (0 of 100: 0 to 3.7%). Times leave
  out reranking (p95 0.43 s, not from Sydney), the API and the database's count.
- **Cost:** $0.80 of reranking and about $0.10 for the rest.
- **For the design:** one query up to about 100 matches, windows above that, 16 at a time.
  The app needs counts of matches by date from its database to choose the windows.

This changes neither stage 2a's verdict nor M2's marks.

### How it was run

Built and run on 2026-12-25. It asks whether a search by meaning with a broad
filter finds the right email as well as an exact filtered search would, once the filter is
split into date windows of at most 100 matching vectors. The design, and the marks fixed
before the run, are in SEARCH-SPIKE.md, "Filtered search in date windows". It is a result of
its own: stage 2a's verdict and M2's marks don't change.

Run from `spikes/search/`, each with `STAGE=stage2a LLM=haiku-4-5 VECTORS=real`:

| | Command | Where | Writes, and cost |
| --- | --- | --- | --- |
| 1 | `make spike-local STEP=filtered-price` | local | Read-only. A range: the candidates aren't known yet |
| 2 | `make spike-run STEP=filtered` | CodeBuild, so that the times are in-Region | Its plan, searches and result. About $0.10 and 15 minutes |
| 3 | `make spike-local STEP=filtered-price RERANK_CAP_USD=2` | local | Read-only. Now the exact price |
| 4 | `make spike-local STEP=filtered-rerank RERANK_CAP_USD=2 ALLOW_OFFSHORE=1` | local only | Rerank scores, ledger and result. About $0.80. **Sends personal mail to Oregon**: with the owner's agreement |
| 5 | `make spike-local STEP=report` | local | The report, with a section of its own |

- **The cap:** the stage's reranking ledger held $0.98 before this, so the default $1 cap would
  refuse command 4. It now holds $1.78.
- **If it is cut short**, rerun the same command: saved searches and scores are reused.
- Steps 2 and 4 make no Claude call.

## Stage 2: how it was planned (stage 2a has now run)

The owner decided on 2026-12-24, after seeing the results above, that a result counts if
it matches the whole query, not only if it is the email the query was made from. A query
passes if that email is in the top 10, or if one of the top 3 matches every part and
grades at least as high as that email. The `grade-top` step applies the rule.

**Decided (2026-12-24): use split's merge, with Cohere Rerank 3.5 in Oregon reordering the
first 50.** The owner agreed that everyday searches may send the query and up to 50 email
excerpts there. It is the only setup tested that clears the sender, paraphrase and meaning
marks. It costs about $2 per 1,000 searches. Lookups (codes, addresses, quoted phrases)
pass without it, so they should skip it. If the reranker is slow or down, show the merge's
order.

1. **Scoring the Enron queries with the chosen setup.**
   In stage 2, `deep`, `rerank` and `grade-top` also cover the 120 Enron known-item queries
   (20 a style), and report them apart from the personal ones. The Enron mark then judges the
   chosen setup under the owner's rule. If the graded results are missing, stale or don't
   cover them, it judges the index's own hybrid strictly, as before, and the report says so.
   The topic marks still judge the index's own hybrid. Stage 1's saved work is unaffected.
2. **Stage 2a (about 118k messages, with Enron)** tests the setup at scale. Expect about $14
   to $18 with Haiku 4.5, $23 at worst (the plan's $8.25 leaves out reranking and grading),
   and 9 to 14 hours unattended. Ask the owner before starting it. Enron goes into the same
   index, so stage 1 can't be cleanly measured again afterwards.

### Stage 2a: the commands, in order

Run them from `spikes/search/`. Each needs `LLM=haiku-4-5 VECTORS=real`, and all but the
first need `STAGE=stage2a`.

| | Command | Where | Notes |
| --- | --- | --- | --- |
| 1 | `make spike-stage2a LLM=haiku-4-5 VECTORS=real` | CodeBuild | Everything up to `cold`, then a report |
| 2 | `make spike-run STEP=deep STAGE=stage2a LLM=haiku-4-5 VECTORS=real` | CodeBuild | **Not until `cold` has finished**: its searches would wake the index |
| 3 | `make spike-local STEP=rerank-price STAGE=stage2a LLM=haiku-4-5 VECTORS=real RERANK_CAP_USD=2` | local | Read-only |
| 4 | `make spike-local STEP=rerank STAGE=stage2a LLM=haiku-4-5 VECTORS=real RERANK_CAP_USD=2 ALLOW_OFFSHORE=1` | local only | Sends personal mail to Oregon: with the owner's agreement |
| 5 | `make spike-local STEP=grade-top-price STAGE=stage2a LLM=haiku-4-5 VECTORS=real` | local | Read-only |
| 6 | `make spike-local STEP=grade-top STAGE=stage2a LLM=haiku-4-5 VECTORS=real` | local, or `spike-run` | `LLM_CAP_USD=` works only locally |
| 7 | `make spike-local STEP=report STAGE=stage2a LLM=haiku-4-5 VECTORS=real` | local | The verdict. The one from command 1 uses the original rule, and may well read RED |

- **The reranking cap.** Up to 381 personal and about 100 Enron requests (lookups aren't
  sent) come to about $0.95, and each style topped up adds up to $0.10. That can pass the
  default $1 cap, so 3 and 4 raise it to $2. The most it accepts is $3.
- **The Enron additions** cost about $0.20 of reranking (at most $0.24) and an estimated $0.50
  to $1.50 of grading, depending on how many queries miss. Commands 3 and 5 give real prices.

If the setup falls short after all:

- **Improve the vector half** (another embedding model, or other chunking). This means
  re-embedding, and is aimed at the 22% of paraphrase answers that reranking can't
  reach. Cohere Embed v3 is available in-Region in Sydney.

Rerank models listed for this account, in Regions the organisation already permits:

- Cohere Rerank 3.5: us-west-2 and us-east-1.
- Amazon Rerank 1.0: us-west-2.

Both send queries and candidate text to the US. Tokyo
isn't a permitted Region. The models were listed on 2026-12-24 with
`ListFoundationModels`. Only Cohere Rerank 3.5 in Oregon has been tried; the owner has
approved using Oregon for the spike, and tests up to $50 in total.

Plan on Haiku 4.5: Haiku 5.5 won't be available to this account for the foreseeable
future. Haiku 4.5 costs about ten times as much, which also makes it a dear way to
rerank every search in production.

### The rerank test: results (2026-12-24)

The expected email only (strict), in the first 1, 3 and 10:

| Style | hybrid | split | rerank-50 | rerank-100 |
| --- | --- | --- | --- | --- |
| paraphrase | 8 / 24 / 46% | 34 / 42 / 58% | 40 / 54 / 62% | 38 / 54 / 62% |
| meaning | 14 / 32 / 64% | 40 / 65 / 77% | 48 / 71 / 78% | 47 / 68 / 78% |
| sender | 20 / 38 / 58% | 32 / 44 / 58% | 38 / 60 / 74% | 38 / 60 / 74% |

- **Sender gains most:** +16 points over split in the top 10 (95% interval 4 to 28).
- **Paraphrase and meaning hardly move in the top 10** against split: +4 (-6 to 14) and
  +1 (-7 to 9). Paraphrase stays under its 70% mark on the strict count. Its top 3 is 12
  points higher, not tested for significance.
- **50 candidates do as well as 100**, and send half the text.
- **Most of the gain at the top is the merge**, which costs nothing: the index's own
  hybrid puts the expected email first for 8% of paraphrase queries, split for 34%.
- A request took 0.47 s (p50) and 0.67 s (p95) from where the step ran, not from Sydney.
- It cost $0.40. The first request accepted the model's licence on AWS Marketplace.

### How the rerank test works

This describes the first run. The step now also covers keyword, codes and filters queries
that aren't lookups, with 50 candidates each, and never sends a lookup.

The `rerank` step (`searchspike/rerank.py`) sends the 200 paraphrase, meaning and
sender queries to Cohere Rerank 3.5 in Oregon (us-west-2), each with its best 100
candidates from the saved text and vector top 100s. It scores the first 50 and all 100,
reordered, against hybrid and split. It makes no Claude call: a result the judge never
saw leaves its query undecided, so the accepted figures will be ranges.

1. `make spike-local STEP=rerank-price LLM=haiku-4-5` prices it. Read-only, and sends
   nothing to Oregon.
2. With the owner's agreement, `make spike-local STEP=rerank LLM=haiku-4-5 ALLOW_OFFSHORE=1`.
   Without `ALLOW_OFFSHORE=1` it refuses. It never runs in CodeBuild.
3. `make spike-local STEP=report LLM=haiku-4-5` adds it to the report. The verdict
   doesn't change.

What to know before running it again:

- **What leaves Australia:** the 200 queries, and for each candidate the subject, sender,
  date and start of the body, at most 1,200 characters with the query. AWS says it doesn't
  [share prompts with model providers or train on them](https://repost.aws/knowledge-center/amazon-bedrock-model-data-use),
  and the model has [no cross-Region routing](https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-cohere-rerank-3-5.html).
- **Cost: about $0.40.** That is $0.002 a query with up to 100 documents of up to 500
  tokens ([pricing](https://aws.amazon.com/bedrock/pricing/), and the us-west-2 price list,
  2026-12-24). The step has its own $1.00 cap and ledger
  (`state/vectors=real/rerank-stage1.json`). Every query's scores are saved, so a rerun
  is free.
- **The first request subscribes the account** to the model on AWS Marketplace and
  [accepts its licence](https://docs.aws.amazon.com/bedrock/latest/userguide/model-access.html).
  Unless the account already has it, the role needs `aws-marketplace:Subscribe`,
  `Unsubscribe` and `ViewSubscriptions` as well as `bedrock:InvokeModel` in us-west-2.
- **Check that Bedrock invocation logging is off in us-west-2** first. It is set per
  Region, and `spike-preflight` only checks Sydney:
  `aws bedrock get-model-invocation-logging-configuration --region us-west-2`.

### Graded against the owner's rule: results (2026-12-24)

Pass rate, with set-aside queries counted as fails (the mark's figure):

| Style | Mark | hybrid | split | rerank-50 | rerank-100 |
| --- | --- | --- | --- | --- | --- |
| keyword | 90 | 96.7 | 96.7 | | |
| codes | 85 | 100 | 98 | | |
| filters | 90 | 96.7 | 96.7 | | |
| sender | 85 | 76 | 74 | 86 | 86 |
| paraphrase | 70 | 66 | 66 | 80 | 78 |
| meaning | 70 | 73 | 84 | 84 | 83 |

- **The index's own hybrid is RED under both rules.** The original fails paraphrase (46%) and meaning
  (64%); the new one fails paraphrase only. Sender is amber, as is M3 rare word (84%
  against 90%).
- **Reranking removes paraphrase's outright fails:** 9 of 50 for hybrid and split, 1 for
  rerank-50. Passes within the top 3 go from 44% (hybrid) and 50% (split) to 72%.
- **It pushes partial matches down.** For missed paraphrase queries, 74% of rerank-50's
  results grade at least as high as the expected email, against 39% for split.
- **On this rule split beats hybrid on meaning only** (84% against 73%).

How far to trust it:

- Samples are small: at 50 queries, rerank-50's 80% has a 95% interval of 67% to 89%, and
  its 86% on sender would miss the mark with one fewer pass. No paired test was run on these rates.
- **The grader is not steady.** In 19 of the 61 queries graded in several batches, the
  expected email's grade differed between batches. The lowest is used, which sets more
  queries aside.
- It graded none of 217 decoys a full match (5 partial), but decoys are easy.
- It didn't give the expected email full marks for 21 of 41 missed meaning queries, 9 of
  29 paraphrase and 9 of 23 sender. Those queries are the set-asides.
- **The owner's check of 21 grades, made without seeing them:**

  | Model's grade | Owner: full | Owner: partial | Owner: none |
  | --- | --- | --- | --- |
  | 2 | 7 | 0 | 0 |
  | 1 | 3 | 4 | 0 |
  | 0 | 2 | 4 | 1 |

  The grader's full matches hold up, so the passes are believable. Its errors were all too
  harsh, so the true pass rates are probably higher, set-asides included. The sample is
  small: 7 of 7 has a 95% interval of 65% to 100%. The owner gave one full match for a
  search on a number without checking the number was there, and marked as partial an email
  that said the opposite of the search.

It cost $2.12, against an estimate of $2.02.

### How the grading step works

The `grade-top` step (`searchspike/gradetop.py`) applies the owner's rule, set out in full
in [SEARCH-SPIKE.md](SEARCH-SPIKE.md), "Pass marks". It grades the top 10s that missed: all
six styles for hybrid and split, and the reranked lists for paraphrase, meaning and sender.
If a query's own email doesn't match every part, the query is set aside, and counts as a
fail in the mark. Without its result, the verdict uses the original rule. Rerunning
`rerank` or `deep` later makes it stale.

1. `make spike-local STEP=grade-top-price LLM=haiku-4-5` prices it. Read-only.
2. `make spike-local STEP=grade-top LLM=haiku-4-5`. If the price passes the $16 cap, it
   refuses; `LLM_CAP_USD=<dollars>` (at most 30) raises the cap for that one run, within
   the total the owner approved.
3. `make spike-grade-check LLM=haiku-4-5`: the owner's own check of 21 grades. Theirs only.
4. `make spike-local STEP=report LLM=haiku-4-5` gives the verdict under both rules.

Reranked lists come from `rerank`'s saved scores: nothing is sent to Oregon, and
`ALLOW_OFFSHORE` isn't needed.

## What exists, and how not to rebuild it

All in the AWS account that holds the old JMAP test environment, in
ap-southeast-2. Every resource is tagged `Name`, `Application=jmail-spike` and
`jmail:spike=search`.

- **Spike bucket** `jmail-spike-search-<account>`, about 560 MB. It holds:
  - checkpoints and lineage under `state/`;
  - parsed mail and embeddings;
  - generated queries, judgements and topics;
  - every model reply, cached under `llm-cache/`;
  - results under `results/vectors=real/<scheme>/stage1/`.
- **S3 Vectors bucket**, with two indexes:
  - `spike-chunks` (run 2);
  - `spike-main` (run 1, one vector per message). Not needed any more; it could be
    deleted to save storage.
- **CodeBuild project** `jmail-spike-search` (ARM small; concurrent build limit 1).
- **Step Functions state machine** `jmail-spike-search`, which drives builds.
- **AWS Budget** alarm on the account.
- **State bucket** `jmail-spike-tfstate-<account>`, made by
  `make spike-state-bucket` outside Terraform. It holds Terraform's state
  (`search/terraform.tfstate`) and a copy of `infra/spike.tfvars` and `local.mk`
  under `config/`. Teardown deletes it last.
- Standing cost is S3 and S3 Vectors storage only, a few cents a month.

**Rules that keep reruns free:**

- **Always pass `LLM=haiku-4-5`.** The Makefile defaults to `haiku-5-5`. All
  existing work was made with Haiku 4.5. Under another model it counts as stale,
  and the run stops or rebuilds.
- **Never pass `FRESH=1`** unless you mean to throw work away and pay for it again.
  Without it, stale artifacts make a step stop rather than rebuild.
- Keep the chunk settings at their defaults (`INDEX=spike-chunks`,
  `CHUNK_UNIT=slice`, `CHUNK_CHARS=4000`, `CHUNK_OVERLAP=2`, `CHUNK_ELIDE=fixed`,
  `SUBJECT_VECTOR=1`). Other settings need a new index and new embeddings.
- `make spike-stage1 LLM=haiku-4-5` replays from checkpoints. Every finished
  step, and every current result (M1 latencies and the cold probes included), is
  reused, not measured again: a replay is fast and changes nothing.
- No make flag measures again. `FRESH=1` only rebuilds results that are *stale*.
  For new latency evidence (after changing search code, say), delete the saved
  result first; `_bench` and `cold` in `searchspike/evaluate.py` name the keys. The
  cold probes then take about 3 hours of free idle.
- **Haiku 4.5 ledger for stage 1: $15.62 of a $16 cap** (in
  `state/vectors=real/llm-stage1.json`). The cap counts every run of the stage, and
  the run stops before passing it.
- Whole spike spend so far is about $19–20: Haiku $15.62, reranking $0.76, Titan embeddings about
  $0.56, CodeBuild about $2–3. The monthly budget is $90.

## Moving to another machine

Terraform's state, `infra/spike.tfvars` and `local.mk` are kept in the state
bucket, so nothing needs copying by hand (see "State and config in S3" in the
runbook). Never commit `spike.tfvars` or `local.mk`.

On the new machine:

- Install `uv`, Terraform 1.10 or later and the AWS CLI. Log in with AWS SSO for
  the account's profile. Sessions expire every few hours, and the builds keep
  running while you're logged out.
- In `spikes/search/`, run `make spike-config-pull AWS_PROFILE=<profile>`. The
  profile is needed on the command line this once, since `local.mk`, which
  normally sets it, isn't there yet.
- Run `make test`, then `make spike-status`. Terraform's state comes from the S3
  backend: the first target that needs Terraform connects `infra/` to it.
- After changing `spike.tfvars` or `local.mk`, run `make spike-config-push`.

In a Claude Code cloud session, the environment installs the AWS CLI and Terraform.
Unset the placeholder `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` first: they
override any profile. Put the SSO settings in `~/.aws/config`, run `aws sso login
--no-browser --use-device-code`, and give the owner the link and code to approve.
Use the read-only role unless the owner has approved a write.

The state was migrated into S3 on 2026-12-24, and `make spike-plan` against it
showed no changes. Don't run `make spike-state-migrate` again. Local
`infra/terraform.tfstate*` files on the original laptop are no longer used.

## Make commands

Run from `spikes/search/`. Commands marked *writes* need the owner's approval
first.

| Command | What it does |
|---|---|
| `make test`, `make lint` | Offline tests and checks. |
| `make spike-status` | The latest run: state, current build, progress per step, last log lines. Read-only. |
| `make spike-logs` | Follows the build log live. Read-only. |
| `make spike-inventory` | Lists everything the spike created, by tag. Read-only. |
| `make spike-stage1 LLM=haiku-4-5` | *Writes.* Starts a stage 1 run; finished work is reused. |
| `make spike-run STEP=<step> STAGE=stage1 LLM=haiku-4-5` | *Writes.* Runs one step in CodeBuild through the state machine. Uploads the current code first. |
| `make spike-local STEP=<step> LLM=haiku-4-5` | Runs one step on this machine against the same S3 data. Writes if the step does. |
| `make spike-local STEP=merge LLM=haiku-4-5` | *Writes* its result only. Re-scores M4's saved lists under other merges and routers. Free. Done for run 2. |
| `make spike-local STEP=deep LLM=haiku-4-5` | *Writes* its result only, now that its lists are saved: a rerun re-scores them. From scratch it searches again and calls Titan (cents). |
| `make spike-local STEP=judge-top-price LLM=haiku-4-5` | Prices the `judge-top` step from its real prompts. Read-only, no model call. |
| `make spike-local STEP=judge-top LLM=haiku-4-5` | *Writes*, and calls Bedrock. Judges every result in the top 10s that missed. Done for run 2; a rerun reuses every saved reply. |
| `make spike-judge-check LLM=haiku-4-5` | *Writes* counts only. The owner's own check of the judge. It shows personal mail: for the owner only, never an agent. Run on 2026-12-24. |
| `make spike-local STEP=rerank-price LLM=haiku-4-5` | Prices the `rerank` step from its real requests. Read-only, and sends nothing to Oregon. |
| `make spike-local STEP=rerank LLM=haiku-4-5 ALLOW_OFFSHORE=1` | *Writes*, and **sends personal queries and email excerpts to Oregon**: only when the owner agrees to it. `RERANK_CAP_USD=` (at most 3) replaces its $1 cap for this run. Run on 2026-12-24. |
| `make spike-local STEP=grade-top-price LLM=haiku-4-5` | Prices the `grade-top` step from its real prompts. Read-only, no model call. |
| `make spike-local STEP=grade-top LLM=haiku-4-5` | *Writes*, and calls Bedrock. Grades the top 10s that missed against the whole query; M4's marks then use it. `LLM_CAP_USD=` raises the cap for this run, if the owner agrees. Run on 2026-12-24. |
| `make spike-grade-check LLM=haiku-4-5` | *Writes* counts only. The owner's own check of the grades. It shows personal mail: for the owner only, never an agent. Run on 2026-12-24. |
| `make spike-local STEP=filtered-price STAGE=stage2a LLM=haiku-4-5 VECTORS=real` | Prices `filtered` and `filtered-rerank`. Read-only, and sends nothing to Oregon. |
| `make spike-run STEP=filtered STAGE=stage2a LLM=haiku-4-5 VECTORS=real` | *Writes.* Tests broad filters split into date windows ("Filtered search in date windows" above). |
| `make spike-local STEP=filtered-rerank STAGE=stage2a LLM=haiku-4-5 VECTORS=real RERANK_CAP_USD=2 ALLOW_OFFSHORE=1` | *Writes*, and **sends personal queries and email excerpts to Oregon**: only when the owner agrees to it. |
| `make spike-local STEP=report LLM=haiku-4-5` | *Writes.* Rebuilds the report from the saved results. |
| `make spike-stop` | *Writes.* Stops the running execution, then its build. Rerun the same command to resume. |
| `make spike-review` | The owner's own review of M4 misses. It shows personal mail: for the owner only, never an agent. |
| `make spike-plan`, then `make spike-infra` | *Writes.* Terraform changes: review the plan before applying. |
| `make spike-config-push` | *Writes.* After changing `spike.tfvars` or `local.mk`. |
| `make spike-teardown` (`DRY_RUN=1` to list) | *Writes.* Deletes everything, the state bucket last. |

To watch a long run, use `make spike-status` every hour or so. Check:

- the run is still RUNNING, or SUCCEEDED;
- the log shows no errors or throttling;
- the Haiku ledger (`state/vectors=real/llm-stage1.json` in the spike bucket)
  isn't climbing unexpectedly.

AWS SSO sessions expire after a few hours. Builds keep running, but status
commands fail until you log in again.

## Things learned the hard way

- CodeBuild kills builds at about 45 minutes whatever the timeout says. Builds stop
  8 minutes early and hand over through `SPIKE_NEXT`. The state machine loops up
  to 60 iterations, and two stalls fail the run.
- S3 Vectors metadata limits are measured as serialised JSON (40 KiB filterable,
  100 KiB total). The code keeps a 1 KiB margin.
- One vector per message was a mistake. jmap-service-email chunks deliberately.
  The spike now mirrors its text chain, and deviations are switchable and
  recorded. Before skipping something a sibling `jmap-service-*` repo does on
  purpose, find out why it does it.
- Leakage-guard rejections for meaning and sender queries are high. Generation
  makes 2 attempts and grows its pool up to 1,000 candidates.

## Working rules carried over

- This repo is public. Never commit:
  - personal mail, generated queries, model replies or per-query results (the
    aggregates above are fine);
  - AWS account IDs, profile or SSO names, or credentials.
- Prefer Australia for personal mail (`au.` profiles or in-Region models). Going
  outside is fine when there's a real need: say why, and ask the owner first.
- An agent never reads personal mail content into its conversation: no bodies,
  subjects, addresses, generated queries, model replies or per-query results.
  Aggregates only: counts, rates, latencies, costs. When downloading result
  files to compute aggregates, print numbers only, and delete the files
  afterwards. Mask 12-digit account IDs in anything shown.
- Get explicit approval before AWS writes, `terraform apply`, starting builds or
  Bedrock calls.
- Everything the spike creates is torn down at the end (`make spike-teardown`,
  then `make spike-inventory` to confirm), including the runner and the state
  machine.
- Changes go through a PR. Codex reviews each PR; reply to every comment and fix
  or explain it. Codex reacts 👀 while reviewing and 👍 when it has nothing
  more. If no review starts, comment `@codex review`. The repo owner merges.
- Write changes test-first, and run `make test lint` before pushing.
- Every AWS resource carries `Name` and `Application=jmail-spike` tags.
- Commits are signed through 1Password's SSH agent. A commit can hang waiting
  for approval: if it does, stop and ask the owner.

## Later

- Stage 2b (the rest of Enron), if 2a calls for it.
- Optional human review of M4 misses: the owner reads their own mail; tooling is
  `make spike-review`.
- Teardown.
