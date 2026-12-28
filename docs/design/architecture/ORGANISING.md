# Labels, places and rules

How a thread is kept track of. This came from trying the [`jmail-web`](https://github.com/jarrod-lowe/jmail-web)
mock-up on real people (2026-12-27).

**Core has two ideas here: labels and rules.** A label says something about a thread. A rule is a short list of steps
that runs **when** something happens, such as a message arriving. A place, such as Desk or Archive, is a label that a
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

- **If newer incoming messages have arrived, the result is as though they came just after the move.** Archiving then
  leaves the thread in `inbox`, and moving it to `desk` leaves it in `now`. Core takes the unseen messages in order,
  and for each:
  1. If one of your rules chose a place for it when it arrived, that choice stands, and [is applied to the thread as
     it now is](#when-your-rule-moves-a-thread). Your rules aren't run again. So one that your rule archived doesn't
     undo your move.
  2. If none did, core runs the [last group of built-in rules](#the-built-in-rules) again for its place alone, with
     the thread where you moved it. What that group said on arrival doesn't count, as the thread was somewhere else
     then.
- **So an automatic reply** leaves a thread you moved to `desk` there, and brings one you archived back to `inbox`,
  just as if it had come later.
- **A [day or delay](#days-and-delays) that a rule set for an unseen message** still counts, from when that message
  arrived. If its time has passed, a day is no choice, and a delayed move happens at the next hourly job.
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

**A rule is a list of steps, read from top to bottom** (the owner, 2026-12-27). Built-in rules and your own are written
the same way, run by the same code and shown in the same list.

This part is how rules are built. [The rules we ship](#the-rules-we-ship) are written in it, and come after. The
details of both are proposed. [A worked example](RULES-EXAMPLE.md) puts a realistic set of rules through it.

### Steps

There are three kinds:

| Step | Does |
| --- | --- |
| `run` | Reads something, and gives [named values](#variables-and-parsers) to the steps below it in this rule. **If it finds nothing, the rule ends** |
| `if` | Checks one or more [conditions](#what-a-rule-can-match) on those values. **If any fails, the rule ends** |
| An action | One [thing to do](#what-a-rule-can-do), such as `moveTo` or [`stop`](#stop) |

When a rule ends, the next one starts. For example:

> `run` message; `run` email; `if` `email.reason` is "ci_activity"; `moveTo` archive

- **No else, no loops, and no rule calls another.** Rules share nothing but the message and its thread.
- **Actions above an `if` that fails still count.** So "label it, and if it also failed, add a next step" is one rule.
- **The client's form can stay "if this, do that".** It adds the `run` steps itself, and needn't show them.
- **At most 20 steps in a rule,** with 10 conditions in all and 3 parsers that haven't run already. Reading what is
  there is free. An account has at most 200 rules.
- **Refused when saving:** a rule of yours with an action before its first `if`, anything after a `stop`, two of an
  action where [only the first counts](#what-a-rule-can-do), and a value with no `run` for it above, in the same rule.
  So moving or deleting one rule never breaks another. A `thread` value is refused anywhere but `joinThread`, and a
  `date` anywhere but [`moveTo` day](#days-and-delays).

### Variables and parsers

**`run` is the only way to get a value, and its name goes in front of each one** (the owner, 2026-12-27). After
`run` email there is `email.reason`. No name works without its `run`, in built-in rules or yours.

What `run` names is a **reader**. There are two sorts:

- **A parser reads only the message.** So its answer never changes, and is [kept on the
  message](#what-a-parser-found-is-kept).
- **A lookup reads what is around the message,** such as its thread. It is done afresh each time, inside the commit,
  and never kept.

| `run` | Sort | Gives | Finds nothing when |
| --- | --- | --- | --- |
| `message` | Parser | What every message has: `type`, `from`, `to`, `subject`, `text`, `hasFile`, `senderVerified`, [`suspect`, `automatic`](TYPE-CONTRACT.md#variables), and `canSummarise`, which [its type says](TYPE-CONTRACT.md#1-registration) | Never |
| A type, such as `email` | Parser | [What that type lists](TYPE-CONTRACT.md#variables), such as `email.list` and `email.reason` | The message is of another type |
| `findThread` | Lookup | `findThread.thread`, where [the message's keys](TYPE-CONTRACT.md#how-core-finds-the-thread) lead, or [empty](#joining-a-thread) if nowhere, and `findThread.youWrote`, if that thread holds a message you sent | Never |
| `thread` | Lookup | The message's thread as decided so far: `isNew`, `place`, `isDue`, if the time it was given in that place has come, and `next`, where a rule said it goes then | Never |
| `sender` | Lookup | [`sender.known`](#spam-as-the-example): the sender is verified, and somebody you have written to | Never |
| [Later](#later-more-parsers) | Parser | A pattern of your own, or one such as `spam` | It doesn't fit, or fails |

- **Your rules may use only parsers** (proposed). So a preview, or a run over old mail, gives the same answer as when
  the message arrived. Core's lookups are for built-in rules. A parser's `thread` is the one value in yours that
  is looked up, and as only `joinThread` can use it, it never changes whether a rule matches.
- **`thread` shows what earlier rules decided,** as "Notify" needs to know where the thread will be. That can't pass a
  thread around, as [only the first to choose](#lists-and-order) counts.
- **Names are unique.** Types, parsers and core's own share one list, and registering a name already taken is refused.
  A pattern of yours starts with `my-`, which nothing else may, so a type installed later can't take its name.
- **A value the message doesn't have matches nothing,** so `not` holds for it.

**Values have kinds:** `text`, `choice`, `address`, `yesNo`, `number`, `date` and `thread`. A `date` is a day with no
time. Only core makes a `thread`, though it may [use a parser's value to look one up](#keeping-messages-together).

**What an action acts on is either chosen by you, or a reference core made.** `findThread.thread` is one. It is never
text or any other value from the message, as a stranger can write most of those. They may make a rule match and,
later, fill in text.

**There is one exception, for a date:** it may say *when* a thread [comes back](#days-and-delays), within a limit the
rule sets. It never says what happens or where.

### Lists and order

**Each kind of event has its own list,** run once from the top. In each, yours sit between built-in rules that go
**first** and ones that go **last**.

- **The first to choose wins,** for each action on its own: the thread, the place, the summary. So your rules overrule
  the last group with nothing special to make it so.
- **Actions are gathered as the list runs, and carried out together at the end,** in one commit. So a rule can say
  where a thread goes before any rule has said which thread it is. The order is: join, finish next steps, add messages,
  then labels, place and delay.
- **You choose the order of yours, and can't put them in the first group.** Spam must be stopped before any rule can
  join it to a real thread.
- **An account stores only its own rules and their order,** and the values it changed in built-in ones. So a release
  can add a built-in rule to either group, and no account's order needs changing. That is why built-in rules have
  names and not numbers.

### Stop

**`stop` in a built-in rule ends the list. In one of yours it skips the rest of yours,** and the last group still runs.
Otherwise a rule that only labels and stops would leave a reply unseen in the archive. To keep a message from being
moved, summarised or notified about, say so with an action.

### Whatever the rules say

Core makes sure of these, so no step is needed for them, and no broken or missing rule can undo them:

- The message is stored.
- **A message that no rule joined to a thread starts a new one,** and a new thread that no rule placed is in `inbox`.
- [What may join a thread](#joining-a-thread), whichever rule asks.
- In a thread that is in `spam`, only the `summary` of your rules counts. Nothing they say moves it, labels it, adds
  to it or notifies you.
- What you did by hand [stands](#what-a-rule-can-do).

### What a rule can do

| Action | Values | If several rules reach one | By hand | Mail already here |
| --- | --- | --- | --- | --- |
| [`joinThread`](#joining-a-thread) | [A thread](#joining-a-thread) | The first that can be done decides | – | No |
| `addLabels` | Your labels, or `flagged` | All are added | A label you took off stays off | Yes |
| `moveTo` | [Any place](#when-your-rule-moves-a-thread). `day` needs [a day](#days-and-delays), and `archive` may have [`wholeThread`](#the-whole-thread) | The first decides | Where you put a thread stands | Yes, if still in `inbox` |
| [`moveLater`](#days-and-delays) | `archive` or `trash`, after so many hours | The first decides | Moving, keeping or writing in the thread cancels it | No |
| `summary` | `ai`, `none`, or [text of your own](#summaries) | The first decides | – | Yes |
| `markRead` | `true` | Any is enough | Marking it unread stands | Yes |
| `notify` | `true` or `false` | The first decides | Reading it first means none is sent | No |
| `senderKind` | A [kind of sender](#who-sent-it-and-what-its-about) | The first decides | – | Yes |
| `addMessage` | A [type and your text](#adding-a-message) | Each adds its own, up to 3 | One you deleted or finished stays so | Yes, one a thread |
| [`finish`](#finishing-next-steps) | This rule, or others you name | All are finished | One you wrote, changed or reopened stays open | No |
| [`stop`](#stop) | – | – | – | – |

Built-in rules have one more, [`deleteForGood`](DATA-MODEL.md#deleting-for-good).

- **"First" is from the top of the list, for each action on its own.** One rule can decide the place and a later one the
  summary. It is decided even if [the thread then stays where it is](#when-your-rule-moves-a-thread).
- **`moveTo` puts on a label too.** It has its own name because the thread's old place comes off.
- **What was decided is stored on the message,** with which rule decided. Background work follows that, and doesn't
  run your rules again. So changing or deleting a rule changes nothing that has already arrived, unless you apply it
  to old mail or [take a thread out of `spam`](#summaries). What the built-in rules said about place is kept apart
  from what yours did, as a [move that crosses a message](#moving-a-thread-that-has-just-changed) works that part out
  again.
- **`markRead` never hides something else unread.** A thread's read state [passes over](DATA-MODEL.md#read-state) a message
  that a rule marked read, so a friend's unread email in the same thread still shows.
- **`notify: true` also notifies about what a rule filed elsewhere,** and about a sender that "people only" leaves out. A
  device set to nothing stays silent, and nothing is ever sent for spam or for what is already read.
- **`senderKind` replaces the type's guess.** That is how a wrong guess is put right for everything from an address: the
  client makes the rule.

### Joining a thread

**`joinThread` puts the message in a thread.** Its value is one of:

| Value | For |
| --- | --- |
| `findThread.thread` | The built-in rules. It is how a reply finds its conversation |
| A parser's thread, such as `order.thread` | [Everything about one order](#keeping-messages-together) in one thread |
| **A thread you picked** when making the rule (the owner, 2026-12-27) | Every nightly backup report in one thread |
| `new` | Each of these in a thread of its own |

**An empty value starts a new thread** (the owner, 2026-12-28), just as `new` does. Empty means core looked and there
isn't one yet. That is a choice like any other. Two things are not the same as empty:

- **There is nothing to look up,** as when a parser found no order number. The action is skipped, as for any missing
  value.
- **There is a thread, and it can't be joined.** See below.

The first `joinThread` that can be done wins. **One that can't isn't a choice,** so the next rule gets its turn:

- **The thread you picked is being deleted, or gone.** One that core looked up is empty instead, as [its key no longer
  counts](TYPE-CONTRACT.md#how-core-finds-the-thread). If it was merged, the message goes to the one it was merged into.
- **The thread is in `spam`,** unless [everything in it is from this same verified
  sender](DATA-MODEL.md#trash-spam-and-new-mail).
- **For a thread you picked or a parser's, `message.senderVerified` isn't `yes`.** Otherwise a stranger could forge
  their way in. Such a rule must also check who sent it, with `message.from` `is` or `endsWith` and no `not`, **in an
  `if` above the `joinThread`**. Otherwise it can't be saved. Below would be too late, as [actions above an `if` that
  fails still count](#steps).

For a thread you picked:

- **An answer to you stays with its conversation.** "Replies to you" is above your rules, so it goes first.
- **The message still registers its own keys,** so replies to it land in the same thread. A key another thread already
  uses is left alone, and no merge is suggested.
- **The place follows the usual rules.** In an archived thread, each report would bring it back to `inbox`. So the
  same rule usually says `moveTo` archive as well. The client offers that, and a `summary` of your own, as otherwise
  each report is a paid summary of the whole thread.
- **There is no limit on how long a thread gets.** A commit costs the same however long it is, a client gets [a page
  of messages at a time](PROTOCOL.md#calls), and a summary reads a limited amount.
- **If the thread is deleted, the rule stays,** marked as having nowhere to send mail, and messages join as they would
  without it.
- **It works for new mail only.** Moving what is already here, or taking one message back out, needs [splitting and
  merging](DATA-MODEL.md#moving-merging-and-splitting), which come later. A mistake until then is a message in a
  thread you chose, with nothing hidden or lost.

#### Keeping messages together

A shop and a courier write about one order, and neither replies to the other. A parser can bring them together (the
owner, 2026-12-28):

> `run` message; `if` `message.from` is the shop or the courier; `run` order; `joinThread` `order.thread`

**The parser still reads only the message.** Its manifest [marks a value as a thread key](TYPE-CONTRACT.md#variables),
here `order.number`. Core then offers `order.thread` beside it: the thread where a rule last put a message with that
value. The number is kept on the message, and the thread is looked up each time, inside the commit.

- **The first one starts a thread,** as `order.thread` is empty. The key is then remembered for wherever the message
  ends up, even if "Replies to you" chose the thread. A key that already leads to a live thread is left alone.
- **It works across all the senders the rule names,** each of them verified and checked above the `joinThread`, as for
  a thread you picked.
- **Rules that use the same parser share its keys.** "Build failed" and "Build passed" must find the same thread. So a
  parser whose values could clash, such as two shops both with an order 1001, marks more than one, and all must match.
- **Two that arrive at once:** one commit goes through, and the other starts again and finds its thread.
- **If the thread was merged,** the key leads to the one it went into. If it was deleted, the next message starts a
  new one. If it is in `spam`, it [can't be joined](#joining-a-thread), and the next rule gets its turn.
- **Editing a rule or its senders changes only what comes next.** A different parser starts with no keys.
- **After a restore,** a message that is replayed goes through the rules again, and its key is remembered again.
- **One key a message is remembered,** from the first rule to reach such a `joinThread`.

**This needn't wait for splitting and merging,** as an earlier idea did. Only senders you named can put anything in, and
the preview shows how your past mail would be grouped before you save. A misread number leaves a message in the wrong
thread, visible, with nothing lost.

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

### Finishing next steps

**`finish` marks next steps done that a rule added** (the owner, 2026-12-28): this rule's own, or those of rules you
name. So "Build passed" can clear up after "Build failed".

- **Only in this message's thread,** so the two must be [kept together](#keeping-messages-together).
- **Never yours.** One you wrote, changed or reopened stays open.
- **It comes before `addMessage`.** So a rule can finish its last one and add a fresh one.
- **It is recorded as done by the rule,** and you can reopen it.
- **If the named rule has been deleted,** what it left can still be finished, as each message says which rule wrote it.
- **All the rules together may add or finish three messages for each one that arrives,** finishing first, which keeps
  [the commit](DATA-MODEL.md#commits) within its limit.
- If the pass arrives before the failure, the next step stays open, and you finish it.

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
- **Your rules never saw mail that was in `spam`.** So if you take a thread out, their `summary` steps run on its
  messages first, before any text goes to the model (proposed).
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
  "steps": [
    { "run": "message" },
    { "run": "email" },
    { "if": [
      { "value": "message.from", "op": "is", "any": ["notifications@github.com"] },
      { "value": "email.reason", "op": "is", "any": ["ci_activity"] },
      { "value": "message.subject", "op": "contains", "any": ["run failed"] },
      { "value": "email.list", "op": "contains", "any": ["sandbox"], "not": true }
    ] },
    { "addLabels": ["lb_7f2"] },
    { "moveTo": "archive" },
    { "summary": { "text": "A pipeline failed" } }
  ]
}
```

- **Every condition in an `if` must hold.** Any one of those listed in `any` is enough. `not` turns a condition round.
  Nothing nests.
- **Ways to match:** `is`, `contains`, `startsWith`, `endsWith`, `atLeast` for a number, and `exists`, which needs no
  `any`. Case is ignored.
- **In text,** punctuation and repeated spaces are ignored too, and
  words match from their start, so `tidewatch rel` finds "Tidewatch: release".
- **In addresses and choices, every character counts.** `build-bot@example.com` and
  `build.bot@example.com` are different senders.
- **No regular expressions**, as they are hard to read and a bad one can stall intake.
- **A condition on `message.from` fails if `message.senderVerified` is `no`,** so a forged email doesn't pick up a
  trusted label, or get archived as though it came from a shop. Two things go by the address alone, as they are safer
  done than not: [blocking a sender](#trash-and-spam), and `summary` none, which keeps your clinic's text from the model
  even if its email is badly set up.
- Your rules never match private messages.
- At most 20 values in an `any`.

### When your rule moves a thread

**A rule may archive, or move to any other place** (the owner, 2026-12-27). `day` needs [a day](#days-and-delays).
[Trash and spam](#trash-and-spam) have limits of their own.

The danger is hiding something the user hasn't seen. So **a rule decides about the message that matched, not about
the rest of its thread:**

| The thread is | Your rule moves to `archive` or a waiting place | Your rule moves to `inbox` or `now` |
| --- | --- | --- |
| New | It starts there | It starts there |
| In `archive` or `trash` | It goes there. So an archived thread stays archived, and what a rule files is never left in the trash to be deleted | It goes there |
| In `inbox` or `now` | It stays, as other mail in it may be unseen, unless the rule says [`wholeThread`](#the-whole-thread) | It stays |
| In a waiting place | It stays, with the same exception. This message doesn't bring it back | This isn't a choice of place, so "Answers" applies as usual |

- **It takes the place of "Answers", "Back again" and "New mail" for that message.**
- **A later message that the rule doesn't match brings the thread back as usual.** If a person replies in a thread of
  notifications your rule archives, you see it.
- **A client always shows that a rule did it, and which.** The thread is in `all` and in every search, and stays unread
  unless the rule also says `markRead`.
- No [phone notification](CLIENT-NEEDS.md#phone-notifications) is sent for a message that a rule files anywhere but
  `inbox` or `now`, unless a rule says `notify`.

#### The whole thread

A rule that archives can say **`wholeThread`**, to archive the thread even from `inbox`, `now` or a waiting place (the
owner, 2026-12-28). It must be asked for on the rule (proposed), and the client says what it does. The thread stays if
any of these is so:

- **Any message in it is from somebody else,** or from a sender who isn't verified. All must be from this message's own
  address, or added by a rule.
- **You have moved the thread by hand, or written in it,** or changed or reopened something a rule added.
- **A next step in it is still open,** after `finish`. So a rule that forgets to clear up hides nothing.

**What is left is a real danger:** a security alert from the same sender, unread, in the same thread. That is why it
isn't the usual behaviour. The alert would still be unread, in every search, and marked as archived by that rule. The
thread row [holds what this needs](DATA-MODEL.md#account-rows-threads-and-messages), so a long thread costs no more to
check.

#### Days and delays

**`moveTo` day takes a day in one of two ways** (the owner, 2026-12-28):

- **`in`**: so many days after the message arrived.
- **`on`**: a [date](#variables-and-parsers) from a parser, such as `bill.due`, with `before` for so many days earlier.

**A date may be a stranger's, so it is limited.** Once `before` is taken off, it must be after today and no more than
`within` days ahead: 60 unless the rule says otherwise, and at most 400. **If it isn't, or there is none, that is not a
choice of place,** so the message stays where you will see it. Days are in the account's time zone. A parser leaves out
a date it isn't sure of, such as 3/4.

If the same rule put the thread in `day` already, a newer date replaces the old one.

**`moveLater` moves a thread after a delay,** such as archiving a login code after an hour. The thread first goes
wherever the other rules say.

- **Only to `archive` or `trash`,** after 1 hour to 30 days, in whole hours. It can be up to an hour late.
- **Read or unread makes no difference.** A rule may already archive at once, and this is gentler.
- **It is set only if the thread ends up in `inbox` or `now`,** and moving it at once would have been allowed. That
  means a new thread, or for `archive`, one that was already there or that `wholeThread` allows.
- **Any of these cancels it:** you move the thread, say you still want it, or write in it; or another message arrives,
  though that one's own rule can set it again.
- **It is kept in the entry for the thread's place,** which goes when the thread moves. A thread has one due row at
  most, for its day, its delay or its emptying.

#### Trash and spam

**Your rules may move to `trash` and `spam` too** (the owner, 2026-12-27). "Block this sender" is a button that makes a rule
moving their mail to `spam`. Mail there is deleted after 30 days, unseen, so these moves do less than the others:

- **They only decide where a new thread starts.** In a thread already here, the message just doesn't bring it back,
  wherever the thread is. Otherwise one matching message could send a whole conversation to be deleted.
- **They can't delete for good.** That is only for you, and "Emptying".
- **A rule that moves to `spam` also matches a sender who failed the checks.** Forging a blocked address shouldn't get
  through. Every other rule still needs a sender who isn't shown to be false.
- **A thread they put in `spam` has the same [protections](DATA-MODEL.md#trash-spam-and-new-mail)** as any other: somebody
  else's message can't join it.
- **The client says, before such a rule is saved,** that what it matches will be deleted after so many days, and shows
  the matches. The rules list shows how many threads each has put there that aren't deleted yet.

### How rules run

- **Each event runs its list once, and a rule can't set off another,** not even by adding a message. Two rules can't
  pass a thread back and forth, as only the first to choose a place counts.
- **`ingest` runs them inside the commit,** so a message arrives labelled and in its place, and is indexed once. If
  the commit has to start again because something changed, so do the rules, as they are by then.
- **A repeated delivery runs nothing,** as its message is already there.
- **A rule of yours that fails is logged, ends there, and never stops a message being stored.** The next one runs,
  even if the failed one had a `stop`. The last group always runs, so the message is seen. If the failed rule might
  have gone on to say `none` for the summary, the text is kept from the model. A `run` for
  another type of message isn't a failure.
- Rules must not read summaries, as [nothing acts on those](README.md#background-work).

### Making one

The client starts from a message, shows the details it really has, and the user picks which matter and
how each must match. Nothing is picked for them.

`POST /rules:preview` takes an unsaved rule, and returns:

- **the threads it matches**, with what each action would have done, and any that an earlier rule would have decided, and
- **near misses:** messages for which every `run` found something and exactly one condition fails, and which. They
  show whether a rule is too narrow
- **for `joinThread`,** how the messages would be grouped, which couldn't join, and why
- **for a day,** the date each would come back, and which had none that could be used, and
- **how many messages would need a parser run,** later, and what that would cost. A preview runs only your own patterns,
  which are free. For other parsers it uses what is stored, and says which messages it can't answer for.

It reads one address's messages if the rule has a `message.from` that `is` something, and otherwise the newest.
It examines at most 2,000, and says how far back it got.

**Saving a rule affects new mail.** For mail already here you choose each action on its own, done as a job that can be
undone, since what it changed keeps the job's ID and what was there before:

- **Labels, summaries, read state and kind of sender** change for every message that matches.
- **[A message is added](#adding-a-message)** once to each thread.
- **Threads move** with more care. Only those still in `inbox` in which **every** incoming message matches. Each is checked again in the
  commit that moves it. Undoing puts back only the threads still where the job left them.

## The rules we ship

These are written in [the structure above](#rules), and nothing in core knows them by name. Changing them is a change
to a data file.

### The built-in rules

Every account has these. They can't be deleted, and their order is fixed.

**When a message arrives:**

| | Rule | Steps | You can change |
| --- | --- | --- | --- |
| **First** | Suspect mail | `run` message; `if` `message.suspect` is yes; `moveTo` spam; `stop` | – |
| | [Spam check](#spam-as-the-example), later | `run` message; `run` sender; `if` `message.type` is email, and `sender.known` is not yes; `run` spam; `if` `spam.score` is at least 90; `moveTo` spam; `stop` | The level, or off |
| | Replies to you | `run` findThread; `if` `findThread.youWrote` is yes; `joinThread` `findThread.thread` | – |
| **Yours** | Your own rules | In the order you choose | Everything |
| **Last** | Join | `run` findThread; `joinThread` `findThread.thread` | – |
| | Answers | `run` message; `run` thread; `if` `thread.place` is listen, desk, think or day, and `message.automatic` is not yes; `moveTo` now | Which of these places |
| | Back again | `run` thread; `if` `thread.place` is archive or trash; `moveTo` inbox | – |
| | New mail | `run` thread; `if` `thread.isNew` is yes; `moveTo` inbox | – |
| | Summarise | `run` message; `run` thread; `if` `message.canSummarise` is yes, and `thread.place` is not spam; `summary` ai | – |
| | Notify | `run` thread; `if` `thread.place` is inbox or now; `notify` ([on your phone](CLIENT-NEEDS.md#phone-notifications)) | For each device: nothing, people only, or everything |

**The other lists** hold only built-in rules for now:

| When | Rule | Steps | You can change |
| --- | --- | --- | --- |
| You save or send a message | New thread of yours | `run` thread; `if` `thread.isNew` is yes; `moveTo` now | – |
| | Summarise | As above | – |
| A day comes | Its day | `run` thread; `if` `thread.place` is day, and `thread.isDue` is yes; `moveTo` now | – |
| A delay is over | Its delay | `run` thread; `if` `thread.isDue` is yes; `moveTo` `thread.next`, the place [your rule chose](#days-and-delays) | – |
| Once a day, for threads that are due | Emptying | `run` thread; `if` `thread.place` is trash or spam, and `thread.isDue` is yes; `deleteForGood` | How many days a thread is given, 30 unless you choose, from 7 to 90 (proposed) |

- **What you chose yourself counts as the first choice:** the thread you write in, and the place you gave a new one.
- **Suspect mail starts a thread of its own,** as it stops before any rule joins it to one. It isn't labelled,
  summarised or notified about, and your rules don't see it.
- **"Join" starts a new thread when it finds none,** as `findThread.thread` is then [empty](#joining-a-thread). If no
  rule manages to join the message to anything, [core still gives it a thread](#whatever-the-rules-say).
- **New mail goes to one place, `inbox`,** which a client shows as Sweep. There is no second label for it (proposed).

### Days, answers and automatic replies

- **An automatic reply**, such as an out-of-office message, is stored and shown, and the day stands.
- **What you add to a thread yourself, email or note, moves nothing.**
- **"No answer yet" isn't stored.** A client sees it from the messages: you wrote last, private messages aside. So "wait
  for a reply" is just `day`, and every wait ends.
- **Days are in the account's `timeZone`,** an account setting. Once an hour `jobs` returns the threads whose day
  has begun there. Each has a `DUE` row, removed in the same commit as any move.
  A [delay](#days-and-delays) uses the same kind of row and the same job.
- **A thread is given its due date as it goes into trash or spam,** and only that date decides when "Emptying" deletes it.
  So a changed number of days counts for what goes in from then on. Nothing is suddenly due, and nothing waits longer
  than it was going to.

## What isn't a rule

A rule decides **when** something happens. Core decides **how** it is done safely, and no rule can turn these off:

- **Exactly one place,** and [`seen`](#moving-a-thread-that-has-just-changed) on every move by hand.
- **Deleting for good:** checking that the thread is still in the trash, [the order things are
  erased in](DATA-MODEL.md#deleting-for-good), and holding off [after a restore](DATA-MODEL.md#backup-restore-and-export).
- **[What may join a thread](#joining-a-thread),** whichever rule asks.
- **[What happens whatever the rules say](#whatever-the-rules-say):** a message is always stored, in a thread with a
  place.
- **By hand wins,** and private messages never match your rules.

These may look like rules, and aren't, as each is a fact with one right answer:

- which account a message is for, and whether it is a copy of one already here
- whether the sender is who they say, which the type finds out
- who can see a private message
- `unread`, `sent`, `drafts` and `all`, which are worked out
- **when to ask "Still want this?"** A stored rule would need a timer and a commit for each thread. The client works it
  out from the entry's `at` and `keptAt`, and how long to wait is [its own setting](PROTOCOL.md#settings-for-each-app)

## Later: more parsers

A [`run` step](#steps) names a parser, and later steps use its variables: in an `if`, or in text, such as a summary or
added message of "Build of {my-build.project}: {my-build.result}" (the owner's idea, 2026-12-27). An `if` above the
`run` saves running it for nothing. Nothing else about rules changes.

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
- **Today's rules leave room for it:** no saved text has braces in it, so none would change its meaning.

**Slow or failed.** All the `run` steps for one message share 2 seconds (proposed). **A `run` that gives no result ends
its rule,** like an `if` that fails, and the message is stored and shown as usual. The exception is
[a rule that might say `none`](#how-rules-run), which keeps the text from the model.

### What a parser found is kept

**A parser runs once for a message, and what it found is stored on the message** (the owner, 2026-12-27), beside [the
type's own variables](TYPE-CONTRACT.md#variables). `message` and the type have always run already. A later `run` of
it, in any rule, does nothing. The details are proposed.

- **A parser may use only the message.** Not the thread, your settings, or what it remembers of other mail, or the
  stored result would be wrong for the next rule. So a level you can set belongs in the rule's `if`. If a parser looks
  something up outside, such as a list of bad senders, the result is what was true then.
- **Each result says which parser made it, which version, and from which version of the message's content.** New content
  makes it out of date, and the next `run` replaces it. A pattern you edit is a new version.
- **A new version changes nothing already stored.** New mail uses it. When applying a rule to mail already here, you can
  ask for it. A changed pattern of your own is always run again then, as it is free.
- **A failure is stored too,** so no other rule tries again for the same event. A later event may.
- **Limits:** 20 variables and 4 KB a result, and 10 parsers a message. A `run` past that ends its rule.
- **A paid parser isn't paid for twice.** `ingest` saves each result in the message's [stored
  envelope](DATA-MODEL.md#backup-restore-and-export) in S3 as soon as it has it, before the commit. If the commit starts
  again it has the results in memory, and if `ingest` died, the next delivery finds them there. Only dying between the
  answer and the save, or two deliveries at the same moment, costs a second run.
- **A restore uses those saved results and runs no parser.** Where there is none, the `run` counts as failed.
- **They go when the message does.** An export leaves them out, as they can be worked out again. Deleting a parser or
  pattern leaves its results.

**For mail already here,** a job runs what is missing, outside the 2 seconds, and saves it with what the rule did. The
client first says [how many runs, and the cost](#making-one), and starts only when you agree.

### Spam, as the example

A new built-in rule in the first group, just below "Suspect mail":

> **Spam check:** `run` message; `run` sender; `if` `message.type` is email, and `sender.known` is not yes; `run` spam;
> `if` `spam.score` is at least 90; `moveTo` spam; `stop`

- **It skips people you know** (the owner, 2026-12-28), so your sister's mail can't be lost to a bad score.
  `sender.known` is yes when the sender is verified, and you have written to that exact address or taken its mail out of
  `spam` (the second is proposed). Marking its mail as spam makes it no again, until you next write.
- **"Suspect mail" comes first and asks nothing about who you know,** so a forgery it catches still goes to spam.
- **If her account is stolen,** the spam really is from her address, and gets through to where you see it. Marking it
  as spam ends the pass.
- **You can change the level,** or turn it off.
- **It is above every rule that joins** because spam that joined a real thread would either hide it or be hidden in
  it. So a slow parser misses its chance.
- **Your own rules can use `spam.score` as well,** at a lower level, say to label. The parser doesn't run again.
- **A score that comes late is an event of its own,** with its own list. It is stored, and moves the thread to `spam`
  only if the message started it, nothing else has joined, and you haven't read it, moved it or added anything.
  Otherwise the client only shows a warning.

## Considered, and left out

From trying [a realistic set of rules](RULES-EXAMPLE.md) (2026-12-28):

| | Why not |
| --- | --- |
| **Counting,** such as "the third failure this week" | A rule would need a memory of other mail. Two deliveries at once, a restore or a run over old mail would each count differently |
| **Quiet hours** | They are about a device, not a message. They belong with [its notification settings](CLIENT-NEEDS.md#phone-notifications) |
| **Nested rules,** and "any of these conditions" | `any` covers several values, and two rules cover the rest. A list with no nesting can be read from top to bottom |

## Undecided

- **Places of your own,** such as "At the shops". Each would be one more label in the `place` set, added to "Answers".
  But a list of fixed places keeps the buttons the same everywhere, and deleting a place needs somewhere for its
  threads to go.
- **More that could go the same way:** `senderKind` and `about` could be [variables](TYPE-CONTRACT.md#variables)
  common to every type, as `suspect` and `automatic` are. Unchanged for now.
