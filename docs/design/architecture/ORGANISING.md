# Labels, places and rules

How a thread is kept track of. This came from trying the [`jmail-web`](https://github.com/jarrod-lowe/jmail-web)
mock-up on real people (2026-12-27).

**Core has two ideas here: labels and rules.** A label says something about a thread. A rule says **when**
something happens, **if** something is true, **do** something. A place, such as Desk or Archive, is a label that a
thread has exactly one of.

This replaces two earlier ideas: that Inbox and Archive are labels like any other, which let a thread be in both, and
that places and labels are separate things, which made core treat each place as a special case.

**People still see two things,** because they answer different questions:

| | Place | Label |
| --- | --- | --- |
| Answers | What am I doing with this? | What is it about? |
| How many | Exactly one | Any number, up to 9 |
| Mainly for | Getting through mail | Narrowing a search |

## Labels

What core knows about a label:

| | Says | Example |
| --- | --- | --- |
| `set` | A thread has exactly one label from this set. **Core enforces it,** so no client can get it wrong. `place` is the only set | `place` for Desk, none for Travel |
| `needsDay` | It can only be put on with a day | A day |
| `indexed` | It is [in the search index](#labels-are-in-the-search-index) | Yes for your own labels |
| `putOnBy` | Who may put it on: you, your rules, or only core | Only core for Sent |
| `name` | Yours, and never translated. A built-in label has none, and its [words](PROTOCOL.md#languages) come from core | – |
| `icon`, `tab`, `order` | How a client shows it. Core never reads these | Desk is under Waiting |

**The label holds no behaviour.** What happens to a thread because of its labels is in [the rules](#rules).

**Each label on a thread is an entry,** which says:

- **`by`**: `you`, `core`, or which rule. One put on by a job carries the job's ID too.
- **`at`**: when.
- **`day`**, if the label needs one.
- **`from`**, for a place: the one before it.

A client can then always answer "why is this here?" and "since when?".

- **A label has an ID, and its name is separate,** so renaming changes one row. Names are unique, ignoring
  case. They are plain text.
- **By hand always wins.** Taking off a label that a rule added is remembered on the thread, and no
  rule puts it back. Putting it on by hand clears that.
- **Built-in labels are part of core's release,** in one data file. They aren't stored for each account, so adding one needs
  no change to stored data. They can't be deleted or renamed.
- **`flagged` is a built-in label** that you or a rule can put on, and doesn't count towards the 9.
- **`sent`, `drafts`, `unread` and `all`** are built-in labels only core puts on, worked out from the messages and
  the place. `all` is everything but trash and spam.
- A rule can't add a tenth label. It is skipped, and logged.
- Deleting a label takes it off every thread, as a [job](DATA-MODEL.md#deleting-for-good), and stops the rules that
  add it. It never deletes mail, and [can be undone](CLIENT-NEEDS.md#undoing-a-deleted-label) for a day.

### Labels are in the search index

Narrowing a search is what your own labels are for, so **the search must apply them, not drop results
afterwards**. Checking them later could lose the right message before its label was looked at.

- Each vector holds the IDs of its thread's `indexed` labels. This changes
  [SEARCH-DESIGN.md](../SEARCH-DESIGN.md#filter-metadata), which left labels out. The spike's filter searches did
  use them.
- They were left out because changing one rewrites every vector of the thread. Most are put on by a rule
  before the message is indexed, so that is rare.
- **Cost, worked out from the spike's prices and not measured:** a label on 10,000 old messages rewrites about
  0.19 GB of vectors, or about US$0.04.
- `enrich` does the rewriting, minutes later at most. Core still checks labels against DynamoDB before
  replying, so a label taken off never shows. One just added may be missed until then, and the reply
  says `incomplete` while a rewrite is waiting.
- **Places, `flagged` and `unread` aren't `indexed`,** as they change all the time. A search with one of those is still
  checked afterwards. So is leaving out trash and spam.

## Places

| Place | Shown as | Holds |
| --- | --- | --- |
| `inbox` | Sweep | New, and not looked at yet |
| `now` | Now | Kept, to deal with |
| `listen`, `desk`, `think` | Waiting | Needs headphones, a desk, or some thought |
| `day` | Waiting | Comes back on a day, or sooner if something arrives |
| `archive` | – | Done with, and kept |
| `trash`, `spam` | – | [Deleted after 30 days](#the-built-in-rules) |

**Core's code names only `inbox`, `trash` and `spam`:** the place to fall back on, and the two with
[protections of their own](#what-isnt-a-rule). The rest are only in the data files of labels and rules.

**Moving a thread is putting on another place.** Core takes the old one off in the same commit. Taking a place off without
giving another is refused, and so is giving two.

The entry for a thread's place replaces what were separate fields, and all of it goes when the thread next moves:

| A client wants | From the place's entry |
| --- | --- |
| How long it has been there, to ask "Still want this?" | `at` |
| The day it returns | `day` |
| Why it came back, which a client always shows | `by`, `at` and `from` |
| When you last answered "Still want this?" with yes | `keptAt`. A client asks again only long after that, on any device |
| When it was [left for later](CLIENT-NEEDS.md#left-for-later) in Sweep | `leftAt` |

The last two are the user's answers, so nothing else can give them.

A thread also has **`nextStep`**: a line the user wrote about what to do. Private, like
[a note](TYPE-CONTRACT.md#private-types).

**Moving a thread takes effect at once**, on every screen. Testers took a move that waited for a second button
to be finished already.

### Moving a thread that has just changed

A reply can arrive while a thread is being archived on a phone that hasn't heard of it, above all one that is
offline. The user would never see it. So **each thread in a `threads:modify` call that moves it or marks it read
carries `seen`**, the newest message the client held.

- **If newer incoming messages have arrived, the result is as though they came just after the move.** Archiving
  then leaves the thread in `inbox`, and moving it to `desk` leaves it in `now`. Core uses what the rules
  [decided about each message](#when-your-rule-moves-a-thread) when it arrived, not the rules as they are now. So one that your
  rule archived doesn't undo your move.
- **Marking read marks only what was seen,** so the newer message stays unread.
- Moving to `spam` or `trash`, or deleting for good, is refused with `conflict` instead, and the user looks again.
- **Undo works the same way,** as it is an ordinary change carrying `seen`.
- Other labels and the next step don't need it.
- The reply gives each thread's real new state, and the client shows that.

## Who sent it, and what it's about

The client treats a friend, a shop and a build server differently, and folds together several notifications about
the same thing. A type gives core two things to make that possible, both in
[the envelope](TYPE-CONTRACT.md#the-envelope):

- **`senderKind`**: `person`, `organisation`, `bulk`, `notification` or `unknown`. It is a guess, so it may change how
  a thread looks, and never where it goes or whether it is shown. A client treats `unknown` as a person, so
  nothing personal is folded away.
- **`about`**, for a notification: a `key` for the thing, its name, how it stands (`good`, `bad`, `waiting` or
  `none`, with the sender's own words for it), and one link.

The thread row holds both, from its latest incoming message. Threads with the same `about.key` stay separate, and a
client may fold them together on screen.

**A stranger can write all of this.** The link must be `https`, a client shows which site it goes to, and nothing
is fetched from it. The status is what the email said when it was sent, and may be out of date.

## Rules

A rule is **when**, **if** and **do**. Built-in rules and your own are the same thing, run by the same code and shown in the same
list.

| | Built-in rules | Your own |
| --- | --- | --- |
| **When** | A message arrives or is saved. A label's day comes. A time in a label has passed | A message arrives |
| **If** | The above, and also where the thread is | [Details of the message](#what-a-rule-can-match) |
| **Do** | Move the thread, or delete it for good | Add labels, move the thread, or both |

### The built-in rules

Every account has these. They can't be deleted.

| | When | If | Do | You can change |
| --- | --- | --- | --- | --- |
| 1 | A message arrives | Its type says it is [`suspect`](TYPE-CONTRACT.md#the-envelope) | Start a thread in `spam` | – |
| 2 | A message arrives | It starts a thread | Put it in `inbox` | – |
| 3 | A message arrives | The thread is in `listen`, `desk`, `think` or `day`, and it isn't an automatic reply | Move to `now` | Which of these places |
| 4 | A message arrives | The thread is in `archive` or `trash` | Move to `inbox` | – |
| 5 | You save or send a message | It starts a thread, and you chose no place | Put it in `now` | – |
| 6 | Its day comes | The thread is in `day` | Move to `now` | – |
| 7 | 30 days have passed | The thread is in `trash` or `spam` | [Delete for good](DATA-MODEL.md#deleting-for-good) | The number of days, from 7 to 90 (proposed) |

- **They are part of core's release,** like built-in labels. An account stores only the values it changed.
- **An automatic reply** is one with `hints.automatic`, such as an out-of-office message. It is stored and shown, and
  the day stands.
- **What you add to a thread yourself, email or note, moves nothing.**
- **"No answer yet" isn't stored.** A client sees it from the messages: you wrote last. So "wait
  for a reply" is just `day`, and every wait ends.
- **Days are in the account's `timeZone`,** an account setting. Once an hour `jobs` returns the threads whose day
  has begun there. Each due thread has a `BACK#<day>` row, removed in the same commit as any move.
- **A changed number of days** counts for what goes into the trash from then on, so nothing is suddenly due.

### What a rule can match

"Same sender" or "same subject" isn't enough. GitHub sends everything from one address, so a rule for
pipeline failures has to look at why the email was sent:

```json
{
  "when": "message.arrives",
  "match": [
    { "field": "from", "op": "is", "values": ["notifications@github.com"] },
    { "field": "email.reason", "op": "is", "values": ["ci_activity"] },
    { "field": "subject", "op": "contains", "values": ["run failed"] }
  ],
  "except": [{ "field": "email.list", "op": "contains", "values": ["sandbox"] }],
  "do": { "addLabels": ["lb_7f2"], "moveTo": "archive" }
}
```

- **Every `match` must hold, and no `except`.** Any one of a condition's `values` is enough. Nothing nests.
- **Ways to match:** `is`, `contains`, `startsWith`, `endsWith`. Case is ignored.
- **In text** (`subject`, `text` and facts of kind `text`), punctuation and repeated spaces are ignored too, and words match
  from their start, so `tidewatch rel` finds "Tidewatch: release".
- **In addresses, and facts that are a choice, every character counts.** `build-bot@example.com` and
  `build.bot@example.com` are different senders.
- **No regular expressions**, as they are hard to read and a bad one can stall intake.
- **Fields every type has:** `type`, `from`, `to`, `subject`, `text`, `hasFile`.
- **Fields of one type** are [declared in its manifest](TYPE-CONTRACT.md#facts) and named `<type>.<key>`. Core compares
  them without knowing what they mean.
- **Rules look at messages. Labels and moves are on the thread.**
- **A `from` condition fails if `senderVerified` is `no`,** so a forged email doesn't pick up a trusted label, or get
  archived as though it came from a shop.
- Your rules never match private messages, and don't run for a `suspect` message or a thread in `spam`.
- At most 200 rules an account, 10 conditions a rule and 20 values a condition.

### When your rule moves a thread

**A rule may archive, or move to any ordinary place** (the owner, 2026-12-27). That is `inbox`, `now`, `archive` and the waiting
places, but not `day`, as a rule has no day to give.

The danger is hiding something the user hasn't seen. So **a rule decides about the message that matched, not about
the rest of its thread:**

| The thread is | Your rule moves to `archive` or a waiting place | Your rule moves to `inbox` or `now` |
| --- | --- | --- |
| New | It starts there | It starts there |
| In `archive` or `trash` | It goes there. So an archived thread stays archived, and what a rule files is never left in the trash to be deleted | It goes there |
| In `inbox` or `now` | It stays, as other mail in it may be unseen | It stays |
| In a waiting place | It stays. This message doesn't bring it back | Rule 3 applies as usual |

- **It replaces rules 2 to 4 for that message, never rule 1.**
- **A later message that the rule doesn't match brings the thread back as usual.** If a person replies in a thread of
  notifications your rule archives, you see it.
- **The message records what was decided:** the rule, and where it said. That is what lets a move made
  offline, and a client, know it later.
- **A client always shows that a rule did it, and which.** The thread stays unread, and is in `all`, in `unread` and in
  every search.
- No [phone notification](CLIENT-NEEDS.md#phone-notifications) is sent for a message that a rule files anywhere but `inbox` or
  `now`.

**Your rules can't move to `trash` or `spam`, or delete for good** (proposed, and for the owner to
[decide](#undecided)). A rule that is too wide then costs a look in Archive, and never the mail.

### How rules run

- **Each event runs the rules once, and a rule can't set off another.** Every rule sees the thread as it was before the
  event. So two rules can't pass a thread back and forth.
- **Your rules are in an order you choose.** All that match add their labels. **The first that matches and has a move decides
  the place,** and the rest of the moves are ignored.
- **`ingest` runs them inside the commit,** so a message arrives labelled and in its place, and is indexed once. If
  the commit has to start again because something changed, so do the rules.
- **A repeated delivery runs nothing,** as its message is already there.
- **A rule that fails to run is logged, and never stops a message being stored.** If one of your rules fails, the built-in ones
  still run, so the message is seen.
- Rules must not read summaries, as [nothing acts on those](README.md#background-work).

### Making one

The client starts from a message, shows the details it really has, and the user picks which matter and
how each must match. Nothing is picked for them.

`POST /rules:preview` takes an unsaved rule, and returns:

- **the threads it matches**, with where each would have gone, and whether an earlier rule would have decided first, and
- **near misses:** messages that fail exactly one condition, and which. They show whether a rule is too
  narrow.

It reads one address's messages if the rule has a `from` that `is` something, and otherwise the newest.
It examines at most 2,000, and says how far back it got.

**Saving a rule affects new mail.** Two separate choices cover mail already here, each done as a job that can be undone, since
what it put on carries the job's ID:

- **Add the labels** to every thread with a message that matches.
- **Move the threads.** Only those still in `inbox` in which **every** incoming message matches. Each is checked again in the
  commit that moves it. Undoing puts back only the threads still where the job left them.

## What isn't a rule

A rule decides **when** something happens. Core decides **how** it is done safely, and no rule can turn these off:

- **Exactly one place,** and [`seen`](#moving-a-thread-that-has-just-changed) on every move by hand.
- **Deleting for good:** checking that the thread is still in the trash, [the order things are
  erased in](DATA-MODEL.md#deleting-for-good), and holding off [after a restore](DATA-MODEL.md#backup-restore-and-export).
- **What may join a thread in `spam`,** and what a `suspect` message may join. That is settled
  [before any rule runs](DATA-MODEL.md#trash-spam-and-new-mail).
- **By hand wins.**
- **Private messages** never match your rules.

## Undecided

- **Whether your own rules may move to `trash` or `spam`,** or delete for good. Proposed: no.
- **Places of your own,** such as "At the shops". Each would be one more label in the `place` set, added to rule 3. But a
  list of fixed places keeps the buttons the same everywhere, and deleting a place needs somewhere for its threads to go.
- **More special cases that could go the same way:** `nextStep` could be a private message pinned to its thread, and
  `senderKind` and `about` could be [facts](TYPE-CONTRACT.md#facts). Unchanged for now.
- **Correcting a wrong `senderKind`** for every message from an address.
