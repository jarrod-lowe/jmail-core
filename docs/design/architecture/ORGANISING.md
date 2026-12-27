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

**What to do next isn't part of the thread's own data.** It is [a message](#next-steps), like a note.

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

## Next steps

**A next step is a private message that core saves, like a note** (the owner, 2026-12-27). So it has a place in the
thread, an author and a time, and is found by search. One in no thread yet starts its own, in `now`: a plain to-do.

One thing sets it apart, and [its type's manifest](TYPE-CONTRACT.md#types-that-only-save) says it, so core and clients
name no type: **`untilDone`. The client shows the message on its thread's card until it is marked done.**

- **The thread row holds `open`:** the ID of each message not yet done, newest first, and the type, first 200
  characters and author of the newest. So a list needs no extra read. The card shows the newest and how many more
  there are.
- **At most 20 open in a thread.** Another by hand is refused, and by a rule is skipped.
- **Done** is `POST /messages:modify` with `done`, which records who and when. The message stays in the thread, shown as
  done, and the next one takes its place on the card. Undoing is the opposite call.
- **Changing and deleting** are [the same as for a note](CLIENT-NEEDS.md#changing-and-deleting-a-note). A deleted one
  leaves the card, and restoring brings it back.
- **None of this moves the thread,** and moving the thread finishes nothing. So a thread that comes back still has its
  next step.
- **Setting one while moving a thread is two calls,** and either is fine without the other.

**Private messages never change a thread's date, preview or read state,** unless the thread holds nothing else. So
adding a note to an old thread doesn't bring it to the top of a list (proposed).

## Rules

A rule is **when**, **if** and **do**. Built-in rules and your own are the same thing, run by the same code and shown in the same
list.

| | Built-in rules | Your own |
| --- | --- | --- |
| **When** | A message is about to join a thread. One arrives or is saved. A label's day comes. A time in a label has passed | A message arrives |
| **If** | The above, and also where the thread is | [Details of the message](#what-a-rule-can-match) |
| **Do** | One of the [actions](#what-a-rule-can-do), or delete for good | One or more of the [actions](#what-a-rule-can-do) |

### The built-in rules

Every account has these. They can't be deleted.

| | When | If | Do | You can change |
| --- | --- | --- | --- | --- |
| 1 | A message is about to join a thread | [`suspect`](TYPE-CONTRACT.md#variables) is yes | Join nothing, and start a thread in `spam` | – |
| 2 | A message arrives | It starts a thread | Put it in `inbox` | – |
| 3 | A message arrives | The thread is in `listen`, `desk`, `think` or `day`, and [`automatic`](TYPE-CONTRACT.md#variables) isn't yes | Move to `now` | Which of these places |
| 4 | A message arrives | The thread is in `archive` or `trash` | Move to `inbox` | – |
| 5 | You save or send a message | It starts a thread, and you chose no place | Put it in `now` | – |
| 6 | Its day comes | The thread is in `day` | Move to `now` | – |
| 7 | 30 days have passed | The thread is in `trash` or `spam` | [Delete for good](DATA-MODEL.md#deleting-for-good) | The number of days, from 7 to 90 (proposed) |
| 8 | A message arrives, or you save or send one | Its type says it has [text worth summarising](TYPE-CONTRACT.md#1-registration), and the thread isn't in `spam` | Summarise the thread with AI | – |
| 9 | A message arrives | It is unread, and its thread is now in `inbox` or `now` | Send a [phone notification](CLIENT-NEEDS.md#phone-notifications) | For each device: nothing, people only, or everything |

Your own rules can overrule 2 to 4, 8 and 9 for the messages they match.

- **They are part of core's release,** like built-in labels. An account stores only the values it changed.
- **Rule 1 runs [before joining](#later-keeping-messages-together-or-apart)**, and the others after. If it matches, it
  alone decides where the message goes.
- **An automatic reply**, such as an out-of-office message, is stored and shown, and the day stands.
- **What you add to a thread yourself, email or note, moves nothing.**
- **"No answer yet" isn't stored.** A client sees it from the messages: you wrote last, private messages aside. So "wait
  for a reply" is just `day`, and every wait ends.
- **Days are in the account's `timeZone`,** an account setting. Once an hour `jobs` returns the threads whose day
  has begun there. Each due thread has a `BACK#<day>` row, removed in the same commit as any move.
- **A changed number of days** counts for what goes into the trash from then on, so nothing is suddenly due.

### What a rule can do

| Action | Values | If several of your rules match | By hand | Mail already here |
| --- | --- | --- | --- | --- |
| `addLabels` | Your labels, or `flagged` | All are added | A label you took off stays off | Yes |
| `moveTo` | [Any place](#when-your-rule-moves-a-thread) but `day` | The first decides | Where you put a thread stands | Yes, if still in `inbox` |
| `summary` | `ai`, `none`, or [text of your own](#summaries) | The first decides | – | Yes |
| `markRead` | `true` | Any is enough | Marking it unread stands | Yes |
| `notify` | `true` or `false` | The first decides | Reading it first means none is sent | No |
| `senderKind` | A [kind of sender](#who-sent-it-and-what-its-about) | The first decides | – | Yes |
| `addMessage` | A [type and your text](#adding-a-message) | Each adds its own, up to 3 | One you deleted or finished stays so | Yes, one a thread |

- **"First" is counted for each action on its own.** One rule can decide the place and a later one the summary.
- **What was decided is stored on the message,** with which rule decided. Background work follows that, and never runs the
  rules again. So changing or deleting a rule changes nothing that has already arrived.
- **`markRead` never hides something else unread.** A thread's read state [passes over](DATA-MODEL.md#read-state) a message
  that a rule marked read, so a friend's unread email in the same thread still shows.
- **`notify: true` also notifies about what a rule filed elsewhere,** and about a sender that "people only" leaves out. A
  device set to nothing stays silent, and nothing is ever sent for spam or for what is already read.
- **`senderKind` replaces the type's guess.** That is how a wrong guess is put right for everything from an address: the
  client makes the rule.

### Adding a message

**A rule can add a message of its own to the thread** (the owner, 2026-12-27), such as a next step, "Fix the
pipeline", when one fails.

- **Only types that core saves and that are private.** So a rule can never send anything. This is checked when the rule is
  saved and again when it runs.
- **It is quiet.** It isn't incoming or unread. It runs no rules, moves nothing and notifies nobody, and sits just
  after the message that caused it. If the rule also archives, it is archived too.
- **Marked as written by that rule,** on the message and on the card. Deleting the rule leaves it there.
- **Once for each message and rule, however often delivered.** Its ID comes from those two.
- **A chatty sender can't fill a thread.** A rule adds nothing while its last one in the thread is still open. For a
  type without `untilDone`, such as a note, it adds one to a thread, ever. The thread row remembers the last one from
  each rule, for up to 20 rules, and any more are skipped.
- **Nothing is added to a thread in `spam` or `trash`,** or one that is about to start there.
- **It is saved in the same commit as the message that caused it,** which [has room](DATA-MODEL.md#commits). So no
  client sees one without the other, and nothing can be lost between them.
- **Text** is plain, at most 500 characters, never translated. `{` and `}` are refused for now, as in a summary.
- **For mail already here,** it adds one to each thread, for the newest message that matches, and none where the rule
  has added one before. Undoing removes those you haven't changed or finished.

### Summaries

**A rule says how a message counts towards its thread's summary** (the owner, 2026-12-27).

| | The message's text | The thread shows |
| --- | --- | --- |
| `ai` | Goes to the model | One AI summary of the whole thread, as [designed](README.md#background-work) |
| `none` | **Never goes to the summary model,** even when a later message in the thread is summarised | An AI summary of the other messages. If there are none, no summary, and the client shows the preview |
| Your text | Goes to the model only if a later message leads to an AI summary, as it is part of the conversation. To keep it out as well, use `none` | Your text, for as long as the newest incoming message is one the rule matched |

- **Your text is yours:** plain, at most 200 characters, never translated, and not marked as written by AI. It is set in
  the same commit as the message, costs nothing and goes to no model. `{` and `}` are refused for now, to keep them for
  [variables](#later-more-parsers).
- **`none` is about summaries only.** The message is still [indexed for search](../SEARCH-DESIGN.md), which uses AI models of its
  own. Two of them see its text: one to index it, and one to put results in order, which runs outside Australia
  ([decision 6](README.md#decisions-for-the-owner)). No rule can change that (the owner, 2026-12-27), and a client
  mustn't describe `none` as keeping mail from AI.
- **A later message that doesn't match** gets a normal summary. So "Build failed again" doesn't hide a person's reply.
- **No model call is made if nothing it would read has changed,** so a message with `none` costs nothing.
- **`none` for mail already here** takes the old AI summary away at once. One is then made from what is left, if anything
  is. The client says first how many threads would be summarised, as that costs money.
- `ai` does nothing for a type that says it has no text worth summarising.
- **Your rules never match a private message, so none of this changes notes.** Whether they are summarised is for their
  type to say, in its manifest.
- Nothing may act on a summary, whoever wrote it, and no rule can read one.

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
  "do": { "addLabels": ["lb_7f2"], "moveTo": "archive", "summary": { "text": "A pipeline failed" } }
}
```

- **Every `match` must hold, and no `except`.** Any one of a condition's `values` is enough. Nothing nests.
- **Ways to match:** `is`, `contains`, `startsWith`, `endsWith`. Case is ignored.
- **In text** (`subject`, `text` and variables of kind `text`), punctuation and repeated spaces are ignored too, and
  words match from their start, so `tidewatch rel` finds "Tidewatch: release".
- **In addresses, and variables that are a choice, every character counts.** `build-bot@example.com` and
  `build.bot@example.com` are different senders.
- **No regular expressions**, as they are hard to read and a bad one can stall intake.
- **Fields every type has:** `type`, `from`, `to`, `subject`, `text`, `hasFile`, `automatic`.
- **Every other field is a [variable](#variables-and-parsers).** One from the message's type is named `<type>.<key>`. Core
  compares them without knowing what they mean.
- **Rules look at messages. Labels and moves are on the thread.**
- **A `from` condition fails if `senderVerified` is `no`,** [except to block a sender](#trash-and-spam), so a forged email doesn't pick up a trusted label, or get
  archived as though it came from a shop.
- Your rules never match private messages, and don't run for a message that a built-in rule puts in `spam`, or one
  that joins a thread there.
- At most 200 rules an account, 10 conditions a rule and 20 values a condition.

### Variables and parsers

**A parser takes a message and gives named values, called variables. A rule uses them** (the owner, 2026-12-27).

| Where a parser comes from | Runs | |
| --- | --- | --- |
| The message's type | In the type's own repo, before the message reaches core. [The results](TYPE-CONTRACT.md#variables) come with it | **Designed.** Always there, so no rule has to ask for it |
| A pattern of your own | In core | [Later](#later-more-parsers) |
| Core, or another repo | A spam score, say | [Later](#later-more-parsers) |

**What a variable may do:** decide whether a rule matches and, later, fill in text.

**What it may never be:** the thing an action acts on. A place, label, address, link, message type or kind of sender
is always one you chose when you made the rule. A stranger can write most variables, so they mustn't be able to steer
it further than "it matched".

A variable the message doesn't have matches nothing.

### When your rule moves a thread

**A rule may archive, or move to any other place** (the owner, 2026-12-27) but `day`, as a rule has no day to give.
[Trash and spam](#trash-and-spam) have limits of their own.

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
- **A client always shows that a rule did it, and which.** The thread is in `all` and in every search, and stays unread
  unless the rule also says `markRead`.
- No [phone notification](CLIENT-NEEDS.md#phone-notifications) is sent for a message that a rule files anywhere but
  `inbox` or `now`, unless a rule says `notify`.

#### Trash and spam

**Your rules may move to `trash` and `spam` too** (the owner, 2026-12-27). "Block this sender" is a button that makes a rule
moving their mail to `spam`. Mail there is deleted after 30 days, unseen, so these moves do less than the others:

- **They only decide where a new thread starts.** In a thread already here, the message just doesn't bring it back,
  wherever the thread is. Otherwise one matching message could send a whole conversation to be deleted.
- **They can't delete for good.** That is only for you, and rule 7.
- **A rule that moves to `spam` also matches a sender who failed the checks.** Forging a blocked address shouldn't get
  through. Every other rule still needs a sender who isn't shown to be false.
- **A thread they put in `spam` has the same [protections](DATA-MODEL.md#trash-spam-and-new-mail)** as any other: somebody
  else's message can't join it.
- **The client says, before such a rule is saved,** that what it matches will be deleted after so many days, and shows
  the matches. The rules list shows how many threads each has put there that aren't deleted yet.

### How rules run

- **Each event runs the rules once, and a rule can't set off another,** not even by adding a message. Every rule sees
  the thread as it was before the event. So two rules can't pass a thread back and forth.
- **Your rules are in an order you choose.** For most actions [the first that matches decides](#what-a-rule-can-do). Labels
  add up.
- **`ingest` runs them inside the commit,** so a message arrives labelled and in its place, and is indexed once. If
  the commit has to start again because something changed, so do the rules.
- **A repeated delivery runs nothing,** as its message is already there.
- **A rule that fails to run is logged, and never stops a message being stored.** If one of your rules fails, the built-in ones
  still run, so the message is seen. If the one that failed says `none` for the summary, the text is kept from the model, as
  though it had matched.
- Rules must not read summaries, as [nothing acts on those](README.md#background-work).

### Making one

The client starts from a message, shows the details it really has, and the user picks which matter and
how each must match. Nothing is picked for them.

`POST /rules:preview` takes an unsaved rule, and returns:

- **the threads it matches**, with what each action would have done, and any that an earlier rule would have decided, and
- **near misses:** messages that fail exactly one condition, and which. They show whether a rule is too
  narrow.

It reads one address's messages if the rule has a `from` that `is` something, and otherwise the newest.
It examines at most 2,000, and says how far back it got.

**Saving a rule affects new mail.** For mail already here you choose each action on its own, done as a job that can be
undone, since what it changed keeps the job's ID and what was there before:

- **Labels, summaries, read state and kind of sender** change for every message that matches.
- **[A message is added](#adding-a-message)** once to each thread.
- **Threads move** with more care. Only those still in `inbox` in which **every** incoming message matches. Each is checked again in the
  commit that moves it. Undoing puts back only the threads still where the job left them.

## What isn't a rule

A rule decides **when** something happens. Core decides **how** it is done safely, and no rule can turn these off:

- **Exactly one place,** and [`seen`](#moving-a-thread-that-has-just-changed) on every move by hand.
- **Deleting for good:** checking that the thread is still in the trash, [the order things are
  erased in](DATA-MODEL.md#deleting-for-good), and holding off [after a restore](DATA-MODEL.md#backup-restore-and-export).
- **What may join a thread in `spam`,** which is settled [before the rules that ask about the
  thread](DATA-MODEL.md#trash-spam-and-new-mail).
- **By hand wins,** and private messages never match your rules.

These may look like rules, and aren't, as each is a fact with one right answer:

- which account a message is for, and whether it is a copy of one already here
- whether the sender is who they say, which the type finds out
- who can see a private message
- `unread`, `sent`, `drafts` and `all`, which are worked out
- **when to ask "Still want this?"** A stored rule would need a timer and a commit for each thread. The client works it
  out from the entry's `at` and `keptAt`, and how long to wait is [its own setting](PROTOCOL.md#settings-for-each-app)

## Later: keeping messages together or apart

Which thread a message joins could follow rules too, such as "keep every email about this order together", or "give each
of these its own thread". It fits, but only as a **stage of its own before the other rules**, as they ask which thread
the message is in.

1. **Before joining.** Built-in rule 1 runs here already. These rules see only the message's details. They could do
   two things: **add one key,** made from the rule, the sender's address and one variable; or **drop the keys** the
   message would join by. It still registers its own key, so replies to it find it.
2. **Core [joins](TYPE-CONTRACT.md#how-core-finds-the-thread) as always,** trying an added key last. Every protection
   holds: what rule 1 catches joins nothing, a thread in spam takes only its own sender, and a reply sent from here stays
   where it belongs.
3. **Then the other rules run.**

- A rule that adds a key works only if `senderVerified` is `yes`, so a stranger can't get into the thread.
- An added key counts among the 12 a message may have.
- **It comes last, because a mistake is hard to undo:** it needs [splitting and merging
  threads](DATA-MODEL.md#moving-merging-and-splitting), which come later themselves.

## Later: more parsers

A rule could **match, parse, then do** (the owner's idea, 2026-12-27). It would name the
[parsers](#variables-and-parsers) it needs, then use their variables to match, or in text: a summary or added message
of "Build of {project}: {result}".

- **A pattern of your own** is made from an example message by marking the parts that change: "Run failed: {workflow} on
  {branch}". Core runs it, with no regular expressions and a limit on the work it does.
- **Core's own, or another repo's,** would be registered as a type is, with a manifest listing its variables. **No
  parser is ever code that a user uploads.** One that calls AI or another service sees mail and costs money, so the
  owner decides on each.
- **Text that is filled in is partly a stranger's.** It stays plain, is cut to the usual length, and a client makes no
  links from it and shows which parts came from the message. Otherwise "Pay at example.com" could look like your own
  next step.
- **If a value is missing, the action that needs it is skipped,** as though the rule didn't have it. The preview shows
  which messages that happens to.
- **Today's rules leave room for it:** an optional `parse` can go beside `match` and `do`, and no saved text has braces in
  it, so none would change its meaning.

**Slow or failed.** Parsers run once, before the commit, with a time limit (2 seconds in all, proposed). If one gives
nothing in time, **rules that need it count as not matching,** and the message is stored and shown as usual. The
exception is [a rule that says `none`](#how-rules-run), which still keeps the text from the model.

### Spam, as the example

1. A spam parser gives `spam.score`, from 0 to 100.
2. A built-in rule, beside rule 1 and like it: when a message is about to join a thread, if `spam.score` is at least
   90, join nothing and start a thread in `spam`. You can change the level.
3. **It has to be before joining,** or spam could join a real thread and then either hide it or be hidden in it. So the
   score must be there by then, and a slow parser misses its chance.
4. **A score that comes late is an event of its own,** with its own rule. That moves the thread to `spam` only if the
   message started it, nothing else has joined, and you haven't read it, moved it or added anything. Otherwise the
   client only shows a warning.

This needs two small additions: a `number` kind of variable, and `atLeast` as a way to match.

## Undecided

- **Places of your own,** such as "At the shops". Each would be one more label in the `place` set, added to rule 3. But a
  list of fixed places keeps the buttons the same everywhere, and deleting a place needs somewhere for its threads to go.
- **More that could go the same way:** `senderKind` and `about` could be [variables](TYPE-CONTRACT.md#variables)
  common to every type, as `suspect` and `automatic` are. Unchanged for now.
