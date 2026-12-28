# Labels, places and contacts

How a thread is kept track of. This came from trying the [`jmail-web`](https://github.com/jarrod-lowe/jmail-web)
mock-up on real people (2026-12-27).

**Core has two ideas here: labels and rules.** A label says something about a thread. A rule is a short list of steps
that runs **when** something happens, such as a message arriving. This page has what labels, places, open messages and
contacts mean, and [RULES.md](RULES.md) has rules. A place, such as Desk or Archive, is a label that a thread has
exactly one of.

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

**The label holds no behaviour.** What happens to a thread because of its labels is in [the rules](RULES.md).

**Each label on a thread is an entry,** which says:

- **`by`**: `you`, `core`, or which rule. One put on by a job carries the job's ID too.
- **`at`**: when.
- **`day`**, if the label needs one.
- **`from`**, for a place: the one before it.

A client can then always answer "why is this here?" and "since when?".

- **A label has an ID, and its name is separate,** so renaming changes one row. Names are unique, ignoring
  case. They are plain text.
- **By hand always wins.** Taking off a label that a rule added is remembered on the thread, and no
  rule puts it back. Putting it on by hand clears that, and no rule takes off one you put on.
- **Built-in labels are part of core's release,** in one data file. They aren't stored for each account, so adding one needs
  no change to stored data. They can't be deleted or renamed.
- **`flagged` is a built-in label** that you or a rule can put on, and doesn't count towards the 9.
- **`sent`, `drafts`, `unread` and `all`** are built-in labels only core puts on, worked out from the messages and
  the place. `all` is everything but trash and spam.
- A rule can't add a tenth label. It is skipped, and logged.
- Deleting a label takes it off every thread and [person](#contacts), as a [job](DATA-MODEL.md#deleting-for-good), and
  stops the rules that use it. It never deletes mail, and [can be undone](CLIENT-NEEDS.md#undoing-a-deleted-label) for a day.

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
| `trash`, `spam` | – | [Deleted after 30 days](RULES.md#the-default-rules), unless you turn that off |

**Core's code names only `inbox`, `trash` and `spam`:** the place to fall back on, and the two with
[protections of their own](RULES.md#what-core-makes-sure-of). The rest are only in the data files of labels and rules.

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

**Moving a thread takes effect at once**, on every screen. Testers took a move that waited for a second button
to be finished already.

### Moving a thread that has just changed

A reply can arrive while a thread is being archived on a phone that hasn't heard of it, above all one that is
offline. The user would never see it. So **each thread in a `threads:modify` call that moves it or marks it read
carries `seen`**, the newest message the client held.

- **If newer incoming messages have arrived, the result is as though they came just after the move.** Archiving then
  leaves the thread in `inbox`, and moving it to `desk` leaves it in `now`. Core takes the unseen messages in order,
  and for each:
  1. If one of your rules chose a place for it when it arrived, that choice stands, and [is applied to the thread as
     it now is](RULES.md#when-your-rule-moves-a-thread). Your rules aren't run again. So one that your rule archived
     doesn't undo your move.
  2. If none did, core runs the [default rules below yours](RULES.md#the-default-rules) again for its place alone,
     those that are on, with the thread where you moved it. What they said on arrival doesn't count, as the thread was
     somewhere else then.
- **With "Back again" or "Answers" off,** the thread stays where you moved it, as for any later message, and the new one
  is unread.
- **So an automatic reply** leaves a thread you moved to `desk` there, and brings one you archived back to `inbox`,
  just as if it had come later.
- **A [day or delay](RULES.md#days-and-delays) that a rule set for an unseen message** still counts, from when that
  message arrived. If its time has passed, a day is no choice, and a delayed move happens at the next hourly job.
- **Marking read marks only what was seen,** so the newer message stays unread.
- Moving to `spam` or `trash`, or deleting for good, is refused with `conflict` instead, and the user looks again.
- **Undo works the same way,** as it is an ordinary change carrying `seen`.
- Other labels don't need it.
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

## Messages to be done

**What to do next isn't part of the thread's own data. It is a message** (the owner, 2026-12-27), such as a next step:
a private message that core saves, like a note. So it has a place in the thread, an author and a time, and is found by
search. One in no thread yet starts its own, in `now`: a plain to-do.

**Nothing in core is special to next steps** (the owner, 2026-12-28). They are one type, from the note repo, and any
private type that saves can say the same in [its manifest](TYPE-CONTRACT.md#types-that-only-save): **`untilDone`. The
client shows such a message on its thread's card until it is marked done.**

**A message is open if its type has `untilDone` and it isn't done yet.** That is what "open" means everywhere here.

- **The thread row holds `open`:** the ID of each open message, newest first, and the type, first 200
  characters and author of the newest. So a list needs no extra read. The card shows the newest and how many more
  there are.
- **At most 20 open in a thread.** Another by hand is refused, and by a rule is skipped.
- **Done** is `POST /messages:modify` with `done`. The message's row then holds `done`, with `by`, which is `you` or the
  ID of the [rule that finished it](RULES.md#finishing-messages), and `at`, when. The message stays in the thread, shown as
  done, and the next open one takes its place on the card. Undoing is the opposite call.
- **Changing and deleting** are [the same as for a note](CLIENT-NEEDS.md#changing-and-deleting-a-note). A deleted one
  leaves the card, and restoring brings it back.
- **None of this moves the thread,** and moving the thread finishes nothing. So a thread that comes back still has its
  open messages.
- **Adding one while moving a thread is two calls,** and either is fine without the other.

**Private messages never change a thread's date, preview or read state,** unless the thread holds nothing else. So
adding a note to an old thread doesn't bring it to the top of a list (proposed).

## Contacts

**A person is a contact when you have added them, put a label on them, or written to them.** Taking somebody's mail
out of `spam` counts too (proposed). Everybody else who ever sent you mail is a [person](../CONCEPT.md) as well, made
automatically, and isn't a contact.

**A group of contacts is just a label on a person** (the owner, 2026-12-28). Rules go by it, and not by growing lists of
addresses. A second kind of group would need its own names, renaming, deleting and undoing, and labels have all of
that. So "Orders" on a shop and "Shopping" on a thread are two labels from one list, and may be the same one.

- **Only labels of your own go on a person** (proposed), up to 9, as on a thread. Never a place or another built-in one,
  such as `unread` or `flagged`, as those are about mail.
- **A label on a person puts nothing on their threads.** [A rule](RULES.md) does that: `if contacts.labels contains
  lb_orders`.
- **A new shop is then one change, in your contacts,** and no rule changes.
- **You choose who has a label, and a rule trusts all of them alike.** Labels on people are put on only by hand.
- **Renaming a label changes nothing else,** as people and rules hold its ID.
- **Deleting a label takes it off people too,** and stops the rules that look for it. [Undoing
  it](CLIENT-NEEDS.md#undoing-a-deleted-label) brings back both. Somebody who was a contact only because of that label
  stays one (proposed), so their mail isn't suddenly scored as spam.

**A contact's address can be a whole domain,** such as `@shop.example`, as shops write from many.

- **It covers the domains under it,** such as `mail.shop.example`, but never crosses a domain whose owner gives names
  under it to others: a public suffix such as `co.nz`, or a shared host.
- **Saving `@` and one of those, or a big mail provider, is refused.** It would let strangers in.
- **The most exact match wins:** the address, then its domain, then each one above. So one address of a shop can be
  left without its label.
- **A contact can have several domains,** and its ID is the same for all. So a shop that writes from two has one set
  of order numbers.
- **A type supplies [the domains of an address](TYPE-CONTRACT.md#the-envelope),** nearest first, as only it knows what
  its addresses mean. `contract` holds the list of shared ones, so that core refuses the same ones when a contact is
  saved.

## Rules

They have [a page of their own](RULES.md), and so has [what they know](MODULES.md).

## Days, answers and automatic replies

- **An automatic reply**, such as an out-of-office message, is stored and shown, and the day stands.
- **What you add to a thread yourself, email or note, moves nothing.**
- **"No answer yet" isn't stored.** A client sees it from the messages: you wrote last, private messages aside. So "wait
  for a reply" is just `day`, and every wait ends.
- **Once an hour `jobs` returns the threads whose day [has started](#when-a-day-starts).** Each has a `DUE` row, removed
  in the same commit as any move.
  A [delay](RULES.md#days-and-delays) uses the same kind of row and the same job.
- **A thread is given its due date as it goes into trash or spam,** and only that date decides when "Emptying" deletes
  it, [if that is on](RULES.md#turning-a-default-off).
  So a changed number of days counts for what goes in from then on. Nothing is suddenly due, and nothing waits longer
  than it was going to, but for the next point.
- **New mail that stays in a thread in `trash` starts its days again** (proposed), so that mail has them in full. [Not
  in `spam`](DATA-MODEL.md#trash-spam-and-new-mail).

### When a day starts

**A thread comes back at 7 am, not at midnight,** as it may notify your phone. The hour is an account setting,
`dayStartsAt`, and is 7 unless you change it (the owner, 2026-12-28). It is a whole hour, and a thread can be up to an
hour late.

- **It is one setting for every thread that comes back on a day,** whether you or a rule picked the day. So a rule gives
  only a date.
- **The time zone is the account's,** another setting. It isn't the device's or the sender's.
- **Core stores the day, and not a moment.** So if you change either setting, threads that are waiting follow it. Friday
  is then Friday morning where you are now.
- **A date in a message is used as written.** "Due 15 January" is the 15th in your time zone, wherever it was sent from.
- **Later, a time for one thread,** such as 5 pm today. It would be an optional `time` on
  [`moveThread`](RULES.md#days-and-delays), and a time picker in the client.

## Undecided

- **Places of your own,** such as "At the shops". Each would be one more label in the `place` set, added to "Answers"
  and "Notify".
  But a list of fixed places keeps the buttons the same everywhere, and deleting a place needs somewhere for its
  threads to go.
- **More that could go the same way:** `senderKind` and `about` could be [variables](TYPE-CONTRACT.md#variables)
  common to every type, as `suspect` and `automatic` are. Unchanged for now.
