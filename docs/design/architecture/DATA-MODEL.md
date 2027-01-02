# Data, commits and sync

Everything here belongs to `jmail-core`. Types reach it only through the
[contract](TYPE-CONTRACT.md).

## Stores

| Store | Holds | Protection |
| --- | --- | --- |
| DynamoDB `jmail-core-<env>-main`, **one table** | Everything below under [Keys](#keys) | Point-in-time recovery, 7 days. One stream |
| S3 `files` | Raw originals, parts, `content.json`, and the other kinds under [Names in `files`](#names-in-files) | Versioned, Object Lock (governance): 30 days in prod, 1 in test |
| S3 `staging` | Client uploads not yet in a message | No lock, deleted after 7 days |
| S3 `exports` | Finished exports, under the account's prefix | No lock or versions, deleted after 3 days. Never put in `files`, where the lock would keep deleted mail alive |
| S3 Vectors `search` | [One index for each account](../SEARCH-DESIGN.md#the-index) | Rebuilt from `content.json` |

**This is the [single-table design](README.md#repositories) every repo uses.** In core's code, only the
package that owns a kind of row reads or writes it.

On-demand billing throughout. **No GSIs or LSIs:** every list is ordinary rows, written in the same
transaction as the change, so lists are always current.

## Keys

There are two families of partition key:

- **Account rows** start `A#<acct>#`, which is what per-account credentials match.
- **Directory rows** don't, so those credentials can't reach them. They are looked up before the account
  is known.

**No Lambda is allowed to `Scan`**, as key conditions can't limit a scan. Sweeps go through `ACCTS`, one
account at a time.

Account IDs are lowercase letters and digits. Times in sort keys are zero-padded milliseconds.

A row that expires has the time in `ttl`, in seconds since 1970, not milliseconds. DynamoDB removes the row some time
later, typically within two days, so code that cares checks `ttl` itself.

### Directory rows

| PK | SK | |
| --- | --- | --- |
| `LOGIN#<issuer>#<sub>` | `META`, `ACCT#<acct>` | → user ID, and a copy of each membership so the live-update check needs one read |
| `USER#<user>` | `META`, `ACCT#<acct>`, `LOGIN#<issuer>#<sub>` | The user, each membership with its role, and each login. A login's two rows are always written together, so a user's logins can be found and removed |
| `USER#<user>` | `APP#<app>#<name>` | One [setting of one app](PROTOCOL.md#settings-for-each-app) |
| `INVITE#<hash of a one-time code>` | `META` | Quota, and expiry after 7 days, which the claim checks itself |
| `ADDR#<kind>#<value>` | `META` | → `account`. `*@domain` allowed |
| `ACCTS` | `<acct>` | For sweeps and announcements, such as [the hourly look for timers](RULES.md#when-its-time-comes) |
| `MODULES` | `<name>` | The [manifest](MODULES.md#the-manifest) each type or plugin registered, whole, as JSON in `manifest`. A type's `audience` is beside it, so that a condition on the write can refuse a change. One list, so no two have the same name |
| `DIRLOG` | `META`, `<n, zero-padded>` | The last number used (`seq`), and one row for each change to the rows above except `MODULES` and `APP#`, with `at`, `put` and `delete`. Kept 90 days. These changes are rare, so one counter is enough |

**`put` in a `DIRLOG` row holds the rows that the change wrote, whole,** an address's `OWN` row among them. So the repair
job can write them again without knowing what they mean. **`delete` holds the keys of the rows that it removed,** and is
left out if there are none. No row is in both. `at` is in milliseconds.

**`<kind>#<value>` can have at most 1,024 bytes,** which is DynamoDB's limit for the sort key that `OWN` has it in. A
longer address can't be claimed. The contract counts characters, so it allows some that are longer.

`<issuer>` and `<sub>` are a token's own, whole.

**What is in these rows so far** (2.4): `LOGIN#` `META` has `user` and a copy of the user's `name`, so that startup finds
who the caller is with one read. Whatever changes the name has to change every copy. `USER#` `META` has `name`, and its
`ACCT#` row has `role`, which is always `owner` so far. The other three have only their keys. **`make create-user`** writes
them all in one transaction, with the account's `STATE` `META` row. That is also in `put`, so that an account made since a
restore point comes back whole. IDs of users and accounts are random, and say nothing.
**`make replace-login`** writes a new login's rows and removes those of all the user's old ones, also in one
transaction. It adds no new kind of row.

**The made-up rows of the tests** are the same, for the made-up user `madeupuser` and the login that asks for them, but they
aren't in `ACCTS` or `DIRLOG`. Writing them also removes the login's [count of searches](#account-rows-settings-log-and-jobs)
of this hour in `madeup1`, so that the tests never reach the limit. Test's table may still have some rows under `LOGIN#iam#<role>`, from when a caller was an IAM
role. Nothing reads them. **The browser tests of `jmail-web` have their own** (Web 6): the user `madeupbrowser`, the account
`madeup3` and the address `browser@madeup.example`. They are apart because those tests move and read mail, while core's
compare totals. Core's tests after a deployment write them, and store the one message that is in that account.

### Account rows: settings, log and jobs

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `STATE` | `META`, `USAGE`, `SET#<type>` | Settings (so far the account's name and language), bytes stored, and type settings |
| `STATE` | `LIMIT#<name>#<window>#<login>` | How often a login used something that has [a limit](SECURITY.md#limits) (6.10), in `count`. So far the only name is `search`. The window is when it started, in seconds since 1970. The login is a hash of its issuer and subject, as an issuer can have a `#` in it and the two can be longer than a key. One conditional write counts a use, and fails at the limit. Kept a day after the window ends |
| `LOG` | `<time-ordered ID>` | One row a commit: changed IDs, `events`, `who`. [The commit helper](#commits) adds `account`, `commit` (the same ID as `SK`) and, if there are events, `eventNames`, each of their names once. `correlationId` is there if it came from [a delivery](README.md#running-it). Feeds [the event bus](TYPE-CONTRACT.md#3-events-from-core). Kept 30 days. Rows from before 6.1 lack those four |
| `LABELS` | `META`, `<label>` | A label you made: `name`, and when it was [`deleted`](CLIENT-NEEDS.md#undoing-a-deleted-label), if it was. [Built-in ones](ORGANISING.md#labels) are in core's release, not here. One that [comes with the starting rules](RULES.md#labels-that-come-with-the-starting-rules) is, with the same ID in every account. `META` has only a `rev`, which [changes with any label](#commits) |
| `OWN` | `<kind>#<value>` | An address the account holds, the name to send as, whether it is the default |
| `DEV` | `<device>` | **Superseded**, as [no push service is used](CLIENT-NEEDS.md#phone-notifications) (2026-12-31). Where to send [phone notifications](CLIENT-NEEDS.md#phone-notifications), which ones, and how much they say |
| `RULES` | `META`, `<rule>` | Your [rules](RULES.md), each with its steps, `enabled`, and [`from`](RULES.md#when-starting-rules-change) if it is a copy of a starting rule. `META` holds the order of each list. Every change to a rule writes `META`, so its `rev` changes. It was to change with a label too, but since 6.14 it doesn't: whether a rule [names a deleted one](RULES.md#turning-a-rule-off) is looked up each time, and only if a rule that is on names any. So far a rule's row has the rule as JSON text, in `rule`, and `META` has `order`, the IDs for each trigger. Accounts from before 6.23 also have `given`, the starting rules that they were given, which nothing reads. All are made [when first needed](RULES.md) |
| `DUE` | `at#<when it comes>#<thread>` | A thread's [timer](RULES.md#timers), one row at most, removed once it has come. **[A move cancels it](RULES.md#moving-a-thread-cancels-its-timer)**, unless one is set with the move. When it comes is in milliseconds since 1970, with 15 digits. One query, from the oldest up to now, finds all that is due. That a day has a row of its own form, `day#`, is **superseded** (6.20). Those rows were only in test, and core ignores them. The row is written with [the thread's lists](#sync), as its `timer` says |
| `MONTH#<list>` | `<yyyy-mm>` | Threads in the list whose `lastAt` is in that month, in UTC: `total`, `unseen`, `fingerprint`. A list is any label, places and core's own included |
| `VEC` | `<yyyy-mm-dd>` | How many `vectors` the messages of that day have in the search index, for [search windows](../SEARCH-DESIGN.md#4-date-windows-for-broad-filters). The day is that of `sortAt`, in UTC. The commit that adds a message adds its own to it. Messages from before 6.4 aren't counted until 6.5 |
| `WAITING` | `<msg>` | A message in no thread yet: a draft, or one of yours whose [rules are still to run](RULES.md#after-you-save-or-send), with the thread it asks for and its `rev`. Few, so one query finds a thread's, and sync compares them all. Removed by the commit that gives it a thread |
| `ACTION` | `<id>` | State of a requested action |
| `IDEM` | `<key>` | A client's request that changed something, by its `Idempotency-Key`: a hash of what it asked for, and the `label`, the `contact`, or the `version` of a message's content that it made, if it did. For `threads:modify`, `conflicts` and `tooManyLabels` have the threads it refused, and `done` how many of its changes are saved while some are left. Kept 24 hours |
| `PREP` | `<msg>` | Uploads promised for a message: when, and each file's ID, role, size, hash, media type and charset, which the commit reads. Each try gives it a new `rev`, so a commit notices if the list has changed. One row however many tries, with what the last one promised, removed by the commit. After 21 days, past the longest queue wait, a sweep deletes the files **only if the message row doesn't exist** |
| `PURGE` | `<due>#<thread or msg>` | A [deletion](#deleting-for-good) under way: `waiting`, or `erasing` |
| `AI` | `<yyyy-mm>` | Tokens and cost, for the alarm |

### Account rows: threads and messages

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `T#<thread>` | `META` | Subject, people shown, preview, summary with [which summariser made it](RULES.md#summaries), its language and which messages it was made from, [labels](ORGANISING.md#labels), its place among them, each with who put it on and when; its [timer](RULES.md#timers), with `at`, `by` and `values` (6.20); its [tags](RULES.md#tags), up to 50; `takenOff`, a list of the [labels](ORGANISING.md#labels) taken off by hand, which no rule puts back; [`open`](ORGANISING.md#messages-to-be-done), and the last message [each rule added](RULES.md#adding-a-message); `newestIn`, with the `senderKind` and `about` of [its newest incoming message](ORGANISING.md#who-sent-it-and-what-its-about) by time, and that one's position, `last`; [`onlyFrom`](#trash-spam-and-new-mail), `seen` and [`unseenNumbers`](#read-state), `lastAt`, `count`, [`arrived`](#read-state), `types` (how many of each), `purging`, `contentRev`, `rev` |
| `T#<thread>` | `M#<sortAt>#<msg>` | Membership, with the message's [number](#read-state), `arrived`, if it came in. The time has 15 digits here |
| `M#<msg>` | `META` | Envelope fields, `variables` among them, and `senderKind` and `about` as [a rule set them](RULES.md#setting-a-field-of-the-message) if one did, `modules`, [what modules gave](MODULES.md#keeping-results) with the questions and answers (up to 40 KB; so far up to 4 KB, and no questions), the type's `audience` and `untilDone` when committed, whether [its rules are still to run](RULES.md#after-you-save-or-send), its number, `arrived`, if it came in, thread, for one of yours [`wantedThread` and `answers`](CLIENT-NEEDS.md#which-thread-a-message-of-yours-goes-in), and while it is leaving [what the rules chose when you pressed Send](RULES.md#before-a-message-goes), file list, content in use, how many `vectors` it has, or had when it had the most (none if it is from before 6.4), the last 20 `deliveryId`s, [what the rules decided](RULES.md#actions) and which rule for each, [`done`](ORGANISING.md#messages-to-be-done) with who (you or a rule's ID) and when, the rule that wrote it if one did, for a private message how many times it has been saved, `saves`, and if it was changed, `editedAt` and `editedBy`, the ID of the user, `rev` |
| `M#<msg>` | `INDEX` | [That the message is in the search index](../SEARCH-DESIGN.md#what-enrich-does): `index`, the version of it, `indexMadeAt`, `at`, `vectors`, how many it has, and `envelope`, the file with the envelope that it had, which every change gives a new one (11.2). Times are in milliseconds. Only `enrich` writes it |
| `L#<list>` | `<lastAt>#<thread>` | List row, with the thread's `rev`. The time has 15 digits here too. One for each of the thread's labels. Called a label row below |
| `K#<type>#<hash>` | `META` | Thread key → `thread`, the `message` that pointed it there, and `reserved` if it is the key of another, not yet seen. A weak key has `threads`, up to 10 of these, newest first, with the time of the message (`at`). The hash is the SHA-256 of `strong:` or `weak:` and the key, in hex, so neither is taken for the other |
| `TAG#<key>#<hash of value>` | `META` | A [tag](RULES.md#tags) → its one thread, the value, when, and which rule |
| `AD#<kind>#<value>` | `<sortAt>#<msg>#<hash>` | A message to or from an address (6.7): `roles`, each that the address has in it (`from`, `to`, `cc`, `bcc`), and its `vectors`. The hash is that in the name of the stored envelope. [How they are written](#rows-for-each-address) |
| `GONE#<msg>` | `META` | Tombstone of a purged message, 90 days |

That includes `all` (everything but trash and spam), `unseen`, `sent` and `drafts`, which only core puts on, so those
lists need no scan. `unseen` leaves out trash and spam as well. `drafts` is on a thread that a draft asks for.

### Account rows: contacts

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `CONTACTS` | `META`, `<contact>` | A [contact](ORGANISING.md#contacts): `name`, if it has one, `addresses`, each with `kind` and `value`, and `labels`, the IDs of your own, deleted ones among them. One query gives them all. `META` has how many `contacts` there are, and `addresses` of all of them, and [every change writes it](#commits) |
| `CA#<kind>#<value>` | `META` | An address, or a domain as `@shop.example` → its one `contact`, and a copy of that one's `labels`. So a rule needs one batch read, of the address and its domains, and no second. It is always as its contact's row says. Not `AD#`, which lists messages |

### Account rows: everybody who mailed you

These are for 6.9, which may change them, their name too. **They no longer hold contacts** (the owner, 2027-01-02): that `P#` and
`PA#` do, and that there is a row `PL#<label>` for each person with a label, is **superseded**.

| PK (after `A#<acct>#`) | SK | |
| --- | --- | --- |
| `P#<person>` | `META` | Name and addresses |
| `PA#<kind>#<value>` | `META` | An address → person, names seen, and when you last wrote to it |
| `PF` | `<word or address>#<person>` | [Finding people as you type](CLIENT-NEEDS.md#finding-people-as-you-type), and when you last wrote to them |

### Names in `files`

**Every name starts with the kind of file, then the account if it has one.** rdk gives access, and how long files are
kept, by the start of the name (its R13), so each kind can have its own:

| Name | Holds | Kept |
| --- | --- | --- |
| `mail/<acct>/<msg>/<file>-<hash>` | All the files of one message, of any type, with its [stored envelope](#backup-restore-and-export) and [small pictures](CLIENT-NEEDS.md#small-pictures) | As long as the message |
| `purges/<acct>/<thread or msg>` | The marker of a [purge](#deleting-for-good). Not under `mail/`, as it must outlast what it lists | 90 days |
| `directory/<n, zero-padded>` | A copy of a [`DIRLOG` row](#directory-rows). It has no account, so per-account credentials can't reach it | 90 days |

A new kind of file gets a new first word. `staging` and `exports` hold one kind each, so their names start with the
account.

**A stored envelope is `mail/<acct>/<msg>/.envelope-<hash>`.** No file of a type's can have such a name, as an ID has no
dot. It is JSON, with a `version`, the `type`, the `envelope`, and on a message's first delivery each file's size, hash,
media type and charset, which the envelope doesn't have. So with the files beside it, it is all that is needed to store
the message again. Each delivery that core hasn't seen has one, so a restore loses no address.

**The made-up accounts also have `mail/<acct>/limits-check/file`,** which the [check of the
limits](README.md#isolation-and-trust) tries to read from the other account. It is no message's, and no real account has one.

**In `mail/`,** examples are `…/raw-3f2a…`, `…/p1-90cc…` and `…/content-7be1…`. The hash is the file's whole SHA-256 in hex.
It means a retry after a parser release writes a new name and isn't refused. With only part of it, a sender could make
two files that share a name, and the second would be taken for the first. The commit records which
files are in use. **A file belongs to one
message**, so there is no reference counting, and a purge deletes one prefix, `mail/<acct>/<msg>/`. The same attachment
in two emails is stored twice. Attachments also exist inside the raw original, so files take
roughly twice the size of the mail, at S3 prices.

Under 128 KB: S3 Standard. Larger: Intelligent-Tiering for new mail, Glacier Instant Retrieval for
imported history.

## Rows for each address

**`ingest` writes them just before it stores a new message, and not in the same transaction** (the owner, 2027-01-02, built in
6.7). So a message to 1,000 addresses needs nothing special, no message is stored without them, and each row costs half as
much as in a transaction. The code is [`byaddress`](../../../internal/kernel/byaddress/byaddress.go).

- **Every address in the envelope's `participants` has one,** the account's own too, as in the search index. `deliveredTo` has
  none. So mail that came by Bcc or a mailing list isn't under your own address, and a forged one is under the
  address that it claims.
- **There can be rows of a message that was never stored,** if the transaction failed for good. And if two first deliveries
  of one message come at once, both write rows, and only one stores the message. So the key has the hash of the envelope
  that the row is of. Whoever reads the rows looks up each message, and leaves out a row of any envelope but the one
  that the message's row names. So a page can have fewer than it might.
- **The stored envelope comes before them,** so every row can be found again from the envelopes under the message's prefix
  in `mail/`, by their names, addresses and `sortAt`. Whatever removes a message's files has to remove these rows first: [a
  purge](#deleting-for-good) (9.3), and the sweep that clears the uploads of messages that were never stored (6.5).
- **Another delivery of a message that is there writes none,** as what the message says stays as it was.
- **An address of over 1,024 bytes is hashed,** as DynamoDB takes 2,048 for a key. Its key is then
  `AD#<kind>:sha256#<hash in hex>`. No kind has a colon in it.
- **Messages from before 6.7 have none** until 6.5's one-off run.

## Commits

Every change a client can see goes through one helper.

1. Read everything the decision depends on, strongly consistent. Decide.
2. Write one transaction: the changed rows, each with a new `rev`; the month rows they affect; and one
   `LOG` row listing what happened. **Put a condition on everything read:**
   - Found: its `rev` is unchanged, on the write itself or as a `ConditionCheck`.
   - **Absent: it still doesn't exist.** Otherwise two messages could each start a thread under the
     same key.
3. On a conflict, start again from step 1 after a short random wait, up to 8 times.
4. Publish [the nudge](PROTOCOL.md#live-updates), with the `threads` of the `LOG` row, and wait a second at most. If the row
   has `labels`, the IDs of the account's own that changed, or `contacts`, the same for those, there is a nudge that names no thread
   too. If that
   fails, log it and carry on. The helper does this itself, and can't be made without something to tell, so no change can
   forget it. A test or a tool that tells nobody has to say so.

**`rev` is a random stamp, not a counter.** It is only ever compared for equality. A counter could
repeat a value after a restore from backup, and a stamp can't. A thread's `rev` changes whenever
anything about it or its messages changes, and every label row of the thread carries a copy.

**All the rows of one commit get the same stamp,** and each try has a new one. So a label row carries its thread's
`rev` without more work.

**Some rows are written without being read,** so they have no condition: label rows, which are always as their thread's
row says, and month rows, which are only added to. The thread's row must be read. DynamoDB's sums don't wrap at 64 bits,
so whoever reads a [fingerprint](#sync) takes it modulo 2^64.

**The helper adds to the `LOG` row what an event needs,** so that no change can get it wrong: the account, the row's own ID,
and a plain list of the names in `events`. rdk's filter needs that list, as it can't look into a list of maps.

**The helper refuses** a commit with no `LOG` row or with two, one that writes a row it neither read nor said it hadn't,
one that relies on a row with no `rev`, and one with an event that has no name. It has no queries, as a condition can't say
that a list has no new row.
**So every change to an account's labels writes `LABELS` `META`** (5.5), and reads that before it queries the labels. Of two
changes at once, one starts again and sees what the other did, so they can't make two labels of one name, or a 201st. That is
4 rows: `META`, the label, the log, and the repeated request if it is a new label.
**A change to contacts is the same** (6.21), with `CONTACTS` `META`. An address is free if its `CA#` row isn't there, and each label
that is put on is checked by its own row. So the most that a change has is 32 rows: 10 addresses that go and 10 that come, 9 labels,
the contact, `META` and the log.
**If a reply is lost, it repeats the same transaction with the same token,** which DynamoDB carries out once. If no reply
ever comes, the caller gets an error, and the change may have been saved.

**There is no account-wide number.** The conditions above are what keep changes correct, and
[sync](#sync) doesn't need one. Changes to different threads can still conflict on a shared month row,
which only costs a retry.

**Budget: 100 items, 4 MB, and 400 KB a row.** The helper packs by measured size. A new message, at
worst:

| | Items |
| --- | --- |
| Log row, message, membership, thread | 4 |
| Tombstone check | 1 |
| Check that the [rules](RULES.md#order-and-stop) it used haven't changed (`RULES` `META`) | 1 |
| Label rows and month rows: the place, 9 labels (the limit), `flagged`, `sent`, `drafts`, `all` and `unseen`, 4 each | 60 |
| Thread keys, at most 12 | 12 |
| Vector count, usage, and `PREP` removed, or `WAITING` for one of yours | 3 |
| A `DUE` row removed and another added, as a thread has [one timer](RULES.md#timers) | 2 |
| [Tags](RULES.md#tags) asked about or set, at most 4: each row written, or checked | 4 |
| Checks on [threads it looked at](MODULES.md#looking-at-a-thread) and didn't join. The one that `findThread` found isn't among them, and takes the one to spare | 2 |
| **Always in the commit** | **89** |
| Messages [added by rules](RULES.md#adding-a-message), at most 2: the message, its membership, a tombstone check and its `PREP` row removed, 4 each | 8 |
| Open messages [finished by rules](RULES.md#finishing-messages), at most 2 | 2 |
| **With those** | **99** |
| Address rows | none: [they are written before it](#rows-for-each-address). "What fits, and the rest by `enrich` at once afterwards" is **superseded** (the owner, 2027-01-02) |
| People rows | settled in 6.9 |

**The first message of an account needs more, and still fits** (6.21): it also writes [the copy of the starting
rules](RULES.md), a row for each of the 10, and `LABELS` `META` and a row for the one label that comes with them. But only those rules
run for it, and they set no tags, add no messages and finish none. So it is at most 89 and 12, less the 4 for tags: 97. A starting
rule or a label that is added needs a row of these.

**A label that a rule puts on is checked by its own row too,** as for `threads:modify` below. That takes none of the room: a
label that is new on the thread needs 3 rows and not 4, as it has no old ones. So the labels that were there and those that are
there after are together at most 9. A label that a rule can't put on is looked up without a check, so it takes no row.

**It fits, with one to spare.** What the [`thread.moved`](RULES.md#after-a-thread-moves) rules do adds nothing to it.
They share the message's limits, and only where things end up is saved: the same label and `DUE` rows. If one deletes
the thread, a `PURGE` row is added, but its 15 lists need 2 rows each and not 4. For a message that a rule deletes, a
`PURGE` row takes the place of its membership. For a message you send, the row of its `ACTION` takes the one to spare. For
one that arrives, it is the thread that `findThread` found, if a rule put the message in another.
Tags needed 3 more than the single key they replace, so a message may now lead to 2 added messages and not 3. Anything
new in this commit must take the place of something else.

**The answers modules were given are among the conditions,** as they are what the rules relied on. [Two kinds
aren't](MODULES.md#keeping-results): contacts, and whether a thread that wasn't chosen has gone to spam. A moment out
of date does no harm there.

**A tag that moves doesn't change the thread it leaves,** as that would rewrite all of that thread's label rows. So
the tags on a thread row are a record of what was set, and **the `TAG#` row is what counts**. Core leaves out any that
now lead elsewhere.

**An added message needs no commit of its own.** It shares the log row, the thread's rows, and the vector and usage
counts. `ingest` writes its `content.json` first, with a `PREP` row like any upload, so a file left by a commit that
came to nothing is cleared away. The log row lists both messages, so it is indexed like any other.

**Moving one thread by hand, or by its timer, is at most 72:** log, thread, `RULES` `META` and the repeated request 4,
its lists 60, `DUE` 2, tags asked about 4, threads looked at 2. Its `thread.moved` rules are in that.

A typical message is about 20 items. A bulk edit is split into transactions of about 15 threads, or fewer if their
timers need more rows, each complete in itself. A client's `Idempotency-Key` becomes a row that says how many of its threads
are done, written in the same transaction as each piece. A repeat resumes until the row says complete.

**So `threads:modify` works** (5.5), for up to 100 threads. It takes them in the order of the request:

- **A piece has as many threads as fit,** by the rows that each one really needs. Marking a thread is 7: the thread, and a
  row and a month in each of 3 lists. It was 8 until 5.6, with a message. Moving one is at most 9, also if it is marked too.
  A timer is 1 more to set or clear, and 2 to change (6.12). A piece that moves any has 1 more, to check that the
  [rules](RULES.md#after-a-thread-moves) haven't changed (6.26), and what those rules do can need more.
  Threads of the same month share the months' rows, which then leaves 4 or 5 for each. Each label on a thread is 2 more, for its
  list. The key and the log are 2 for the piece. So 100 threads with no labels take from 4 to 13 transactions, and more if they
  have many. If it also makes [the first copy of the rules](#commits), that is 12 more. The most for one thread is otherwise 61, if all 9 of its labels are swapped for others while it is moved, marked,
  flagged and given another day, and 2 more if its rules look at other threads. The helper undoes a thread that turns out not to fit, and the next piece begins with it.
- **A label that is put on is checked by its own row** in `LABELS`: that it is there and isn't deleted when the piece
  is saved. That is one row for each label that the piece really puts on, however many threads get it, so one row for
  the usual case. `LABELS` `META` would be one row for any number of labels. But it would need a read before the
  labels', and would make the piece start again whenever any label changes. Taking one off needs no row, as nothing
  removes a label's row yet. All the labels are looked at before the first piece too, so a request with a wrong one
  changes nothing.
- **At most 32 threads are read at a time,** in one call. A transaction can't hold many
  more, and a thread that was read too early is read again.
- **The row of the key has `done`,** the number of threads that are changed or refused, until all are. A row with no `done` is of
  a finished request, as all are from before 5.5. Of two sends at once, only one can save a piece, as both rely on that row.
  The other sees that, and goes on with the next piece.
- **[Pointing the keys](TYPE-CONTRACT.md#how-core-finds-the-thread) of threads that leave spam or trash** is done before the
  piece that they are in, for 8 threads side by side. Done twice, it changes nothing the second time.
- **It starts no piece with less than 3 seconds left** of the 10 that the function has, and answers with a 409 instead. The client sends
  the request again, and that does the rest.
- **How long 100 threads take isn't measured.** At the 300 ms that [one commit may take](PROTOCOL.md#speed), it is about 1 to 4
  seconds.

This replaces the 10 threads in one transaction of 5.2, each either moved or marked. A request that changes nothing keeps its key
too, as its repeat could otherwise undo a later change. The row says which threads it refused to move, so that the repeat does
too. One that has expired counts for nothing, as DynamoDB can take days to remove it.

**Long lists stay in S3.** A row holds the first 100 participants, whoever it is from before the rest, the first 100
files, and up to 100 addresses that it was delivered to. It holds fewer if they are very long: at most 140,000, 40,000
and 32,000 bytes of them. So the largest row has about 330,000 bytes. `participantCount` and `fileCount` say how many
there are in all, and `deliveredToCut` is there if addresses were left out. The rest are read from the [stored
envelope](#backup-restore-and-export), which is kept in S3 under the message's own prefix in `mail/`, so a purge
removes it too.

**What a new message writes so far** (5.3): its row, its thread, the membership and the log, its thread keys, a label
row and a month row for each list, and it removes `PREP`. If it joins a thread, the thread's old label rows go. The
commit relies on each key and on the thread that it joins, so messages that arrive at once can't start a thread each. It
doesn't check a thread that it didn't join, nor whether a message that reserved a key has changed, as it never does.
Since 3.9 its row has the type's `audience`. Those stored before that have none, and all of them are made-up ones in
test. **[Rules](RULES.md) choose the thread and the place,** but for a message of yours that its type took in, which starts a thread in
`inbox`. The rows of a thread in `inbox` are in the lists `inbox`, `all`, and `unseen` if it is. The thread's row has
`youWrote` once the account has sent a message in it. The thread's ID is random, and not
worked out from the message, so that an ID is never used again after its thread is deleted or merged. The price is that
a message replayed after a restore gets a thread with a new ID. A repeated delivery writes the message, its thread,
whose `rev` has to change, the thread's label rows and months, which carry that `rev`, and a log row with no events.

**A thread's row has its `labels` as a map,** from each label to its [entry](ORGANISING.md#labels), and its place is
one of them, whose entry also says where the thread was before (`from`). `unseen` and `all` aren't in it, as they are
worked out. A thread is in the list of each label in it, but in trash or spam only in that place's (5.5). A thread
stored before 3.7 has no `labels` and is in no list. There are only made-up ones, in test.

**What a thread's row shows doesn't depend on which message came first** (the owner, 2026-12-31): the subject of the
oldest, the preview of the newest, and the last 5 people who wrote to the account, the newest first. If nobody has, they
are those the account wrote to. For that, `first`, `last` and `lastIn` hold the positions of the oldest message, the
newest, and the one that came in last, and each person has the `last` of theirs. [Private messages that you
write](ORGANISING.md#messages-to-be-done) count for none of that, unless the thread has only those, when its row has
`onlyPrivate`. A position is `<sortAt>#<msg>`, as in the
membership. **Two things do depend on it: the messages' numbers,** and with them which of the messages [a client
knew of](#read-state). A thread stored before 4.4
has none of these, and no key leads to it.

**A log row has IDs only:** `at` in milliseconds, `who` (such as `type#sample`, `user#<user>`, or `core#time.comes` for
[a timer](RULES.md#when-its-time-comes)), the `messages` and `threads` that
changed, and the [`events`](TYPE-CONTRACT.md#3-events-from-core).

**Outside the helper:** vectors, [address rows](#rows-for-each-address), index marks and tokens used. No client syncs
them.

**`contentRev`** on a thread changes only when a message is added, removed or given new content, when [how one counts
towards the summary](RULES.md#summaries) changes, or when the thread leaves spam. A
summary is queued by, and checked against, `contentRev`. If it used `rev`, writing the summary
would queue another one, forever.

**A summary records which messages it was made from,** the version of each, and which summariser made it. A change to
a rule queues nothing, so a new choice counts from the next message. The worker works out what it would read now:
every message but those with `summariser=none`, those [no rule chose one for](RULES.md#summaries), and those whose
type has [`summarise`](TYPE-CONTRACT.md#1-registration) off, such as next steps. If that is the same, and so is [the
summariser](RULES.md#summaries), or nothing is left, or the thread is in spam, or its newest incoming message has the
user's own text, it calls no model. The daily sweep uses the same test, so it never summarises what a rule or a type
kept out, and doesn't try again for ever.

## Read state

**Core says "seen" and "unseen", and never "read" and "unread"** (the owner, 2027-01-02): "we don't know if the user actually
_read_ anything". `seen` is what is stored, given and asked for. `unseen` is the list, and the counts.

**A thread is unseen if any message that came in to it is** (the owner, 2026-12-31, in 5.6). So nothing that is unseen is
ever hidden behind something newer. It was if the last one to arrive was, and before 5.4 if the one with the latest time was.

**The thread's row says which messages are unseen,** in `unseenNumbers`, and the messages' own rows no longer do. It is a list of
ranges of their numbers: `[3, 5, 9, 9]` is 3, 4, 5 and 9. So marking a thread seen writes one row, and never one for each
message, and a thread with thousands of unseen messages is still small. `seen` is false when there are any, and lists, counts
and `thread.seen` go by that. A thread without `seen` counts as seen. One package has all of this,
[`internal/kernel/unseen`](../../../internal/kernel/unseen/unseen.go).

- **`arrived` is the number of a message,** from 1 for the first that came in to its thread. The thread's row has that of the
  last. It never goes down. Your own messages have none, and are always seen.
- **Whatever comes in is unseen, whatever its time,** unless a rule marked it seen. The others stay as they are. That it is
  unseen is a rule's choice too, ["New mail is unseen"](RULES.md#after-everything). It is core's own and runs last, so a rule
  of yours can choose otherwise first (the owner, 2026-12-31).
- **Marking a thread seen marks every message that [the client had](ORGANISING.md#moving-a-thread-that-has-just-changed),** which
  are those numbered up to its `arrived`. What came later stays as it is, so the thread stays unseen if any of that is.
- **Marking a thread unseen marks only the last message that arrived,** even when a reply of yours is newer.
- **A rule can mark the thread too,** [when it moves or its time comes](RULES.md#marking-a-thread-seen-or-unseen) (6.26). Seen is then
  every message that is there, as it is core and not a client that marks it.
- **`messages:modify` marks chosen messages of one thread,** up to 100, and leaves the others alone (5.6). It is all one
  transaction, of the same rows as marking the thread. A message of yours can't be marked.

**What was stored before 5.6 keeps the state that it had** (the owner, 2026-12-31). There is no wipe and no job that goes
over it. **The new names of 2027-01-02 are an exception:** nothing reads the old ones, so `test` is emptied. The
code for what follows stays as it was:

- **An unseen thread with no `unseenNumbers` is unseen because of its last message,** and all its others count as seen. An older
  version of a function can also leave a thread like that during a deployment. If `seen` is true, `unseenNumbers` counts for
  nothing.
- **The messages from before 5.4 have no numbers,** and their thread's go on from its `count`. So they count as known, and the
  numbers up to the `count` are free for them. The last of them to come in counts as having the thread's own number, and that is
  written on it before another message comes in, or when something is marked unseen by hand. Any other that is marked unseen by hand
  gets the lowest number that no message of the thread has, the oldest first. So two never share one.
- **About 35 of those can be marked unseen in one call,** as each needs two rows of its own. More are an error, and nothing
  changes. There are only some in test.
- **A thread stored before 4.4 can be marked seen, but not unseen,** as it doesn't say which message came in last. There are only
  some in test, until it is next emptied.

## Sync

**A client compares what it holds with what core has.** It doesn't ask "what changed since N?", so
there is no history to keep, expire or replay.

Each label, places and core's own included, has one row a month (`MONTH#<label>`), holding its thread counts and a **fingerprint**: the
sum of a 64-bit hash of (thread ID, `rev`) over the threads in that label and month. A commit adjusts it
with an `ADD` of new minus old. A client works out the same sum from the list it holds.

**The hash** is the first 8 bytes of the SHA-256 of `<thread>#<rev>`, in UTF-8, as a big-endian number. The sum is modulo
2^64. For thread `t1` with `rev` `r1` it is `7b6036dd0a6e6eaf` in hex. The number that core stores may be negative or
longer, so it is only right modulo 2^64.

**Months are in UTC,** whatever the account's time zone, so that core and every client agree on them. Early on 1 January
in New Zealand, new mail still counts in December.

1. The client sends each label with the first month it wants, its fingerprint for each month it
   holds, and for the latest two months one for each day as well.
2. For each month that differs, core reads that month's label rows and returns the list: thread ID,
   `rev`, last date. **A later month the client didn't mention counts as different**, so January's
   mail reaches a client that last looked in December. Given day fingerprints, it returns only the
   days that differ, so a busy inbox doesn't resend a whole month because one email came in.
3. Once every page of the list is in and its sum matches the fingerprint sent with it, the client
   replaces its own list. If it doesn't match, a commit was landing: it asks again after a moment, up
   to 5 times, then carries on and tries later.
4. It fetches every thread whose stored copy has a different `rev` from the list. **It keeps the two
   `rev`s apart**, so an app closed half way still knows what it has to fetch.

**Equal fingerprints mean the client's list is core's list**, however long it was away. A half-seen
commit, a lost nudge or a bug on either side shows as a difference and is put right next time.

- **While the app is open,** the nudge lists the thread IDs that changed, so it fetches just those in
  one call. It compares fingerprints at startup, on reconnecting, on regaining focus, and every few
  minutes.
- **A window is a label and a range of whole months.** Widening it means asking for another month. A
  client can hold a month's list without fetching all its threads. Long lists are paged.
- **A missing thread is gone.** No tombstones are kept for clients.
- **Labels and rules** are few, so sync compares one fingerprint for all the labels and one for all the rules. An open
  thread, people and settings use an `ETag`.
- **A nightly job recalculates every current fingerprint.** It corrects a wrong one, on condition that
  it hasn't changed meanwhile, and raises an alarm.

### Why not one version number for each account

JMAP needs a number, and the previous system had one. The first draft here did too.

| | Account-wide number | Comparing |
| --- | --- | --- |
| After a mistake | A missed change stays missed | The next comparison repairs it |
| Away a long time | Reload everything after 90 days | The same as any other time |
| A client after a restore | Needs a special marker | Nothing special |
| Rules to get right | Gaps, expired rows, rows still landing, deletions, first position | Sums match, or ask again |
| Catching up | One call, sized by the changes | Usually two calls, sized by the months that changed |
| Writes | Fewer | Each label row is rewritten when its thread changes: about $0.50 a month for ten accounts |

Reviewing the draft found six separate ways its number could lose or stall changes. Each was fixable,
but the comparison has none of them. The price is a little more reading and writing, and a client that must
keep its list and its sums in step.

## Any position in a big inbox

The month rows' counts turn a scroll position into a month, and the label rows for that month give
the place. That is one small read (20 years is 240 rows) and one page.

## Import (a later version)

Not part of 0.1 to 0.3 (the owner, 2026-12-26), so nothing here is to be planned now. What the design
already gives it: repeatable message IDs, `sortAt` for original dates, and a commit path that
doesn't care how old a message is. **Imported messages must use that path**: an earlier idea of a
separate fast one let imported and live copies of an email overwrite each other. When it comes, old
mail is summarised up front, at about $37 an account, if a rule asks for summaries.

## Trash, spam and new mail

These are [places](ORGANISING.md#places), and a thread is in one place only. Trash and spam also take it out of `all`.
A new message brings a thread back from archive or trash ([decision 8](README.md#decisions-for-the-owner)), by the
[starting rule](RULES.md#the-starting-rules) "Back again". Without that rule, new mail stays in the archive, but ["Not
left in Trash"](RULES.md#after-everything) still brings it out of trash.

**Spam is dealt with at the top of [the list](RULES.md#the-starting-rules), unless you change the order.** Whatever the
rules say, a [`suspect`](TYPE-CONTRACT.md#variables) message starts a thread of its own, and [no keys point to
it](TYPE-CONTRACT.md#how-core-finds-the-thread). "Suspect mail" puts that thread in spam.

**What joins a thread in spam is for the rules** (the owner, 2026-12-31). This replaces a check in core that no rule could
weaken. The starting rule "More spam" does what that check was to do: if **every** incoming message in the thread is
verified and from one address, and this one is too, it joins, and stays in spam, unseen. "Join" takes any other to a thread
that isn't in spam, or to a new one, which takes over the conversation's keys. So nobody can hide real mail by getting a
thread marked as spam first, unless [a rule of yours lets them](RULES.md#what-core-doesnt-stop).

- **The thread's row has that one address in `onlyFrom`,** and has none once that stops being so, for good. Your own
  messages don't count. A thread with mail from before 5.4 has none, so nothing joins it in spam.
- **If you put a friend's thread in spam by mistake,** what they write in it goes there too, until you move it out.

**Writing in a thread in trash brings it back,** by ["Not left in Trash"](RULES.md#after-everything) too. Out of spam,
a [starting rule](RULES.md#the-starting-rules) does it, and only for mail you send (proposed).

A message "arrives" only when it is live, incoming and stored for the first time, so not when you sent it yourself.
**Imported messages and repeat deliveries never move a thread or send a notification.** Repeats run no rules at all.

## Deleting for good

**There is one way, whether you or [a rule](RULES.md#deleting-for-good) asked** (for rules, proposed). Until something
does, trash and spam stay, and take up storage and the search index.

1. **One commit** marks the thread row `purging`, removes its label rows and timer and updates their months, adds a
   `PURGE` row for 7 days later, and logs who or which rule did it. It is hidden at once, and no new download links
   are given. **The 7 days** (the owner, 2026-12-26) are in case somebody else did the deleting. **`jobs` never starts
   step 3 before then, whatever asked it to:** the event, the daily job or a retry.
2. **From then on nothing can join the thread.** Intake treats a key that leads to a purging or missing
   thread as absent, and points it at the new thread. A repeat of one of its messages counts as purged.
3. **`jobs` first saves a marker in S3, under `purges/`:** the thread's message IDs and vector counts. Every pass and
   restart works from it, as the rows it describes are about to go.
4. **Drafts that ask for this thread aren't in it, so they stay,** and then ask for none. **For each message, `jobs`
   first writes its tombstone, which stays for 90 days.** Then it removes the message, in an order that can restart
   anywhere: its vectors; its [address rows](#rows-for-each-address), and **only the keys and tags that still point to this thread** (a weak key
   loses just this thread's entry, and its row goes only when no entry is left); every file under its prefix in
   `mail/`, with the stored envelope last; then its row, lowering the vector count in the same transaction
   so that a repeat can't lower it twice. After the last message go people made automatically who have nothing left,
   then the thread row, with `message.purged`. **For one message that a rule deletes,** the steps are the same with
   the message row in place of the thread's, and the thread keeps its keys and tags. If the thread had counted it, as
   with one you sent, it is worked out again, and goes too if nothing is left in it.
5. **A second pass an hour later** removes anything written by work that was already under way,
   such as indexing or an upload link. `enrich` also re-checks the tombstone after it writes. Only
   then does the `PURGE` row go. The daily job starts any `waiting` row that is due, and restarts any `erasing`
   one left unfinished.

**Undoing it** within the 7 days is an operator command. It clears `purging`, rebuilds the label and month rows, and
moves the thread to the trash, so [the rules for that](RULES.md#after-a-thread-moves) run. A message goes back in its
thread, or in one of its own in the trash. Replies that came meanwhile stay in their own thread. Until then lists,
search and sync all treat a `purging` thread as gone. A restore from backup may bring a waiting thread back into the
trash, like any other recent change.

Backups hold the deleted rows for up to 7 days, the accepted limit, and S3 keeps the old versions of the files for 7
too. So what is deleted is gone from everywhere in jmail within about 14 days, except [a file that is still
locked](#a-locked-file-goes-later).

Vector counts are written before vectors and removed after them: a count that is too high
is harmless, and one too low hides results. Replacing a message's content follows that order too: raise the count if
there are more vectors than before, write the new ones, delete the leftovers. The count stays if there are fewer (11.2): that it
is lowered is **superseded**, as the leftovers go after the commit. The
[keys](../SEARCH-DESIGN.md) are the same each time (`<message>#0` and on), so a new vector overwrites the old one, and
**only chunk numbers the new version doesn't have are deleted**.

**Other big deletions run as jobs in pieces:** removing a label from many threads, and closing an
account.

**Closing an account** stops all access at once, and also waits 7 days. Nothing else changes in that time: its
directory rows stay and its mail is still received, so an operator can undo it with nothing lost. Then `jobs`
marks its addresses closed, purges every thread, its vector index and its other directory rows, and sends
`account.deleted`. **The address rows stay, marked closed**, so that its mail is refused and doesn't fall
through to whoever owns `*@domain`. Only the operator can release one.

### A locked file goes later

**What matters is that there is a known time after which anything deleted is gone. A lock is a fine exception to it,**
as a lock is there to say that nobody may delete the file yet (the owner, 2026-12-31).

- **`jobs` deletes files the ordinary way.** S3 hides each one at once, and keeps it as an old version. No function can
  delete a version, locked or not. That `jobs` bypasses the lock is superseded.
- **The bucket removes old versions by itself,** by a rule on `mail/`: 7 days after the delete, or when the file's lock
  ends if that is later. S3 can take a day or two more.
- **So only new files take longer.** In prod a lock lasts 30 days from when the file was stored, whatever the age of its
  message: a save or a type's new content stores new files. A file that was more than about 16 days old when you deleted
  the message goes within the usual 14 days, and a newer one about 30 days after it was stored.
- Until then an administrator can still get the file back, and nobody can through jmail.

## Lists with several filters

One set of rows drives each list, and the rest of the filter is checked on each thread or message:
the address if there is one, otherwise the label, otherwise the place, otherwise `all`. Type, dates, and read and
flagged state are carried on, or found from, those rows. Each call examines at most 2,000 rows,
then returns what it has with a cursor.

## Moving, merging and splitting

Not built yet, but the model allows it. A move rewrites the message's thread and its membership
row, and recalculates both thread rows. A merge repeats that in pieces of about 25 messages. The
losing thread's row becomes a pointer to the winner first, so links and new replies already go to
the right place. Search needs no change, as vectors don't hold the thread.

## Emptying test

`make reset ENV=test` empties core in test, and refuses any other environment. It counts first, and deletes nothing until
the operator types `test`. With `DRY_RUN=1` it only counts. It scans the table, for keys only, as it runs with the
operator's own login and not as a Lambda.

**It keeps who has which account and address,** and nothing else:

| PK | SK |
| --- | --- |
| `LOGIN#…` | `META`, `ACCT#…` |
| `USER#…` | `META`, `ACCT#…`, `LOGIN#…` |
| `ACCTS`, `DIRLOG` | Any |
| `ADDR#…` | `META` |
| `A#<acct>#STATE` | `META` |
| `A#<acct>#OWN` | Any |

- **A new kind of row goes too, unless it is added to the list,** here and in
  [the code](../../../internal/reset/kinds.go).
- **Every file goes, with its old versions,** the copies of `DIRLOG` rows under `directory/` among them. The logins in
  Cognito stay. Once Object Lock is on, this will need the right to bypass it.
- **Every search index goes, with all that is in it.** An account gets its own again with its next message.
- **It goes on until a whole pass finds nothing,** as mail can arrive meanwhile. If it is stopped, running it again
  carries on.
- **Mail that waits in `jmail-email`'s queues can still arrive afterwards.** A reset doesn't touch another repo's storage.
- **It stores one message again,** the made-up one that [`jmail-web`'s browser
  test](../IMPLEMENTATION-PLAN.md#the-browser-tests-account) opens. If that fails, the reset has still worked, and core's
  next deployment stores it.
- **It refills nothing else.** `ses-mail` has [a command that sends stored events
  again](SES-MAIL-CHANGES.md#8-send-stored-events-again).
- **Types register again by themselves,** when they next start or send a message. Until then core doesn't know them, so
  **a type can change its `audience` in test after a reset.**

## Backup, restore and export

- Point-in-time recovery on the table, 7 days. A restore makes a new table, so its name is a
  setting. Files are protected by versions and Object Lock.
- **A restore mustn't lose a message, whether it arrived or you or a rule wrote it.** So each has a **stored
  envelope** in S3, under the message's prefix in `mail/`, kept as long as the message:

  | | Stored | So that |
  | --- | --- | --- |
  | A message that arrives | By `ingest`, before the commit, with [what plugins gave](MODULES.md#keeping-results) | Nothing is accepted and then lost |
  | A message you send | After the commit that gives it a thread and hands it over to be sent | It says where the rules put it |
  | A private message, such as a note, from you or [a rule](RULES.md#adding-a-message) | After each commit that adds, changes or finishes it, and before the caller is answered | It says only what was really committed. A rule may decide differently when a commit starts again |

  A private message's envelope holds the whole of it as it now is, with its thread, the message that caused it, the
  rule that wrote it, whether it is done, by whom and when, and its save number. Each save
  is a new file, and the highest number wins. If the function dies before writing one, the repeated call writes it, and the daily sweep checks for
  any still missing.

  **So far** (11.1 and 11.2) it has `thread`, `wantedThread`, `writtenBy`, the ID of the user, and `save`, its number, beside the
  envelope, and from the second save `editedAt` and `editedBy`. The message's row has all but the thread too, the number as
  `saves`, and the hash of the `request` that made it. So a repeat of that is known for good, and not only for 24 hours. A
  message has no "deleted" there, as [a single one can't be removed](CLIENT-NEEDS.md#changing-and-deleting-a-note).
- **After a restore, and before anyone can log in, a repair job:**
  1. runs every marked purge again, as restored rows would bring that mail back. Each purge's marker (IDs and counts
     only) stays in `purges/` for 90 days
  2. commits every arrived message stored since 15 days before the restore point, as one may have waited 14 days in a
     queue. Those already present change nothing. New ones go through the rules as they were at the restore point,
     **except that `addMessage` and `finishMessages` do nothing** and [no plugin is
     called](#modules-and-tags-after-a-restore). What private messages say, and whether they are done, comes only from
     step 3
  3. commits each private message whose save number is higher than the restored row's, exactly as its envelope says.
     It goes in its thread, or if that is gone, the one that now holds the message that caused it, or else a thread of
     its own. A message you sent is put back in the same way, and never sent again. One of yours that had no thread
     yet has [its rules](RULES.md#after-you-save-or-send) run, with the limits in step 2.
- **So a rule made, changed or deleted since the restore point makes no difference to what it had already added.** Its
  words, your changes to them, and whether it is done all come back.
- Clients need nothing special: comparing puts them right. Changes to labels, places, rules and read state made since
  the restore point are lost. **So the rules come back as they were at that moment:** their steps, order, `enabled`,
  and which versions of the starting rules they are from. One you deleted since is back, and mail that a lost rule put in a
  thread you picked is back in the thread its keys lead to. **The runbook pauses summaries and timers first,** until
  the user has checked the rules.
- **Nor may it undo a change of who owns what.** Every change to [directory rows](#directory-rows),
  removals included, adds a numbered `DIRLOG` row in the same transaction, so **only changes that
  happened are recorded, in their real order**. The row is copied to S3, under `directory/`, which only the base
  role can read, before the caller is told the change is done. The daily sweep copies any that were
  missed. Copies are kept 90 days.
- **The repair job applies the `DIRLOG` copies after the restore point first**, before any mail. So a new
  account's owner can log in, a moved address delivers to the right account, and a closed account stays
  closed and gets no replayed mail. Account setup then runs again for any account that lacks it. Type
  manifests aren't recorded, as each type can register again.
- **One table returns to one moment**, logins and mail together. AWS doesn't say whether a commit in progress at that
  moment can come back in part, so before replaying, the same job commits again any message that is incomplete, and
  repairs the rest. **The thread row's own state is kept as restored:** its labels and place with all they record, its
  timer, `purging`, and since 5.6 [which messages are unseen](#read-state), as only it says so. Only what comes from
  messages is worked out again (`count`, `arrived`, `lastAt`, people, preview, `open`, the last message each rule added), then the label, month and `DUE` rows are rebuilt from the thread
  rows. If a thread row is missing, the thread is unseen because of its last message to arrive, and
  nothing else in it is, as for one from before 5.6. Its place and labels come from any label rows left. Otherwise it goes in `spam` if
  the message that started it is `suspect`, and in `inbox` if not, without running your rules, so that nothing is
  hidden. It writes the tombstones of every marked purge.
- **Timers are as they were too.** A thread taken out of the trash since the restore point is back in it, with its old
  timer. That is why timers are paused until the user has looked (proposed).
- **Contacts and their labels** made since the restore point are lost too, so a new shop has to be added again.
- Export is a Step Functions job: raw originals with their media types, and JSON Lines for threads with their tags,
  labels, contacts with theirs, summaries and rules, and for messages with no original, such as notes,
  with which are open or done and which a rule wrote. A rule for a thread that is gone comes out as it is, and says so. Raw
  email comes out as EML without core knowing what EML is.

### Modules and tags after a restore

- **Tags are in the table,** so they come back with it. Those set since the restore point are set again as the
  messages are replayed, in the order they came.
- **No plugin is called in a replay.** What each gave is in the message's stored envelope. Its [references are kept as
  "the answer to that question"](MODULES.md#keeping-results), so core asks the questions again and gets today's
  threads. Where there is no result, the module counts as failed.
- **Built-in modules do run,** as they are core's own code.
- **A tag row that is missing** for a commit caught in the middle is written again from the thread row. If two threads
  claim it, the later one has it.
