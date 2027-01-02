# Search design

How search works in jmail-core, whichever candidate is chosen in
[ARCHITECTURE-CANDIDATES.md](ARCHITECTURE-CANDIDATES.md). It is the starting
point for the search part of the detailed design.

It rests on the [search spike](spikes/SEARCH-SPIKE-STATUS.md), which ran in
December 2026 and was torn down on 2026-12-25. The spike's verdict was red, on
filters. The owner kept S3 Vectors anyway, with broad filters split into date
windows (see "Decided" in the candidates document).

Two labels are used throughout:

- **As tested:** what the spike's code did when it measured the results below.
  The code in [`spikes/search/searchspike/`](../../spikes/search/searchspike/)
  is the source of truth.
- **Proposed:** what production should do, but nobody has measured.

## In short

1. **Each account has its own S3 Vectors index**, holding several vectors a
   message and one full-text document a message.
2. **A lookup** (a code, an address or a quoted phrase) goes to the index's own
   hybrid search, and its order is final.
3. **Any other search** runs a text query and a vector query, merges the two
   lists in our code, and has Cohere Rerank 3.5 reorder the first 50.
4. **A vector query whose filter matches more than about 100 vectors is split
   into date windows** of at most 100. The database supplies the counts. That is
   **one more query for each 100 matching vectors**: about 33 at the most tested,
   but it would be over 570 for a year of a mailbox like ses-mail. So production
   [stops at 3,000 vectors](#filters), and says how far back that was.
5. **Listing never touches S3 Vectors.** Anything with no text to search for
   comes from the database.

```mermaid
flowchart TD
  Q[search request] --> T{any search text?}
  T -->|no| DB[(database<br/>list by filter)]
  T -->|yes| L{lookup?}
  L -->|yes| EL[embed query, Titan V2]
  EL --> HY[S3 Vectors hybrid,<br/>exactly the results wanted]
  L -->|no| E[embed query, Titan V2]
  DB -.->|vector counts by date| W
  E --> W[vector query, or<br/>date windows if broad]
  L -->|no| BM[one full-text query]
  W --> M[our merge,<br/>first 50]
  BM --> M
  M --> R[Cohere Rerank 3.5<br/>us-west-2]
  R -.->|slow or down| O[merged order]
  R --> C[recheck labels and read state,<br/>highlight, group by thread]
  O --> C
  HY --> C
```

## The index

**One index per account and embedding setup.** An index is an IAM resource, so
its ARN is what keeps accounts apart, and deleting it deletes the account's
search data. Every message type shares the account's index, told apart by the
`type` field, because one search covers all types. A change to the embedding
model, dimensions or chunking needs a new index, not a mixed one.

| Setting | As tested | Source |
| --- | --- | --- |
| Data type and dimensions | `float32`, 1,024 | `aws.py` (`S3VIndex.create`) |
| Distance metric | cosine | `aws.py` |
| Index mode | `ENHANCED`, which full text and pre-filters need. The code never sets it: `create` only passes the full-text fields, and the index was found to be `ENHANCED` afterwards. Check it on every new index | [status](spikes/SEARCH-SPIKE-STATUS.md#stage-2a-first-results-and-filtered-search-2026-12-25) |
| Embedding model | `amazon.titan-embed-text-v2:0`, on demand in ap-southeast-2, `normalize: true` | `config.py`, `aws.py` (`TitanEmbedder`) |
| Longest text embedded | 30,000 characters; if Titan refuses it for tokens, halved until it fits | `config.py` (`EMBED_MAX_CHARS`) |

**In production** (built 2027-01-01, step 6.2 of the plan, in
[`internal/kernel/searchindex`](../../internal/kernel/searchindex/searchindex.go)):

- **`enrich` makes the index** when the first message of an account is stored, and looks each time that it is there and as it
  should be: `ENHANCED`, with the fields below. If not, the message fails and is tried again, and then an alarm goes off. So old
  accounts get one too, and so does an account after `make reset`. That `jobs` would make it when an account is set up is
  superseded (the owner, 2027-01-01). **An account with no mail has no index,** and a search there finds nothing.
- **Its name is `<account>-v1`.** What can't be changed in an index needs a new one, `-v2`, which can be filled beside it.
- **`enrich` fills it** with each new message, as [below](#what-enrich-does). Mail from before that is 6.5's.

### What `enrich` does

Built 2027-01-01, step 6.4 of the plan. For each message that is stored, or [changed](architecture/CLIENT-NEEDS.md#changing-and-deleting-a-note)
(11.2), `enrich`:

1. **Looks whether the message is marked as indexed,** in its [`INDEX` row](architecture/DATA-MODEL.md#account-rows-threads-and-messages).
   The mark says which index it is for, and when that index was made, as one that was deleted and made again is empty. So an
   event that comes twice costs nothing the second time, and a mark from an older index counts for nothing. It also names
   the file with the message's envelope, which every change gives a new one, so a changed message is indexed again. The version of
   its content wouldn't do, as a message that is changed back has the same one as before. A mark from before 11.2 names none, and
   counts for a message that was never changed.
2. **Reads the message's stored envelope and `content.json`.** The envelope has every recipient, and the row only the first.
   If the message is gone, as after a reset, there is nothing to do.
3. **Gets a vector for each chunk from Titan,** 4 at a time. If Titan refuses a text for its tokens, the text is halved and
   sent again, down to 500 characters. An empty one is sent as a space.
4. **Stores the vectors,** up to 100 in a request. The one with the text comes last, so that a message found by its words is
   all there. If the message was changed, it then deletes the vectors that only older versions had.
5. **Marks the message.** If anything fails before that, all of it is done again with the next try.
6. **Looks whether the message changed meanwhile,** if it is one that can, and then does all of it again. So when two run at once
   for two versions, the index ends up with what the message says now. If one of them fails, its next try doesn't go by the mark,
   which the other may have written.

- **The log has only IDs, how many vectors there are, and how many tokens Titan counted.**
- **A message has no limit on its vectors** (the owner, 2027-01-01). The longest `content.json` can make about 750, as long
  paragraphs can leave room for only one new one in each chunk. That would cost about 2 US cents. So `enrich` has 120 seconds:
  with a stand-in for Titan that takes 0.2 seconds for each text, 742 vectors took 38.
- **It has 128 MB, which is enough.** Measured in AWS (test, 2027-01-01), it used 91 MB with a short message, and 104 MB with
  the longest, whose 734 vectors took 19.7 seconds.

As tested, all mail was in one index of email only, and Enron mail was put in
the same index as personal mail. An index per account, and other message types,
are proposed.

### Vectors: several to a message

As tested, with the scheme the spike calls `chunks1-slice-4000-2-fixed-subj`
(`chunks.py`, `textchain.py`):

- **Clean the body:** strip HTML, drop quoted lines (`>`), reply headers and
  what follows them, signatures, UUIDs, long hex strings and version strings,
  and cut URLs to their domain. Markers count only at the start of a line.
- **Cut it into chunks** of whole paragraphs, up to **4,000 characters**, each
  starting with the last **2 paragraphs** of the one before (none, if that one
  had only two or fewer). A longer single
  paragraph is a chunk of its own (one over 100,000 characters is split).
- **Put a header in front of every chunk** before embedding it: `Subject:`,
  `From:` (name and address) and `To:` (addresses, with Cc and Bcc) lines, then
  a blank line. The header isn't counted in the 4,000.
- **Add one vector for the subject alone.**
- **Keys** are `<message>#0`, `<message>#1` and on, and `<message>#subject`. A
  message with an empty body still gets `#0`.

Stage 1 averaged 1.15 chunks and 2.15 vectors a message (at most 22 chunks);
stage 2a, 255,141 vectors for 122,972 messages. So 100 vectors is roughly 50
messages.

**In production** (built 2026-12-31, step 6.3 of the plan, in
[`internal/kernel/chunks`](../../internal/kernel/chunks/chunks.go)) it is the same but for these, none of
which has been measured. `ingest` counts a message's vectors with that code as it stores the message, and `enrich` makes
them with it, so that the counts are right. Changing what it gives needs a new index for every account, and the vectors
counted again.

- **The body is `text.body` of [`content.json`](architecture/TYPE-CONTRACT.md#contentjson), as it is.** The message's
  type has taken out the HTML, quotes and signatures already. The tested code would also drop all that follows a line
  that starts with `From:`, and so the text of a forwarded email. Links, IDs and versions are cut as tested.
- **A paragraph over 4,000 characters is cut** where a sentence ends, or else a word. As tested, it stayed whole, and
  what came after the first 30,000 characters, or fewer if Titan refused it, wasn't embedded at all.
- **4,000 is a firm limit**, not counting the blank lines between paragraphs. As tested, the repeated paragraphs could
  take a chunk past it. Now those that don't fit with the next paragraph are left out.
- **`To:` has the first 10 recipients, and the subject its first 1,000 characters.** They are in every chunk, and
  1,000 recipients took about 26,000 characters. Filters on recipients aren't affected.

The existing `jmap-service-email` indexer also adds a vector for a summary. The
spike had no summaries, so whether one helps is unknown.

### Full-text fields

The full text is on chunk 0 only, so BM25 scores one document a message. As
tested, every text query searches all nine fields at once (`metadata.py`):

| Field | Analyzer | Holds |
| --- | --- | --- |
| `subject` | English | the subject, up to 2 KB (also filterable) |
| `body_en` | English | the body, up to 32 KiB, quoted text included |
| `body_std` | standard | the same text |
| `body_de`, `body_fr`, `body_es`, `body_ja` | that language's | the same text, only in the field of the language detected, if it is one of these |
| `codes` | standard | extracted codes, addresses and numbers (below) |
| `from_display` | standard | the sender's display name |

**In production there are six fields, and only the account's own language has rules** (the owner, 2027-01-01). This
supersedes the four other languages above, and the tenth field below:

| Field | Analyzer | Holds |
| --- | --- | --- |
| `subject` | the account's language | as tested |
| `body` | the account's language | the body |
| `body_exact` | standard | the same text. It finds the words of any language, as they are written |
| `codes`, `from_display` | standard | as tested |
| `joined_words` | standard | only the parts of words that a dot or an apostrophe joins, such as `budget` and `xlsx` |

- **The text is the message's full one, with quotes and signatures** (the owner, 2027-01-01), as tested. The vectors are of
  the short one. So a word finds the replies that only quote it too.
- **The body is its first 32 KiB,** as tested, and codes and joined words come from all of it. If all that doesn't fit in the
  100 KB that a vector may have, the codes are cut first, then the joined words, each to no less than 4 KB, and then the body.

- **"The user will have a preferred language it should all be in"** (the owner). A fixed set of languages would be wrong for
  somebody. Nothing is translated. Mail in another language is found by its exact words and by meaning, and what is lost is
  finding other forms of its words. That hasn't been measured.
- **AWS has rules for ten languages.** For another, such as Māori, `body` isn't searched, as it would be the same as
  `body_exact`, and the subject has the standard analyzer.
- **No call changes an account's language yet.** The step that adds one has to change the analyzers of `subject` and `body`
  too. Until they fit the language, `enrich` refuses the index. AWS can do it with the text that is there: take the field's
  setting away, and add it again.
- **Which fields can't be filters is fixed when an index is made,** and a field that can be one has at most 2 KB. So another
  long field needs a new index.

From the spike:

- A field's analyzer can't be changed afterwards, but by taking it away and adding it again, which builds it anew.
- The language detector is crude: it counts stopwords. Dutch and Māori use
  `body_std`.
- `subject` is text-searched only on chunk 0. The other vectors carry it as
  `msg_subject`, or each would count as another document.
- **Proposed, and superseded by `joined_words`: a copy of the text with words split at dots and apostrophes.**
  The index treats such a pair as one token: 15 of the 24 misses in the
  400-word rare-word sample were joined words. It is untested. It would be the
  tenth full-text field, and S3 Vectors allows ten, so adding it leaves no room
  for another language or type unless one is dropped.

### Codes

At intake, `codes.py` takes these from the subject and body and writes them,
lower-cased and without repeats, to the `codes` field:

- **Email addresses:** whole, the part before the `@`, that part up to any `+`,
  the domain, and the domain's first label.
- **Money amounts** after `$`, `€`, `£` or `¥`: without commas, and with cents if
  given.
- **Codes:** tokens with a digit in them, including groups joined by `-`, `/`
  or `.`. Each is written whole, with the joiners removed, without its last
  group, by group, and split between letters and digits. So `B-213` also gives
  `b213`, `b` and `213`. Plain numbers under 5 digits are left out.

### Filter metadata

| Field | As tested | Proposed |
| --- | --- | --- |
| `type`, `from`, `to` (To, Cc and Bcc), `date` (epoch seconds), `threadId` | on every vector | the same |
| `msg` (the message's key), `chunk`, `kind` (`body` or `subject`) | on every vector | the same: windows and message filters use them |
| `labels`: those marked `indexed`, which are the user's own | on every vector | **the same, since 2026-12-27**: [why](architecture/ORGANISING.md#labels-are-in-the-search-index). A change rewrites every vector of the thread (3 gets and 1 put for a 100-message thread of 207 vectors) |
| `read`, `flagged`, and the thread's place | the first two, on every vector | **left out**: they change too often to rewrite the vectors each time |
| `set` | which test corpus | not needed |

**In production** (6.4) the fields are as tested, but for these:

- **No `threadId`**, as [it can change](architecture/README.md), and no `labels` yet. They were to come with 6.8, and now
  come with 6.29, which is done with 6.5 (the owner, 2027-01-02). None of the fields that are left out above either.
- **An address has its kind in front,** such as `email#sam@madeup.example`, as the index has every type of message.
- **`from` is a list too,** as a message can have several senders. They come before the recipients when a list has to be cut.

Moving a message between threads changes `threadId`, so whether to index it is
[an open question](ARCHITECTURE-CANDIDATES.md#open-for-detailed-design).

Limits to stay inside: 40 KB of filterable metadata and 100 KB in all on a
vector, counted as serialised JSON (the code keeps 1 KiB spare); 2 KB a
filterable string; 100 filter constraints a query, where each value in a list
counts. A long recipient list is cut to fit, so a filter on a recipient can miss
a message sent to a very large list.

## How a search runs

### In production

Built 2027-01-01, step 6.6 of the plan, in [`internal/kernel/search`](../../internal/kernel/search/search.go). In test, the
first three searches took 0.5 to 0.9 seconds, with few messages in the index.

It follows the steps below, with [filters](#filters) since 6.8, and [reranking](#reranking-in-production) since 6.11.

What was agreed (the owner, 2027-01-01):

- **A search finds threads,** as they are now, each with the IDs of up to 10 of its messages that fit. So "if asked" in
  [step 7](#7-finish-in-the-api) is superseded.
- **Up to 50 threads, and no second page.** So "200+" in step 7 is superseded too.
- **Nothing is cut off for being a poor match,** as a search by meaning always finds something. Each thread says instead whether
  it was found by its words, its meaning or both.
- **Threads in trash and spam are left out,** unless a search [names one of those places](#by-place-label-unseen-and-flagged).
  They are still in the index, so they are dropped afterwards.
- **If the model gives no vector, the search is by words alone,** and the reply says so. It has 3 seconds, with its retries.
- **Marking what matched, and exact phrases, are 6.28.**
- **What was looked for is never logged,** and has at most 1,000 characters.

And these details:

- A search reads at most 100 messages from the merged list. With many in one thread, or in trash, fewer than 50 threads come
  back, even if more would fit.
- An ordinary search asks for its 300 nearest vectors once. The trial asked again when they were of fewer than 100 messages, and
  this doesn't.
- A lookup asks for 50 vectors, as in the trial.
- A thread is where its best message is, after reranking.

#### Filters

Agreed with the owner on 2027-01-02, for step 6.8 of the plan. **Done in test (2027-01-02),** with [the scores of its proof](#the-proof).

- **A message has to fit all of them.** A sender is a whole address, and a search can name up to 10, any of which fits. It is
  compared as the message's type wrote it, capital letters included. Domains and people come with 6.9.
- **Times are of `sortAt`, in whole seconds,** as in the index. `since` is included, and `before` isn't.
- **Words are found over the whole time,** with one query.
- **By meaning, the newest 3,000 vectors that fit are searched in [windows](#4-date-windows-for-broad-filters),** and all that is
  older gets one query, which may miss some. The reply's `completeBackTo` says where the windows stop. To go further, search again
  with that as `before`. If nothing is older, or the filter fits no more than 100 vectors, it isn't there.
- **With a sender, only the vectors of their own mail count,** from [the rows for each address](architecture/DATA-MODEL.md#rows-for-each-address).
  Otherwise all of the account's do, from the rows for each day.
- **A lookup** has the filter in its one query. No windows are made for it, so its half by meaning may miss some of a broad filter
  and the reply doesn't say so. Its words are all found.
- **With no text, a search lists what is from a sender:** up to 50 threads, by their newest such message. This uses only the
  database, so the index needn't have the messages yet. Trash and spam are left out. It reads up to 20
  pages of 50 messages, as many can be in one thread. If it stops at either limit, nothing from before `completeBackTo` is there.
- **Mail from before 6.7 has no rows for its addresses** until 6.5. So it isn't listed, and isn't counted: a search by meaning may
  then miss some of a sender's oldest mail, and not say so.

##### By place, label, unseen and flagged

These are about the thread, and the index has none of them. So core looks up which messages to search first, in
[`named.go`](../../internal/kernel/search/named.go):

- **The thread is in any of the places, and has all of the labels.** Only the account's own labels can be named, and one that isn't
  there or is deleted gets a 404, as for a list.
- **Trash and spam are searched only if they are named.** Threads there are in no other list, so then core reads only the lists of
  the places.
- **Core reads which threads each list has,** and takes the shortest that will do. It reads those threads, and keeps the ones that fit
  everything. Then it reads which messages they have in the time. A thread with one or two messages names them in its own row, so
  only longer ones take another read. All of these reads are consistent, so a change counts at once.
- **Up to 500 messages are named in the search, up to 50 in each query,** together with the sender and the times. So none is left out, and
  there is no `completeBackTo`. If there are none, there is no query and nothing is asked of the model.
  - What is found by meaning is merged by distance. What is found by words is merged by the sum of the scores of its fields. AWS
    doesn't say how it orders them itself, but that gave AWS's own order for all of 8 questions in test (2027-01-02), and a filter
    didn't change any score.
  - A lookup of up to 50 messages is one query, as always. With more, AWS can't merge the groups, so what has the words comes first, and
    then the rest by meaning.
  - By meaning, a query names messages that have up to 100 vectors between them, or one message with more, as more could hide some.
    Core reads each message's number of vectors for that.
- **With over 500, or over 3,000 vectors, these are too many to name.** The same goes if even the shortest list has over 1,000 threads.
  Only `since` makes a list shorter, as a thread with a late message can have early ones too.
- **If there are too many and the search names senders, core starts from the senders' own messages instead** (6.9, agreed with the owner
  on 2027-01-02), as an archive will have too many. It reads those in the time from
  [the rows for each address](architecture/DATA-MODEL.md#rows-for-each-address), and keeps the ones in threads that fit. Up to 500 of them,
  with up to 3,000 vectors, are named as above, and then none is left out.
  - It reads up to 20 pages of 50 messages, as for a list. With more from the senders in the time, it doesn't know them all, and they are
    too many.
  - The place comes first and the sender second, because mail from before 6.7 has no rows for its addresses until 6.5. From the sender,
    such mail isn't found, and the reply doesn't say so.
- **If there are still too many, or no sender, core searches as if without the filters about threads, and drops what doesn't fit.** It looks
  at 300 messages instead of 100, and at 150 vectors for a lookup, and the reply says `incomplete`, without `completeBackTo`.
- **With no text, the list of a sender's threads leaves out those that don't fit.** It misses none, so it is never `incomplete`.
- **At the end, each thread is checked again as it then is.**

#### The proof

[A test](../../deploy-tests/smoke/core_search_proof_test.go) asks 130 questions in `test`, each about an invented message in a
made-up account:

- **100 of the trial's 1,000 messages,** the first of each kind and form: codes, email addresses, other forms of a word, and
  six other languages. They have to be in the first 10 results, and found by their words. In the trial's first stage, all were.
  As there, a question that several messages answer just as well, such as `marae`, is answered by any of them.
- **30 new ones,** each with [a question](../../deploy-tests/smoke/testdata/meaning.json) that has none of the message's words.
  The trial's questions like that were about real mail, and were deleted with it, so these have no earlier score to compare with.

Until the messages are there, as at first and after `make reset`, the test stores them and asks everything. After that, a
deployment asks only 7, of which 3 are by meaning. Codes and addresses aren't reranked, and the other 58 questions cost about 12 US
cents together. To ask all of them again, as after a change to how search ranks:
`SEARCH_PROOF=all rdk-managed/pipeline/deploy-tests.sh test`, which also runs the other tests. The log has the scores.

**Scores** (test, 2027-01-02, with about 130 messages beside those of the other tests), before and after
[reranking](#reranking-in-production):

| Questions | In the first 10, before | Reranked | First, before | Reranked |
| --- | --- | --- | --- | --- |
| Codes, not reranked | 42 of 42 | 42 of 42 | 41 | 41 |
| Addresses, not reranked | 30 of 30 | 30 of 30 | 30 | 30 |
| Other forms of a word | 10 of 10 | 10 of 10 | 10 | 7 |
| Other languages | 18 of 18 | 18 of 18 | 15 | 18 |
| By meaning | 29 of 30 | 28 of 30 | 25 | 23 |

Before, half of the searches took up to 0.52 seconds, and the slowest 0.69, with 4 at once. After, 0.92 and 1.5. The trial's
messages are found as they were. The scores by meaning are for a small account: among more mail, more will be nearer.

**So in this small account, reranking helped and harmed about as much.** Each difference is one to three questions, too few to
judge it by. The one that it lost, "neighbour complaining that our party was too loud", went from 2nd to 24th. The trial, with
far more mail, is still the evidence for it. Ask all the questions again once an account has more mail.

**Filters among many messages** have [a proof of their own](../../deploy-tests/smoke/core_search_many_test.go), which runs only
for `SEARCH_PROOF=filters rdk-managed/pipeline/deploy-tests.sh test`. It stores about 1,550 short messages once, with over 3,000
vectors, in the made-up account `madeup4`, as they would change the scores above. The proof writes that account's rows itself, so
it needs an AWS login that can write to test's table. The tests' login is a member only while it runs. Storing the messages costs
about 15 US cents, worked out and not measured. Then it asks about ten questions: over all dates, from a sender with many
messages, with a label on 50 messages among near misses without it, and in a place with over 500.

**It passed** (test, 2027-01-02): each question found its message, and the replies said how far back the search went, or
`incomplete`, just where they should. To store 1,553 messages took 2 minutes and 47 seconds. In `api`, with 256 MB:

| Search | Took |
| --- | --- |
| Of one second, so with one window | 0.35 to 0.63 seconds |
| From a sender with many messages | 0.5 |
| Over all dates, with over 3,000 vectors | 0.6 to 1 |
| With a label on 50 messages | 0.9 to 1.3 |
| In a place with over 500 messages | 0.8 |
| In a place, with over 400 messages in the time | **2.4 and 4.7** |

The last was slow because core read the messages of each thread on its own. Since then it does that only for threads with more than
two messages, and the same search takes about 1.1 seconds, of which reranking is about 0.5 (test, 2027-01-02).

### 1. Decide what kind of search it is

- **No search text:** list from the database. S3 Vectors has no filter-only
  query, sort by date or count.
- **A lookup:** the text matches the pattern below. In stage 1, 169 of 550
  queries did.
- **Anything else** is an ordinary search.

The pattern (`rescore.py`, `is_lookup`) matches an `@`, a double quote (`"` or
`“`), a word mixing letters and digits, digits joined by `-`, `/` or `.`, or a
number of five or more digits:

```text
@|\"|“|\b(?=\w*\d)(?=\w*[^\W\d_])\w+\b|\d[-/.]\d|\b\d{5,}\b
```

A year alone isn't a lookup, but anything like `2pm` or `Q3` is, even inside a
sentence. How often that sends a plain-language search the wrong way hasn't
been measured. Go's standard `regexp` package has no lookahead, so there the
third part needs a small function instead.

### 2. Lookups: the index's own hybrid

As tested: one `QueryVectors` call with the query's embedding, its text and any
filter. The index merges the two rankings itself.

- **Never sent to the reranker**, so a lookup never leaves Australia.
- **Ask for exactly the number of results wanted.** The hybrid ranking changes
  with top-K: asked for 100, only 23.1% of its top 10s matched those from asking
  for 10. As tested, 10 messages were wanted, so the call asked for 50 vectors
  (3 × 10, but at least 50), and kept each message's best.
- **Quoted phrases are only approximate.** S3 Vectors documents no phrase
  search. A separate test (M3) fetched the top 200 by text and moved exact
  phrases to the front, finding 97%. The chosen setup doesn't include that
  step, so adding it is proposed.
- **A lookup with a broad filter is untested.** Its text half should be
  complete, but its vector half has the limit that date windows work around.

### 3. Ordinary searches: two lists

Both queries carry the same filter and run at the same time. Text is cut to
1,024 characters, S3 Vectors' limit.

- **Text list:** one text-only query over the nine fields (six in production), for the best 100
  messages. Filtered text search was complete for every word the index holds,
  so it is never split.
- **Vector list:** the query is embedded as typed, with the same Titan settings
  as the messages. One query asks for 3 × the messages wanted (at least 50 and
  at most 1,000, so 300 here). Each message counts once, at its nearest vector.
  If that leaves too few messages, it asks again, leaving out those it has, up
  to 5 queries in all. It stops sooner if the filter would pass 100 constraints,
  as each message left out counts as one, and then returns fewer than 100. With a broad filter, date windows replace this query.

**Follow the pages.** `QueryVectors` returns at most 100 results a page,
whatever top-K asks for, so keep calling with `nextToken`. Asking for 300 is
three calls, one after another. A window's 100 fits in one.

### 4. Date windows, for broad filters

**Why they exist.** A vector query with a filter silently returns only part of
its matches once more than roughly 100 to 300 vectors match. At up to 100, all
24 trial filters were complete; at 300, none of 12. A larger top-K changes
nothing. AWS promises "high recall" with filters, not complete recall, and no
documented threshold was found.

**How they work** (`filtered.py`):

- Split the filter's date range into windows of **at most 100 matching
  vectors** (vectors, not messages). Windows meet with no gap, so a message the
  database hasn't counted yet is still searched.
- Never cut a timestamp in two. If one timestamp holds over 100 vectors, name
  its messages in the filter (`msg` `$in`), at most 50 a query. A message that
  itself holds over 100 is split by `chunk`.
- Ask each window for its top 100, with distances returned, **at most 16 queries
  at once**, the text query included.
- Merge the windows by distance, nearest first, keep each message once, and keep
  the first 100.

**So the database must supply vector counts by date** for the messages a filter
matches: each message needs its number of body chunks and whether it has a
subject vector, saved when it is indexed. Counts that are too high are safe and
only add queries; counts that are too low can lose results.

**In production** (built 2027-01-01, with step 6.4 of the plan) each message's row has one number, its body chunks and its
subject vector together. [A row for each day](architecture/DATA-MODEL.md#account-rows-settings-log-and-jobs) has the sum of
its messages', by their time in UTC. Both are saved in the transaction that adds the message, so before its vectors are there.

**Windows in production** (6.8, in [`windows.go`](../../internal/kernel/search/windows.go)):

- Nobody knows when on a day its messages came. So **a day with more than 100 vectors is split into equal times,** one for each
  100, and a busy hour can put more in one. Between 100 and 300, the trial lost little.
- With a sender, the time of each message is known, so a window has more than 100 only if one second has.
- **A message with over 100 vectors isn't split by `chunk`,** and neither is a second with many messages split by `msg`. Few are so
  long, and another message of the same window may be missed then.
- Up to 300 vectors are asked for in each window, not 100, so that a full one doesn't cut off what is found.
- They take at most 15 queries at once, beside the one for words.

**When to split:** as tested, every search in the windows test was split,
whatever its size. Proposed: one plain query up to about 100 matching vectors,
and windows above that. A search with no filter uses the plain query.

**Where to stop splitting** was [decided on 2026-12-26](architecture/README.md#decisions-for-the-owner): at 3,000 vectors, which is
what production does. The trial's code has no cap: each further 100
matching vectors is another query. The most tested was 3,000 vectors, about 1,400
emails at 2.15 vectors each, which took 32 queries on average. A year at
ses-mail's 73 emails a day is about 26,600 emails and 57,000 vectors: over 570
queries, or about 36 rounds of 16. Its time, and whether S3 Vectors would throttle
it, are unknown. The options are in
[Open for detailed design](ARCHITECTURE-CANDIDATES.md#open-for-detailed-design).

### 5. Merge

Weighted reciprocal rank fusion (`rescore.py`, `wrrf`). For each message, with
its rank in each list counted from 1:

```text
score = 0.7 / (1 + rank in vector list) + 0.3 / (1 + rank in text list)
```

- **k = 1 and a vector weight of 0.7.** A message missing from a list gets
  nothing from it. Ties go to the vector list's order.
- Each list gives its first **100 messages**, and the merge's first **50** go to
  the reranker.
- The usual k = 60 is a trap: on short lists its weights only switch between the
  two lists.

### 6. Rerank

| Setting | As tested | Source |
| --- | --- | --- |
| Model | Cohere Rerank 3.5, `cohere.rerank-v3-5:0`, through Bedrock `InvokeModel` with `api_version` 2 | `rerank.py` |
| Region | **us-west-2 (Oregon)** | `rerank.py` |
| Candidates | the merge's first 50 (100 did no better) | `rerank.py` |
| Text sent for each | `Subject:`, `From:` and `Date:` lines, a blank line, then the start of the body, cut so that it and the query come to 1,200 characters. An excerpt is never cut below 600, so a query over 600 characters takes the total past 1,200 | `rerank.py` (`document`) |
| Price | $0.002 a search, for up to 100 documents of up to 500 tokens | `rerank.py` |

The result is the 50 in order of score. Ties keep the merged order.

**Permissions on the index:** the searching role needs `s3vectors:QueryVectors`, and
`s3vectors:GetVectors` too, because a query with a filter or returned metadata
requires both ([research 06](research/06-iam-tenant-isolation.md#4-s3-vectors)).

**The Oregon exception.** The model isn't offered in Sydney. On 2026-12-24 the
owner agreed that everyday searches may send the query and up to 50 email
excerpts to it in Oregon, and on 2026-12-26 that this applies to every account. That leaves Australia, though not AWS. It covers this
model, for this purpose. The rule for anything else is in
[CONCEPT.md](CONCEPT.md#region). What it needs:

- `bedrock:InvokeModel` in us-west-2 on this model, in the role that searches,
  and an organisation policy that allows that Region;
- the model's licence accepted in each AWS account: the first request subscribes
  the account through AWS Marketplace, which takes the permissions listed in the
  [status page](spikes/SEARCH-SPIKE-STATUS.md#how-the-rerank-test-works);
- Bedrock's invocation logging off in us-west-2 too, as it is set per Region.

**If the reranker is slow or down**, show the merged order. Without reranking, paraphrase and
sender searches drop below their marks (66% and 74% in stage 1, against 80% and
86%).

#### Reranking in production

**Done in test (2027-01-02),** with step 6.11 of the plan, in
[`rerank.go`](../../internal/kernel/search/rerank.go) and [`internal/kernel/rerank`](../../internal/kernel/rerank/rerank.go).

What was agreed (the owner, 2027-01-02):

- **The Oregon exception still stands,** also for the real mail in `test`. Sydney still had no such model that day.
- **Trash and spam are never sent,** unless the search names that place. So core first reads which threads the messages are in, and
  drops all that it won't show. Of the rest, the best 50 are sent.
- **The model has 1 second,** retries included. Without an answer, the merged order stays, and the reply has `reranked: false`. That
  is logged, without what was looked for.
- **A deployment to an environment fails if reranking doesn't work there** in three tries, as nobody would notice otherwise.
- **Nothing limits it but the [200 searches an hour](architecture/SECURITY.md#limits).** That is at most about 40 US cents an hour, for one
  person in one account.

And these details:

- **Only an ordinary search that finds at least two messages is reranked.** For a lookup, a list of a sender's mail and a single
  message, the reply has no `reranked`.
- The messages after the 50 follow in merged order.
- **What a message says comes from the index,** with one `GetVectors`, as in the trial. That has up to 1 second of its own before the
  model's, and if it fails, the merged order stays too. A message that the index no longer has comes after the other 49.
- **The 1,200 and 600 are bytes, not characters.** In English that is the same. In other scripts a character can be more than one
  token. AWS counts a text in parts of 500 tokens, and 100 parts are the price of one search. So with 50 texts, even a long search of
  1,000 characters, which can make two parts of each, should cost no more.
- The connection to Oregon is kept between searches. The first search of a new copy of `api` has to open one within the second, so it
  may be the one that isn't reranked. None was in the proof, though 10 searches at once started about 6 new copies.

What was measured in `test` (2027-01-02):

| | Time |
| --- | --- |
| An ordinary search, one at a time, half up to | 1.0 s |
| The same in quotes, so not reranked | 0.42 s |
| The first search after a few quiet minutes | 1.7 s |
| 10 at once, those that new copies answered | 3.1 to 3.6 s |
| The model alone, as AWS counts it in Oregon: half, 95% and the slowest | 0.17, 0.20 and 0.26 s |

**With the model blocked, search still answers.** For 4 minutes the API's role was refused the model. All 61 searches in that time
answered with results in merged order, and the 3 whose `reranked` was read said false. Once the block was gone, it was true again.

### 7. Finish in the API

Proposed, and not part of the spike's search path:

- Recheck place, labels, read state and deletion against the database, and drop what no
  longer matches.
- Group by thread if asked.
- Highlight. S3 Vectors returns no highlights, so the app stems the query and
  the text the same way (Snowball English) and marks matches (`highlight.py` is
  a prototype).
- Show "200+" rather than an exact count for a text search.

## What was measured

Personal mail with Enron added (stage 2a: 122,972 messages), top 10, under the
owner's rule: a search passes if the expected email is in the top 10, or one of
the top 3 matches every part of the search at least as well.

| Style | Mark | Index's own hybrid | Chosen setup |
| --- | --- | --- | --- |
| keyword | 90 | 93.5 | 95.5 |
| codes | 85 | 100 | 100 |
| filters | 90 | 99.5 | 99.0 |
| sender | 85 | 76.0 | 86.0 |
| paraphrase | 70 | 68.0 | 72.0 |
| meaning | 70 | 72.0 | 81.0 |
| overall | 80 | 84.8 | 88.9 |

Sender and paraphrase pass narrowly, on 50 queries each. On Enron's own mail the
chosen setup scored 75.8% against a mark of 80%.

**Broad filters**, 100 searches at each size, dates as the only filter:

| Vectors matched, up to | 100 | 300 | 1,000 | 3,000 |
| --- | --- | --- | --- | --- |
| Recall@10 against exact, one plain query | 99.9% | 99.5% | 88.1% | 86.6% |
| Recall@10 against exact, windows | 99.9% | 99.5% | 99.4% | 98.7% |
| Right emails lost against exact, windows | 0 | 0 | 0 | 0 |
| Queries a search, windows (mean) | 2 | 4.5 | 12 | 32 |
| Search part p95, windows | 0.17 s | 0.19 s | 0.20 s | 0.28 s |

**Latency.** These parts were timed apart in the spike. A whole search is timed in
[Reranking in production](#reranking-in-production):

| Part | Warm p95 | From |
| --- | --- | --- |
| Embedding plus one query, 122,972 messages | 0.44 s (cold: 0.87 s) | Sydney |
| Embedding plus windows, up to 3,000 vectors | 0.28 s | Sydney |
| Reranking 50 | 0.43 to 0.45 s | not Sydney |
| Reading the 50 excerpts, the database's counts, the recheck, the API | not measured | |

The two slow parts add up to about 0.7 to 0.9 s, which leaves room inside the
2-second target. That is a sum, not a measurement.

**Cost:**

- **A search:** $0.002 for reranking. The S3 Vectors queries cost $2.70 a
  million: 33 are under $0.0001, and 570 about $0.0015. Lookups skip the $0.002.
- **An account like ses-mail:** about $0.17 a month now, worked out in the
  [candidates document](ARCHITECTURE-CANDIDATES.md#search-for-one-account-like-ses-mail-costs-about-20-to-40-cents-a-month).
- **Loading 500,000 emails:** about **$7** and 18 hours. Four figures appear in
  these documents:

| Figure | What it is |
| --- | --- |
| $7.43 | Stage 1's projection from measured tokens: embedding plus loading. **Use this one** |
| $1.44 | Stage 2a's projection for loading alone, with no embedding |
| $13 | The first research estimate: 500,000 × 1,000 tokens at $0.026 a million, embedding only |
| $27 | The spike plan's estimate, at 2,100 tokens a message, embedding only |

**Tokens a message** are well under both guesses: stage 1 measured **about 435**,
as printed by the stage 2a run. That gives about $5.70 to embed 500,000 emails, and
about $7 with loading, in line with the projection. Mail with longer bodies would cost more.

## Known limits

- **Queries grow with the filter, without a ceiling:** one for each 100 matching
  vectors, so a filter like "this year" can need hundreds
  ([step 4](#4-date-windows-for-broad-filters)).
- **S3 Vectors returns 100 results a page**, so larger requests take several calls
  in turn.
- **A window isn't guaranteed complete.** 0.3 to 0.8% of windows came back short
  in the three larger sizes. No right email was lost by it. This is why listing
  must come from the database.
- **The reranker sees only the start of an email.** A match deep in a long body
  can be found by a later chunk, and then judged on text that doesn't show it.
- **About a fifth of paraphrase answers weren't in the first 100** of either list
  in stage 1. No merge or reranker can recover those.
- **Rare words joined by a dot or apostrophe** can be missed, and a word that is
  rare in your mail but common elsewhere can be outranked.
- **The reranker costs a dependency** on a second Region and a third party's
  model.

## Untested

- More than one search at a time, and more than 3,000 matching vectors.
- Windows with any filter other than dates.
- Read state. It was an index filter in the spike and won't be in
  production.
- A small label in a large index. Labels were index filters in the spike, but not tested that way.
- An index near 500,000 messages. The largest held 122,972.
- Reranking in an account with a lot of mail, called from Sydney.
- The fallback when the model is slow, rather than refused, in AWS.
- Every message type but email.
- The split-word field, and adding a full-text field to a loaded index.

What the detailed design has to settle is listed in
[Open for detailed design](ARCHITECTURE-CANDIDATES.md#open-for-detailed-design).
