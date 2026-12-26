# Data, commits and sync

Everything here belongs to `jmail-core`. Types reach it only through the
[contract](TYPE-CONTRACT.md).

## Stores

| Store | Holds | Protection |
| --- | --- | --- |
| DynamoDB `directory` | Logins, users, memberships, invites, addresses, account list | Point-in-time recovery, 7 days. Base role only |
| DynamoDB `core` | Account settings, sequence, change log, labels, counts, actions, AI spending | Same recovery. Scoped by account. Stream on |
| DynamoDB `messages` | Threads, messages, label rows, thread keys, address rows | Same |
| DynamoDB `people` | People and their addresses | Same |
| S3 `files` | Raw originals, parts, `content.json` | Versioned, Object Lock (governance): 30 days in prod, 1 in test |
| S3 `staging` | Client uploads not yet in a message | No lock, deleted after 7 days |
| S3 Vectors | One index for each account | Rebuilt from `content.json` |

On-demand billing throughout. **No GSIs or LSIs:** every list is ordinary rows, written in the same
transaction as the change, so lists are always current.

## Keys

Every key outside `directory` starts `A#<acct>#`, which is what per-account credentials match.
Account IDs are lowercase letters and digits. Times in sort keys are zero-padded milliseconds.

### `directory`

| PK | SK | |
| --- | --- | --- |
| `LOGIN#<issuer>#<sub>` | `META`, `ACCT#<acct>` | → user ID, and a copy of each membership so the live-update check needs one read |
| `USER#<user>` | `META`, `ACCT#<acct>` | The user, and each membership with its role |
| `INVITE#<hash of a one-time code>` | `META` | Quota, expiry |
| `ADDR#<kind>#<value>` | `META` | → account. `*@domain` allowed |
| `ACCTS` | `<acct>` | For sweeps and announcements |

### `core`

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `STATE` | `SEQ` | `n`, the account's sequence number, and `epoch` |
| `STATE` | `META`, `USAGE`, `SET#<type>` | Settings, bytes stored, type settings |
| `CHG` | `<n, zero-padded>` | One row a commit: changed IDs, events, who, correlation. Kept 90 days |
| `LABELS` | `<label>` | Name, role, colour |
| `COUNT#<label>` | `<yyyy-mm>` | Threads in the label by month, total and unread |
| `VEC` | `<yyyy-mm-dd>` | Vectors by day, for search windows |
| `ACTION` | `<id>` | State of a requested action |
| `IDEM` | `<key>` | A client's repeated request and its result, 24 hours |
| `PREP` | `<time>#<msg>` | Intake uploads promised but not committed. Swept after 21 days, past the longest queue wait |
| `PURGE` | `<due>#<thread>` | Trash waiting to be deleted, and purges under way. The thread row holds `<due>` |
| `AI` | `<yyyy-mm>` | Tokens and cost |

### `messages`

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `T#<thread>` | `META` | Subject, people shown, preview, summary, labels, flags, `unread`, `lastAt`, `count`, `purging`, `contentRev`, `rev` |
| `T#<thread>` | `M#<sortAt>#<msg>` | Membership |
| `M#<msg>` | `META` | Envelope fields, read state, thread, file list, content in use, vector count, the last 20 `deliveryId`s, `rev` |
| `M#<msg>` | `INDEX` | What has been indexed, and when |
| `L#<label>` | `<lastAt>#<thread>` | Label row. One for each label on the thread |
| `K#<type>#<hash>` | `META` | Thread key → thread, and when last used |
| `AD#<kind>#<value>` | `<sortAt>#<msg>` | Messages to or from an address, with role and vector count |
| `GONE#<msg>` | `META` | Tombstone of a purged message, 90 days |

Core also keeps label rows for `all` (everything but trash and spam), `unread` and `flagged`, so
those lists need no scan.

### `people`

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `P#<person>` | `META` | Name, addresses, whether made automatically |
| `AD#<kind>#<value>` | `META` | → person, names seen |

### `files` object names

`<acct>/<msg>/<file>-<hash>`, for example `…/raw-3f2a`, `…/p1-90cc`, `…/content-7be1.json`. The hash
means a retry after a parser release writes a new name and isn't refused. The commit records which
files are in use. **A file belongs to one
message**, so there is no reference counting, and a purge deletes one prefix. The same attachment
in two emails is stored twice. Attachments also exist inside the raw original, so files take
roughly twice the size of the mail, at S3 prices.

