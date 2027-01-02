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
| `needsTimer` | By hand, it can only be put on with a [timer](RULES.md#timers) | A day |
| `indexed` | It is [in the search index](#labels-are-in-the-search-index) | Yes for your own labels |
| `putOnBy` | Who may put it on: you, your rules, or only core | Only core for Sent |
| `name` | Yours, and never translated. A built-in label has none, and its [words](PROTOCOL.md#languages) come from core | – |
| `icon`, `tab`, `order` | A suggestion for showing it, which a client may ignore. Core never reads these | Desk is under Waiting |

**The label holds no behaviour.** What happens to a thread because of its labels is in [the rules](RULES.md).

**Each label on a thread is an entry,** which says:

- **`by`**: `you`, `core`, or which rule. One put on by a job carries the job's ID too.
- **`at`**: when.
- **`from`**, for a place: the one before it.

A client can then always answer "why is this here?" and "since when?".

- **A label has an ID, and its name is separate,** so renaming changes one row. The ID of one of your own is `lb_` and 26
  random characters. That of one that [comes with the starting rules](RULES.md#labels-that-come-with-the-starting-rules) is the same in
  every account (6.21).
- **A name is plain text of 1 to 60 characters,** with no control characters. Core takes off the space around it, makes each
  run of white space in it one space, and stores it in Unicode's form NFC. Names are unique among the labels that aren't
  deleted, ignoring case as Unicode's case folding does. So `STRASSE` is taken if there is a `Straße`.
- **An account has at most 200 labels of its own,** and the deleted ones count until the clean-up job (6.5) removes them.
- **They have no colours for now** (the owner, 2026-12-31).
- **By hand always wins.** Taking off a label is remembered on the thread, whoever had put it on, and no rule puts it back.
  So undoing one that you just added counts too (the owner, 2026-12-31). Putting it on by hand clears that, and no rule takes
  off one you put on.
- **Built-in labels are part of core's release,** in one data file. They aren't stored for each account, so adding one needs
  no change to stored data. They can't be deleted or renamed.
- **`flagged` is a built-in label** that you or a rule can put on, and doesn't count towards the 9.
- **`sent`, `drafts`, `unseen` and `all`** are built-in labels only core puts on, worked out from the messages and
  the place. `all` is everything but trash and spam, and `unseen` leaves those out too (the owner, 2026-12-31).
- A rule can't add a tenth label. It is skipped, and logged. One that the rules take off for the same message still counts, so
  that the message [fits in its commit](DATA-MODEL.md#commits). The next message finds the room.
- Deleting a label takes it off every thread and [contact](#contacts), as a [job](DATA-MODEL.md#deleting-for-good), and
  stops the rules that use it. It never deletes mail, and [can be undone](CLIENT-NEEDS.md#undoing-a-deleted-label) for a day.
  **Until 6.5 there is no such job** (the owner, 2026-12-31): a deleted label is hidden at once, stays on its threads and contacts,
  where it still takes one of the 9, and can always be restored.

**So far** (5.5), a client can list, make, rename, delete and restore labels of your own, and put them and `flagged`
on threads and take them off, [up to 100 threads in a call](PROTOCOL.md#calls). **In trash and spam a thread keeps its
labels, but is only in the list of that place,** as with `all` (the owner, 2026-12-31). It is back in the others when
it leaves. A new message in a thread leaves its labels as they are.

**Rules can put labels on and take them off** (6.14), but none of core's own does.

### Labels are in the search index

**Not yet: this is 6.29, which is done with 6.5** (the owner, 2027-01-02). Since 6.8, core looks up which messages have a label and
names them in the search, [as for places](../SEARCH-DESIGN.md#by-place-label-unseen-and-flagged), which finds all of up to 500.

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
- **Places, `flagged` and `unseen` aren't `indexed`,** as they change all the time. A search with one of those is still
  checked afterwards. So is leaving out trash and spam.

## Places

| Place | Name or tab core suggests | Holds |
| --- | --- | --- |
| `inbox` | Sweep | New, and not looked at yet |
| `now` | Now | Kept, to deal with |
| `listen`, `desk`, `think` | Waiting | Needs headphones, a desk, or some thought |
| `day` | Waiting | Comes back on a day, or sooner if something arrives |
| `archive` | – | Done with, and kept |
| `trash`, `spam` | – | Deleted after 30 days, by [rules you can change](RULES.md#after-a-thread-moves) |

**Core's code names only `inbox`, `trash` and `spam`:** the place to fall back on, and the two with
[protections of their own](RULES.md#what-core-makes-sure-of). The rest are only in the data files of labels and rules.

**Moving a thread is putting on another place.** Core takes the old one off in the same commit. Taking a place off without
giving another is refused, and so is giving two.

The entry for a thread's place replaces what were separate fields, and all of it goes when the thread next moves. **So
does its timer, unless one is set with the move.** [Why, and in full](RULES.md#moving-a-thread-cancels-its-timer).

| A client wants | From the place's entry |
| --- | --- |
| How long it has been there | `at` |
| [Its timer](RULES.md#timers), and what the rules are to know then | `timer` on the thread, with `at`, `by` and `values` |
| Why it came back | `by`, `at` and `from` |
| When you last said that you still want it | `keptAt`, the same on every device |
| When it was [left for later](CLIENT-NEEDS.md#left-for-later) | `leftAt` |

The last two are the user's answers, so nothing else can give them.

**So far** (5.2), a person can move a thread to any place, and since 6.12 to `day` too, in a call that also sets its timer. That
is a field of the thread and not of the entry, as a thread in any place can have one (the owner, 2027-01-01).
An entry has `by`, `at` and `from`, and each thread that core gives a client has them, in `labels`. To undo a move, a
client moves the thread to `from`, with the timer that it had. The data file is `internal/kernel/labels/labels.json`. It has only the labels that
something uses yet, and of each only `set`, `needsTimer`, `icon`, `tab`, `byHand` if a person can put it on
(`flagged`), and `counted` if startup [counts its threads](CLIENT-NEEDS.md#totals-for-each-place).

**Startup gives the places once,** as they are the same for every account: `id`, `icon`, `tab` if it has one, `order`, and
`canMoveTo`, whether to offer people to move threads there. It is true for all so far, `day` too since 6.25. A move to that one needs a timer. `order` is the place's position in the data file. The
suggested names are in [the words](PROTOCOL.md#languages): Sweep, Now, Listen, Desk, Think, Day, Archive, Trash and Spam, and
Waiting for the one tab (the owner, 2026-12-31). `inbox` was named Inbox at first, for a few hours:

```json
{ "places": [{ "id": "desk", "icon": "desk", "tab": "waiting", "order": 4, "canMoveTo": true }] }
```

**Moving a thread is one call,** done when it is answered, and other devices get it by sync. There is no second step
to confirm it. The [`thread.moved` rules](RULES.md#after-a-thread-moves) have run by then.

### Moving a thread that has just changed

A reply can arrive while a thread is being archived on a phone that hasn't heard of it, above all one that is
offline. The user would never see it. So **each thread in a `threads:modify` call that moves it or marks it seen
carries `arrived`**, as the client had it (the owner, 2026-12-31). Core numbers the messages that come in to a thread, 1, 2, 3 and
so on, and every thread that it gives has the last number. What has a higher one, the client missed.

**This replaces an older `seen`,** which was the `lastAt` of the thread as the client had it. That missed a message of the same
millisecond, and one that core got late, whose time is earlier than what the client had.

- **If newer incoming messages have arrived, the result is as though they came just after the move.** Archiving then
  leaves the thread in `inbox`, and moving it to `desk` leaves it in `now`. Core takes the missed messages in order,
  and for each runs [your rules](RULES.md#order-and-stop) again for its place and timer alone, with the
  thread where you moved it. What they said on arrival doesn't count, as the thread was somewhere else then. No plugin
  is called again, as [what it gave is kept](MODULES.md#keeping-results).
- **So a rule that archives such mail can undo your move,** unless it [looks at the thread's place
  first](RULES.md#when-your-rule-moves-a-thread).
- **So an automatic reply** leaves a thread you moved to `desk` there, and brings one you archived back to `inbox`,
  just as if it had come later.
- **A [timer](RULES.md#timers) that a rule sets for a missed message** counts too, from when that message arrived (6.20):
  that is what `trigger.now` is then. If its time has passed, it comes within the hour. It replaces one that you set with the
  move, as it would if the message had come just after.
- **[`thread.moved`](RULES.md#after-a-thread-moves) runs once,** after all of that.
- **Marking seen marks only what the client had,** so the newer message and the thread stay unseen. Every message that the
  client had is marked (the owner, 2026-12-31, in 5.6). Before, only the last of those to arrive was.
- Moving to `spam` or `trash`, or deleting for good, is refused with `conflict` instead. So is any move with more than 100
  missed messages (the owner, 2026-12-31).
- **Undo works the same way,** as it is an ordinary change carrying `arrived`. It puts back the place and the timer
  together. A rule can have marked the thread seen as it moved, such as ["Archived is seen"](RULES.md#after-a-thread-moves). So an
  undo sends `seen` as false too, if the thread was unseen.
- Other labels don't need it.
- After a `conflict` the result has the thread as it is now, and the other threads in the call still move (the owner,
  2026-12-31).
- **Built** (5.4), with `thread.moved` since 6.26, and timers by rule since 6.20. If a rule moves the thread on, its place says that
  rule in `by`, and the place that was asked for in `from`.
- The reply gives each thread's real new state, which may not be the one asked for.

## Who sent it, and what it's about

A client may want to treat a friend, a shop and a build server differently, or put together several notifications
about the same thing. Core keeps two things about each message to make that possible. Its type can give both in [the
envelope](TYPE-CONTRACT.md#the-envelope), and a rule can set them with [`setMessage`](RULES.md#setting-a-field-of-the-message):

- **`senderKind`**: `person`, `organisation`, `bulk`, `notification` or `unknown`. It is a guess, so core never uses
  it to decide where a thread goes. A rule may, as [`message.senderKind`](MODULES.md#built-in-modules). `unknown` may well
  be a person, and is what clients and rules get if nothing says.
- **`about`**, for a notification: a `key` for the thing, its name, how it stands (`good`, `bad`, `waiting` or
  `none`, with the sender's own words for it), and one link.

**Only a module for a service knows that service's messages** (the owner, 2026-12-31), such as [`github`](MODULES.md#github). A
rule finds the emails that are from GitHub, runs that module, and sets what it gave. So no type, and nothing else in core,
knows about GitHub. That a type such as [email](EMAIL.md#what-email-supplies) has a table of services is **superseded**.

**The thread row holds both, from its newest incoming message.** The newest is by its time, as for the preview, so it
doesn't matter which was stored first. If that one is about nothing, so is the thread, even if an older one was about
something. Your own messages change nothing. Threads with the same `about.key` stay separate threads.

**Clients get both, on a message and on a thread** (5.8), and a rule can set both. For email from GitHub, the starting rule
["GitHub"](RULES.md#the-starting-rules) does.

**A stranger can write all of this.** Core takes only an `https` link, and fetches nothing from it. It can't make a
client show which site the link goes to. The status is what the email said when it was sent, and may be out of date.

## Messages to be done

**What to do next isn't part of the thread's own data. It is a message** (the owner, 2026-12-27), such as a next step:
a private message that core saves, like a note. So it has a place in the thread, an author and a time, and is found by
search. One in no thread yet starts its own, which [a rule moves to `now`](RULES.md#after-you-save-or-send): a plain
to-do.

**Nothing in core is special to next steps** (the owner, 2026-12-28). They are one type, from the note repo, and any
private type that saves can say the same in [its manifest](TYPE-CONTRACT.md#types-that-only-save): **`untilDone`. Such
a message is on its thread's row until it is marked done.**

**A message is open if its type has `untilDone` and it isn't done yet.** That is what "open" means everywhere here.

- **The thread row holds `open`:** the ID of each open message, newest first, and the type, first 200
  characters and author of the newest. So a list needs no extra read.
- **At most 20 open in a thread.** Another by hand is refused if the thread it asks for is full, and by a rule is
  skipped. If the thread fills up before [its rules run](RULES.md#after-you-save-or-send), it can't join.
- **Done** is `POST /messages:modify` with `done`. The message's row then holds `done`, with `by`, which is `you` or
  the ID of the [rule that finished it](RULES.md#finishing-messages), and `at`, when. The message stays in the thread,
  and the next open one takes its place on the row. Undoing is the opposite call.
- **Changing** is [the same as for a note](CLIENT-NEEDS.md#changing-and-deleting-a-note). A single one can't be deleted (the owner,
  2027-01-02), so one that isn't wanted is marked done. That a deleted one leaves `open`, until it is restored, is
  **superseded**.
- **None of this moves the thread,** and moving the thread finishes nothing. So a thread that comes back still has its
  open messages.
- **Adding one while moving a thread is two calls,** and either is fine without the other.

**Private messages that you write never change a thread's date, subject, preview or read state,** unless the thread holds
nothing else (the owner, 2027-01-02). So adding a note to an old thread doesn't bring it to the top of a list. When another
message joins a thread of only notes, the list shows that one, even if it is older. A private message that came in, such as an
article from a feed, counts like any other.

## Contacts

**A contact is somebody, or something, that you added by hand** (the owner, 2027-01-02): a friend, or a shop. So the name is
`contacts` and not `people`, as a shop isn't a person. Everybody who ever mailed you is [another list](../CONCEPT.md), made
automatically, with rows of its own (6.9). Its name is still to be chosen, and `people` doesn't fit that either.

**A group of contacts is just a label on a contact** (the owner, 2026-12-28). Rules go by it, and not by growing lists of
addresses. A second kind of group would need its own names, renaming, deleting and undoing, and labels have all of
that. So "Orders" on a shop and "Shopping" on a thread are two labels from one list, and may be the same one.

**So far** (6.21), there are [calls](PROTOCOL.md#calls) to list, add, change and delete contacts, and to find the one that an
address belongs to, and rules can go by them with the [module `contacts`](MODULES.md#contacts). The
code is [`contacts`](../../../internal/kernel/contacts/contacts.go).

What core knows about a contact:

| | |
| --- | --- |
| `id` | `ct_` and 26 random characters. It never changes |
| `name` | May be left out. Plain text of 1 to 100 characters, tidied as [a label's](#labels) is. Two contacts can have the same |
| `addresses` | 1 to 10, each a `kind` and a `value`. The only kind so far is `email` |
| `labels` | Up to 9 of your own, as on a thread. Never a place or another built-in one, such as `unseen` or `flagged`, as those are about mail |

- **An account can have 1,000 contacts, with 2,500 addresses between them,** so that the list is always one reply. AWS lets a
  function send 6 MB, and 10 addresses for each could take more, if all were as long and as odd as an address can be.
- **Deleting a contact is for good,** and the reply has all of it, as for a rule.
- **Nothing that you change touches mail that is here already.**

### A contact's addresses

**An address can be a whole domain,** such as `@shop.example`, as shops write from many.

- **The closest match wins, alone** (the owner, 2027-01-02): the whole address, then its domain `@mail.shop.example`, then each
  domain above, `@shop.example` and `@example`. The labels of matches that are farther away aren't added. So one address of a shop
  can be left without its label. `@shop.example` never matches `evil-shop.example`.
- **In a name of very many parts, only the 10 shortest domains above its own are looked for,** as each is a read. So
  `@shop.example` matches however deep the name is.
- **An address belongs to at most one contact** (the owner, 2027-01-02). If another has it, the change is a 409 that names the
  address and gives the ID of that contact. An address and its domain can belong to two.
- **Core refuses only what isn't correctly written** (the owner, 2027-01-02). `@gmail.com`, `@co.nz` and `@xyz` are all fine: what
  a match is worth is up to the rules. A client can warn.
- **Core stores an address as its type writes it,** so for email in small letters, with the domain in its ASCII form. Core has a
  copy of the code for that, which has to agree with `jmail-email`'s. One longer than 254 bytes isn't correctly written, by the
  standard for email.
- **A contact can have several domains,** and its ID is the same for all. So a shop that writes from two has one set
  of order numbers.

### Labels on contacts

- **A label on a contact puts nothing on their threads.** [A rule](RULES.md) does that: `if contacts.labels contains
  lb_orders`.
- **A new shop is then one change, in your contacts,** and no rule changes.
- **You choose who has a label, and a rule trusts all of them alike.** Labels on contacts are put on only by hand.
- **Renaming a label changes nothing else,** as contacts and rules hold its ID.
- **A deleted label stays on its contacts, as it does on threads.** It still takes one of the 9, and replies still give its ID,
  which the client leaves out of what it shows. Rules that use it stop. So [restoring it](CLIENT-NEEDS.md#undoing-a-deleted-label)
  brings all of that back. It can't be put on, but a client that sends a contact's whole list of labels can leave it there, and should.
  Once there is [the job that removes deleted labels](#labels), that takes it off contacts too.
- **A new account starts with one label, "Blocked"** (the owner, 2026-12-29, built in 6.21). It is an ordinary one, which the
  starting rule ["Blocked senders"](RULES.md#trash-and-spam) looks for, and [comes with that
  rule](RULES.md#labels-that-come-with-the-starting-rules). So blocking somebody, or a whole domain, needs
  no call of its own. **Somebody you unblock stays a contact until you remove them,** so their mail skips the [spam
  check](RULES.md#spam-check).

**Superseded** (the owner, 2027-01-02):

- That a person is a contact too when you have put a label on them or written to them, or taken their mail out of spam, and
  that a contact is a kind of person, with the rows and calls of people.
- That `@` and a public suffix, a shared host or a big mail provider is refused, and that a domain never covers what is under one of
  those.
- That a contact's domains come from the type, and `contract` has the list of shared ones for it. That list is still what
  [`message.domains`](MODULES.md#the-senders-domains) goes by.

## Rules

They have [a page of their own](RULES.md), and so has [what they know](MODULES.md).

## Days, answers and automatic replies

- **An automatic reply**, such as an out-of-office message, is stored like any message, and the day stands.
- **What you add to a thread yourself, email or note, moves nothing,** unless the thread is in `trash`, or you send
  mail in one that is in `spam`. [Rules](RULES.md#the-starting-rules) do both (proposed).
- **"No answer yet" isn't stored.** A client can work it out from the messages: you wrote last, private messages
  aside. So "wait for a reply" is just `day`, and every wait ends.
- **A thread comes back from `day` by a rule,** "Its time", [when its timer comes](RULES.md#when-its-time-comes).
  Archiving after an hour, and emptying trash and spam, work the same way.

### When a day starts

**A thread comes back at 7 am, not at midnight,** as it may notify your phone. The hour is an account setting,
`dayStartsAt`, and is 7 unless you change it (the owner, 2026-12-28). It is a whole hour, and a thread can be up to an
hour late. **At first there are no settings** (the owner, 2027-01-01): it is 7 am in Auckland for every account (6.25). They come
when they are needed.

- **A rule gets both from [the module `account`](MODULES.md#account),** and gives them to [`times`](MODULES.md#times), which works
  out the moment. A client gets them from startup, as `timeZone` and `dayStartsAt` (the owner, 2027-01-02, in 6.20).
- **So it is for whoever sets a timer to use them,** and a rule can use any other hour. That it is one setting for every timer that is
  a date is **superseded**.
- **The time zone is the account's,** another setting. It isn't the device's or the sender's.
- **Core stores every timer as a moment** (the owner, 2027-01-02). That it stores a day is **superseded**, and so threads that are
  waiting don't follow a change of either setting: they come back at the time that was worked out when they were put off.
- **A date in a message is to be used as written.** "Due 15 January" is the 15th in your time zone, wherever it was sent from.

## Undecided

- **Places of your own,** such as "At the shops". Each would be one more label in the `place` set, added to "Answers"
  and "Notify".
  But deleting a place needs somewhere for its threads to go.
- **More that could go the same way:** `senderKind` and `about` could be [variables](TYPE-CONTRACT.md#variables)
  common to every type, as `suspect` and `automatic` are. Unchanged for now.