Under 128 KB: S3 Standard. Larger: Intelligent-Tiering for new mail, Glacier Instant Retrieval for
imported history.

## Commits

Every change a client can see goes through one helper. There is no second path, import included.

1. Read `SEQ` (strongly consistent) and get N.
2. Read everything the decision depends on, strongly consistent. Decide.
3. Write one transaction: `SEQ` from N to N+1 **on condition it is still N**; the changed rows,
   stamped `rev = N+1`; and one `CHG` row at N+1.
4. On a conflict, start again from step 1 after a short random wait, up to 8 times.
5. Publish the nudge. If that fails, carry on.

**Reads can catch another transaction half-applied.** DynamoDB may return a new `SEQ` alongside a
row that is about to change. So the helper records every read, and puts a condition on each:

- Read and found: its `rev` is unchanged, on the write itself or as a `ConditionCheck`.
- **Read and absent: it still doesn't exist.** Otherwise two messages could each start a thread
  under the same key.

**Budget: 100 items, 4 MB, and 400 KB a row.** The helper packs by measured size. A new message, at
worst:

| | Items |
| --- | --- |
| Sequence, change row, message, membership, thread | 5 |
| Tombstone check | 1 |
| Label rows and counts: 12 labels (the limit) and the 3 kept by core, 4 each | 60 |
| Thread keys, at most 12 | 12 |
| Vector count, usage | 2 |
| **Always in the commit** | **80** |
| People and address rows | what fits, and the rest by `enrich` at once afterwards |

A typical message is about 20 items. Bulk edits are split to fit, one sequence number for each
piece, so 40 threads usually take one or two commits. A client's `Idempotency-Key` becomes a row in
the same transaction, holding the result. For an edit split into pieces it records each piece as it
is saved, and a repeat resumes until the row says complete.

**Long lists stay in S3.** A row holds the first 100 participants and files. The rest are read from
the stored envelope.

An account manages an estimated 20 to 50 commits a second, against a few hundred messages a day.

**Without a sequence number:** vectors, overflow address rows, index marks and tokens spent. No
client syncs them.

**`contentRev`** on a thread changes only when a message is added, removed or given new content. A
summary is queued by, and checked against, `contentRev`. If it used `rev`, writing the summary
would queue another one, forever.

## Read state

Each message has `read`. A thread is unread when its **latest incoming message** is unread. The
thread row holds the result, updated in the same commit. Marking a thread read marks its latest
message. Marking all of a thread's messages is a separate option.

## Sync

A state token is opaque to clients, and holds `epoch` and N.

1. Read `CHG` rows after N in order, strongly consistent. **Stop at a gap in the numbers.** The new
   state is the last row reached, never the value in `SEQ`.
2. **If the very next row is missing while `SEQ` is higher,** try again briefly, then return
   `cannotCalculateChanges`. The rows have expired. Without this, an old client would hear "no
   changes" forever.
3. Fetch each changed record. **If it is missing, or its `rev` is lower than the change row says,
   that commit is still landing:** read again, and if need be stop before that row. First look for
   a deletion of the same ID in later change rows, up to `SEQ`. If there is one, or the thread is
   `purging`, report it gone and carry on. Otherwise a client that slept through both an edit and
   the purge would be stuck at the edit.
4. Sort each into the client's windows: return it in full if it is in one, otherwise
   `{id, out: true}`. Say `{id, gone: true}` **only when the change row records a deletion**,
   never because a row wasn't found.

- **A first token is taken before the lists are read**, at the last fully landed change row.
  A change that lands in between is then sent twice at worst, which is harmless. An account idle for
  90 days has no change rows left, so there the token is `SEQ` itself.
- **Only `sync` and `startup` move a client's position.** The token returned by an edit says which
  change it was, and must not be adopted: earlier changes may not have been seen.
- **A window is a label and a start date**, not "the newest 500". Its edge doesn't move as mail
  arrives, so the server needs no memory of what a client holds. To widen it, list the older
  part, then keep syncing.
- **`cannotCalculateChanges`** is also returned when a token is over 2,000 changes behind, or has
  another epoch. The client reloads its windows. This covers a large import.
- **Restoring from a backup changes `epoch`.** Without that, sequence numbers would go backwards
  and clients would silently miss changes.

## Any position in a big inbox

The monthly counts turn a scroll position into a month, and the label rows for that month give the
place. That is one small read (20 years is 240 rows) and one page.

## Import

Imported messages use the ordinary commit, packed: about 13 messages in each. A separate faster
path was considered and dropped, as it let imported and live copies of one email overwrite each
other.

1. `jmail-email` reads the whole archive's headers first and groups messages into threads.
2. It parses and uploads in parallel, which is most of the work.
3. It sends whole threads to `threads:import`, up to 100 envelopes and 4 MB a call. A long thread
   spans several commits.
4. **One writer for each account.** It gives way for longer after a conflict, so live mail goes
   first.

500,000 messages are about 40,000 commits, so roughly 30 to 60 minutes after the uploads
(estimate, to check). A stopped import continues safely, as every ID is fixed. A message that has
already arrived live only gains labels.

## Trash, spam and new mail

Trash and spam take a thread out of `inbox` and `all`. **When a new message arrives in a thread that
is** (proposed, [decision 8](README.md#decisions-for-the-owner)):

| Thread is in | Then |
| --- | --- |
| Archive | It returns to the inbox |
| Trash | It returns to the inbox, and its `PURGE` row is removed in the same commit |
| Spam | It stays in spam, unread |

This is only for a live, incoming message stored for the first time. **Imported messages and repeat
deliveries never move a thread** out of archive, trash or spam.

## Deleting for good

Trash writes a `PURGE` row with its due date. A daily job works through those due, and "delete for
good" makes one due now. (DynamoDB's own expiry can run days late.)

1. **One commit** checks the thread is still in trash, or was asked for directly, then marks the
   thread row `purging`, removes its label rows and counts, and logs it as gone. The user sees
   it at once, and no new download links are given.
2. **From then on nothing can join the thread.** Intake treats a key that leads to a purging thread
   as absent, and points it at the new thread. A repeat of one of its messages counts as purged.
3. **`jobs` first saves a marker in S3:** the thread's message IDs and vector counts. Every pass and
   restart works from it, as the rows it describes are about to go.
4. **`jobs` removes the rest:** writes each tombstone first; then vectors, then their counts;
   every S3 version under each message's prefix, bypassing the lock; messages, address rows, and
   **only the keys that still point to this thread**; people made automatically who have nothing
   left. The thread row goes last, with `message.purged`.
5. **A second pass an hour later** removes anything written by work that was already under way,
   such as indexing or an upload link. `enrich` also re-checks the tombstone after it writes. Only
   then does the `PURGE` row go. The daily job restarts any purge left unfinished.

Backups hold the deleted rows for up to 7 days, the accepted limit. Vector counts are written
before vectors and removed after them: a count that is too high is harmless, and one too low hides
results. Replacing a message's content follows that order too: raise the count, write the new
vectors, delete the old, lower the count.

**Other big deletions run as jobs in pieces:** removing a label from many threads, and closing an
account. Closing marks the account first, which stops access, then purges every thread, its vector
index and its directory rows, and sends `account.deleted`.

## Lists with several filters

One set of rows drives each list, and the rest of the filter is checked on each thread or message:
the address if there is one, otherwise the label, otherwise `all`. Type, dates, and read and
flagged state are carried on, or found from, those rows. Each call examines at most 2,000 rows,
then returns what it has with a cursor.

## Moving, merging and splitting

Not built yet, but the model allows it. A move rewrites the message's thread and its membership
row, and recalculates both thread rows. A merge repeats that in pieces of about 25 messages. The
losing thread's row becomes a pointer to the winner first, so links and new replies already go to
the right place. Search needs no change, as vectors don't hold the thread.

## Backup, restore and export

- Point-in-time recovery on all four tables, 7 days. Files are protected by versions and Object Lock.
- **A restore mustn't lose mail accepted after the restore point.** So `ingest` stores each envelope
  in S3 before committing, and each purge's marker (IDs and counts only) stays in S3 for 90 days.
  After a restore, and before anyone can log in, a repair job runs every marked purge again,
  since restored rows would bring that mail back. It then commits every envelope stored since 15 days
  before the restore point, as one may have waited 14 days in a queue, and gives the account a new
  `epoch`. Envelopes already present change nothing. Label and read changes made since that point are lost.
- Export is a Step Functions job: raw originals with their media types, and JSON Lines for threads,
  labels, people and summaries. Raw email comes out as EML without core knowing what EML is.
