# Rules spike: runbook

**The question:** does the newer design for mail rules hold together when a realistic set of rules is really run? In it
the rule handler is very simple, and everything hard is in the modules that `run` calls.

**The answer:** yes, with the changes [below](#what-broke-and-what-changed). The handler is 67 lines of code and knows
nothing about mail. Renaming every action and adding more changed nothing in it. What is hard moved to core's
carrying out of the actions, not only to the modules.

This is evidence for a design, not a product. It is all in memory, with invented mail, and uses no network and no AWS.
The design it led to is in [RULES.md](../../docs/design/architecture/RULES.md) and
[MODULES.md](../../docs/design/architecture/MODULES.md). Where this does less is [listed below](#not-built).

    make test lint   # offline
    make demo        # every rule's description, then every walk-through as a table
    make size        # lines of code in each file

| | |
| --- | --- |
| [rules/](rules/) | The rules, as the JSON that would be stored. They are written by hand |
| [handler.py](rulespike/handler.py) | The rule handler |
| [exchange.py](rulespike/exchange.py) | How core talks to a module, and what it refuses |
| [tests/test_starting.py](tests/test_starting.py) | All 512 ways to turn starting rules off, and what a careless user can do |
| [tests/test_send.py](tests/test_send.py) | Rules that hold a message before you send it |
| [tests/test_saved.py](tests/test_saved.py) | Which thread what you write goes to, and what rules do with it |
| [tests/test_delete.py](tests/test_delete.py) | Rules that delete the message they ran for |
| [tests/test_time.py](tests/test_time.py) | Timers, and emptying the trash |
| [tests/test_moved.py](tests/test_moved.py) | What a move does: it cancels the timer, and runs `thread.moved` |
| [tests/test_arguments.py](tests/test_arguments.py) | What a module is sent, from the trigger or from another module |
| [tests/test_moves.py](tests/test_moves.py) | Moving a whole thread, with care and without |
| [modules.py](rulespike/modules.py) | The modules, built in and plugins |
| [core.py](rulespike/core.py) | Answers questions, notices changes, and carries out the actions |
| [types.py](rulespike/types.py) | The types of message and their flags, and the triggers |
| [senders.py](rulespike/senders.py) | Which domains a contact can stand for |
| [check.py](rulespike/check.py) | What is refused when a rule is saved |
| [printer.py](rulespike/printer.py) | Prints a rule as text for people. It only prints |
| [build.py](rulespike/build.py) | Makes the JSON of a rule in Python, for the tests and the walk-throughs |
| [walks.py](rulespike/walks.py) | The walk-throughs, for the demo and the tests |

## A rule is JSON

**A rule is JSON, and nothing may ever read the text form** (the owner, 2026-12-29). The text below is only printed, for people to
read, in the demo and in this file. It has no grammar, a program must never take a rule as text, and it can change
whenever another way is clearer. [yours.json](rules/yours.json) shows the real thing.

A rule has an ID, a name, an optional description and a list of steps. In the text, one line is one step.

```text
rule power-bill "Power bill"
  | Any bill from somebody in your contacts. It comes back 3 days before it is due.
  run message message=trigger.message
  run contacts email=message.from
  if contacts.count atLeast 1
  if contacts.labels containsNot ["lb_family", "lb_orders"]
  run bill message=trigger.message
  if bill.isBill is true
  addMessage thread=message.thread type=next-step text="Pay the power bill"
  run dates as pay from=bill.due daysBefore=3 now=trigger.now within=60
  if pay.day exists
  moveThread thread=message.thread place=day
  setTimer thread=message.thread at=pay.day next=now
```

**Every argument is `name=value`, named for what it holds,** and is kept in `args` in the JSON, for `run` and for every
verb. There are three kinds of value, and no more:

| Printed as | Is | The JSON |
| --- | --- | --- |
| `bill.due`, with a dot | A reference to a value that a `run` above gave | `{"ref": "bill.due"}` |
| `day`, a bare word | The ID of something the user picked | `{"id": "day"}` |
| `"text"`, `3`, `true` | Itself | The same |

**An ID doesn't say what it is the ID of, as what it is beside does:** the argument, or the value that an `if` compares
it with. `label=` takes only a label. An ID starts with a letter, has no dot, and is never `true` or `false`. A message's
type is an ID too, `if message.type is email`, but a choice that a module makes is text, `order.status is "placed"`.

**An `if` compares with a list, and means any of these.** In the JSON it is always a list, even of one, and several are
printed as one: `if thread.place is ["trash", "spam"]`. Lines that start with a bar are the description, `"description"`
beside `"name"`.

**"Except…" is one more `if`, with `containsNot`** (the owner, 2026-12-29): `if contacts.labels containsNot lb_family`. It
holds when the value is there and has none of these in it. **If the value is missing it doesn't hold,** unlike `isNot`. So
if the contacts can't be read, a rule that archives everything except family's mail archives nothing. The same goes if a
value it is compared with is missing. It isn't a check of who sent the message: somebody forging your sister's address has
no labels, so isn't an exception.

**`startsWith` and `endsWith` are for text** (the owner, 2026-12-29): `if message.to endsWith "@club.example"`. Any one of the
values is enough, and for a list any one of its items. Case is ignored, and so are spaces at either end. A missing value never
holds. Empty text is refused on saving, and holds for nothing, as everything starts with it. Write the `@`, as
`"club.example"` is also the end of `evilclub.example`. Core has no check for that.

**A rule that is turned off has `"enabled": false`,** and nothing when it is on. It is printed as `rule orders "Orders" off`. It keeps its place in the order, and gets the same checks when saved. Core leaves it
out before the handler sees the list, so the handler knows nothing of it. Turned on again, it works from the next message.

**`when` says what sets a rule off.** It is on every rule. It is printed once, above a list: `when
message.preSend`. With none above it, a rule is for `message.arrives`.

**The description** is plain text of up to 500 characters, and the handler never reads it. It belongs to the
account, like the rest of the rule, so those of the starting rules aren't translated later.

## The verbs

The handler has four kinds of step: `run`, `if`, `do` and `stop`. In the text, a `do` is printed as its verb. These are
all of them, and core carries them out:

| Verb | Does | If several rules ask |
| --- | --- | --- |
| `joinThread message= thread=` | Puts the message in a thread, and gives the steps below it `joinThread.thread` | The first that can be done |
| `tagThread thread= value=` | Stores a key and a value on the thread, for a module to find | All |
| `labelThread thread= label=`, `unlabelThread` | Puts a label on, or takes off one that a rule put on. One put on by hand stays | For each label, the first |
| `moveThread thread= place=` | Gives the thread a place, and [cancels its timer](#moving-a-thread-cancels-its-timer) | The first |
| `setTimer thread= at= next=` | Sets the thread's [timer](#timers), in place of any it had. `next` may be left out. A timer set in the same run as a move isn't cancelled by it | The first that can be set |
| `summariseThread thread= summariser=` | `summariser=standard`, `summariser=none`, or `summariser=text` with `text=` | `none` if any asks for it, or else the first |
| `addMessage thread= type= text=` | Adds a private message, such as a next step or a note | All |
| `finishMessages thread= rule=` | Marks done the open messages that a named rule added, whatever their type | All |
| `setMessage message=` | Sets a field of the message: `read=true`, `senderKind="person"` | Each field has its own way |
| `notify message= phone=` | `true` or `false`. It takes `thread=` in the lists for a thread | The first |
| `holdMessage message= text= allowSendAnyway=` | Only [before sending](#before-you-send): keeps the message from going, and says why. `allowSendAnyway` tells the client whether to offer "Send anyway" | All |
| `deleteForGood message=` | [Deletes the message](#deleting-the-message), or with `thread=`, in the lists for a thread, [the thread](#when-its-timer-comes) | Any |

**Every action names what it acts on** (the owner, 2026-12-29), and that can only be `trigger.message`, the thread that this is
in, or `trigger.thread`. A rule gets the message's thread from `message.thread`, or from `joinThread.thread` below its own join.

- **Above every join there is no thread yet,** so what a rule asks of one is skipped. What it asks of the message counts. The message
  still gets one thread and one place.
- **If it names another thread, it is skipped.** Saving refuses a thread that was picked by hand, but it can't tell which thread a module
  will give.
- **`summariser=none` counts even so,** as it only protects.

- **`setMessage` is a small table in core.** Each row is a field, with its allowed values and how several rules combine.
  A new field is one more row. The verbs for labels and places don't use it: what they do depends on the thread as it is,
  and who changed it last, so sharing the table looked longer, not shorter.
- **There can be more summarisers later,** each one more constant. Only `summariser=none` keeps the text from them. Own
  text that is just the word "none" is only text.
- **A next step gets nothing special. It is a message,** in its thread and marked private, with the rule that added it.
  Core names no type, and goes by three flags: `sends`, `private` and `untilDone`. A message of a type with `untilDone`
  is open until it is done. A rule adds none while its last is open, and a rule can ask `thread.hasOpen` before it
  archives. Without `untilDone`, as for a note, a rule adds one to a thread, ever. [test_messages.py](tests/test_messages.py)
  makes up a type, which works with no change to core.
- **Done says who and when:** you or a rule, by its ID. Opening it again clears both. Then only you can finish it, and until you do, its rule adds no other.
- **A private message isn't mail.** It is never unread, no email can refer to it, and a note of yours in a thread doesn't
  count as having written to anybody.
- **There is room for sending, and none is built.** A type of message has a flag that says it sends, and `addMessage`
  refuses those when a rule is saved and again when it is carried out.

### One list of rules

**An account has one list for each trigger, and a new account's is a copy of [starting.json](rules/starting.json)** (the owner, 2026-12-29).
From then on those are rules like any other: change, move, turn off or delete any. Core can't tell one from a rule you
made. **`stop` means one thing: nothing below it runs,** but for those [after everything](#after-everything).

In the walk-throughs, [yours.json](rules/yours.json) goes above "Join". Every message there has the same
thread, place, labels, next steps, summary and notification as when the starting rules were two groups of their own.

**A limit goes by what an action does, or where its value came from, and never by whose rule it is:**

| Limit | Was for | Now goes by |
| --- | --- | --- |
| `joinThread` needs a check of the sender above it, and a verified sender when it runs | Your rules | Nothing: the limit is gone, and the rule asks for itself. Any sender can be joined to any thread, but for suspect mail and a thread in `spam` |
| An `if` above the first action | Your rules | Every rule. "Join" now has one, `if findThread.thread exists`, which always holds unless `findThread` failed |
| Moving a thread that is already here | Your rules | Nothing: `moveThread` moves it from any place to any other. The rule looks first, [if it is careful](#moving-a-thread) |
| Moving a tag from another thread needs your rule to have put the message there | Your rules | Every rule. The message was joined by something other than `findThread.thread` or `new`, and its sender is verified |
| Suspect mail joins and tags nothing | Every rule | The same |
| `summariser=none` | It won if it was first | It wins wherever it is, and [below a `stop`](#what-a-careless-user-can-do) too |
| Can't be turned off, changed or deleted | Two rules | [Three for new mail, and three for what you write](#after-everything), and [one before sending](#before-you-send). They are core's own, so they aren't in the list, and no rule in it can have their IDs |

**Two things a rule of yours can now do, as "Answers" could:** move a thread from `inbox` to `now`, and bring back one
that is waiting. If it is above "Answers", it does so for an out-of-office reply too.

#### Moving a thread

**`moveThread` takes the thread there from any place, with everything in it** (the owner, 2026-12-29). Core asks nothing. So the
rules that relied on core now look first, with `thread`, which gives its `place`, `hasUnread` and `hasOpen`. The last two are about
the rest of the thread, and not this message:

- **"Backup fine", "Build passed" and "Order delivered"** end with `if thread.hasOpen is false` and then the move. So a second
  failed job, or a step you opened again, still keeps the thread.
- **"Newsletters"** moves a thread only if it isn't in a place where you see it.

**One walk-through came out differently.** You ask the shop a question midway, and then the order is delivered. The thread is now
archived, as nothing in it is open. Before, having written in it kept it.

**What it costs:** a rule that doesn't look hides mail you haven't seen, and [nothing prevents it](#what-a-careless-user-can-do).
What it saves is a yes or no on each thread for what you had done by hand, who set its day, and the longest check in core.

#### Which rules need a `stop`

**Only the three that send mail to `spam`, and ["Emptying"](#timers).** Without it on those three, "Join" would put blocked mail or spam in a real thread, and take
all of that thread to `spam`. With it, a blocked person who writes in a group conversation gets a thread alone, and the others carry on
where they were: `findThread` passes over what is in `spam`. For "Suspect mail", core refuses the join, and the `stop` is so that no
plugin reads it.

**Nine of the rules in yours.json had one, and none does now,** as it would also skip "Join", "Summarise" and "Notify". For
labels, places and text, the first to choose already wins. Four things needed an exception instead:

| Was kept away by a `stop` | Now |
| --- | --- |
| "Newsletters" from mail by a list from the clinic, the bank and the backup server | One `if` in it names the three. The rest were in the contacts, which it leaves alone |
| "Power bill" from family and shops | `if contacts.labels containsNot ["lb_family", "lb_orders"]`. So a shop's bill with no order in it is no longer a bill |
| "Backup fine" from "2 succeeded, 1 failed" | `if message.subject containsNot "failed"` |
| A later choice of summary for the clinic | Nothing is needed, as `none` always wins |

**This is the cost of one list.** There is no way to say "my other rules leave this alone, but do the usual". A wide rule
has to name its exceptions. More rules run for each message too: `bill` ran 16 times in the walk-throughs, and not 13. So if the clinic is in
your contacts, `bill` reads its mail. `summariser=none` was only ever about the summary model.

#### Blocked senders

**Blocking is a label and a rule, with nothing in core.** The rule is above "Spam check", which skips
your contacts, and any rule that trusts them. It passes the same checks as any rule, and `message.claimedFrom` needed no exception. A blocked domain covers its subdomains, except for an address
in a contact of its own, as the most exact match wins. With the rule off or deleted, the label does nothing.

#### What a careless user can do

**What core makes sure of doesn't depend on the list.** Every message was in one thread, in one place, suspect mail joined
and tagged nothing, and `none` kept text from the model. That was so with each of the 512 ways to turn starting rules off,
and with the whole list shuffled and some of it missing, 120 times.

| What they do | What they see |
| --- | --- |
| Turn off or delete "Suspect mail", "Blocked senders" or "Spam check" | That mail is in `inbox`, with a notification. Plugins and the summary model may read it. Spam can join a real thread by a reply header |
| The same for "Replies to you" | A rule of theirs can take an answer out of the conversation they wrote in. Otherwise "Join" keeps it there |
| "Join" | Each reply starts a thread of its own, unless it answers them or another rule joins it |
| "Answers" | An answer to something waiting stays there, with no notification |
| "Back again" | **New mail in a thread that is in `archive` stays there, with no notification.** From `trash` it comes back to `inbox`, but with none either |
| "Summarise" | No AI summary, unless another rule asks for one. What none chose for counts as `none`, for good |
| "Notify" | Nothing reaches the phone, unless another rule says so |
| "Where you wrote it" | Each thing they send or save starts a thread of its own, in `now`. Nothing is lost, and an answer finds that thread |
| "Out of Spam" | An answer they write in a thread in `spam` stays there |
| "New thread of yours", or "Summarise what you write" | What they start is in `inbox`, or what they write isn't in the summary |
| "Emptying", or "Keep for 30 days" | Nothing in `trash` or `spam` is deleted |
| "Its time" | A thread with a timer stays where it is, and isn't tried again |
| **Put "Its time" above "Emptying"** | **A thread that a timer moves to `trash` is deleted at once** |
| Move a thread to `trash` below "Keep for 30 days" | It has no timer, so it is never deleted |
| Set another timer above "Its time" with no `stop` | "Its time" sees the new `next`, and moves the thread there at once |
| Put a rule above "Suspect mail" that moves to `now` | Suspect mail in `now`. It still can't join or tag |
| **Put one that joins above "Spam check" or "Blocked senders"** | **Spam takes the real thread it joins to `spam`** |
| **Write a rule that moves mail and doesn't look first** | **A conversation goes with it, even one that was waiting in `desk`, and mail in it they haven't read.** From `trash` or `spam` it is deleted 30 days later |
| **Write a rule that joins and doesn't check the sender** | **A forged email can join that thread, and do there whatever the rule does.** It still tags nothing |
| Put "Join" above their own rules | An order in pieces, as "Orders" is no longer the first choice of thread |
| Put "Notify" above a rule that archives | A notification for mail that isn't in `inbox` |
| Put "Summarise" above a rule that says `none` | Nothing changes, as `none` wins |
| Put a `stop` on top | Everything in `inbox`, each message in a thread of its own, with no notification or summary |
| **Put a `stop` anywhere above "Back again" and below a join** | **An answer joins a thread in `archive` or `desk`, and stays there with no notification.** From `trash` it comes back to `inbox` |

**Two dangers needed more than a warning, and core now stops both:**

- **Losing mail.** New mail left in a thread in `trash` would be deleted unseen when that is emptied, after a `stop` or with
  "Back again" gone. "Not left in Trash" now brings it out, unless a rule chose `trash` for that very message. The shuffled lists
  check for this. Mail that a rule sent to `spam` stays there if it had already joined a thread in `trash`.
- **Leaking text to the model.** One list made this possible, and core now stops it in two ways. `none` wins wherever its rule
  is. And if a `stop` meant that a rule which says `none` never ran, the text is kept back, as when such a rule breaks. So a rule with
  a `stop` above "Clinic" means no summary for what it stops, even one with text of its own.

### After everything

For new mail, and again for [what you send or save](#what-you-send-or-save), three more rules always run last, in
[after.json](rules/after.json). They are core's own, so they aren't in the list and
nothing can turn them off. As a rule has one trigger, there are two copies, with IDs of their own:

```text
rule no-thread "No thread yet"
  run message message=trigger.message
  if message.thread missing
  joinThread message=trigger.message thread=new

rule no-place "No place yet"
  run message message=trigger.message
  run thread thread=message.thread
  if thread.place missing
  moveThread thread=message.thread place=inbox

rule not-left-in-trash "Not left in Trash"
  run message message=trigger.message
  run thread thread=message.thread
  if thread.place is trash
  moveThread thread=message.thread place=inbox
```

**The third is only for mail that nobody decided about** (proposed, 2026-12-29). The first rule to choose a place wins, so
one that chose `trash` for this message gets its way. Mail in `archive` is left alone, as nothing there is ever deleted. It
sends no notification, as "Notify" has already looked. If `thread` itself breaks, "No place yet" brings the
mail out instead, as `missing` holds then.

**These are real rules, run by the same handler.** Core runs them on their own once the rest are done, so no `stop`
skips them, and they still run if the rules above broke the handler. They needed one more check, `missing`, the opposite
of `exists`, and `message.thread`, which is there once a rule has joined the message to a thread.

**Below them is a safety net in code,** for when the handler doesn't work at all, or the actions can't be carried out.
Core then stores the message in a thread of its own, in `inbox`, with no notification, and no summariser sees it.

### Before you send

**A second trigger, `message.preSend`, runs when you press Send, and a rule can hold the message** (the owner,
2026-12-29). It has a list of its own. An account starts with this rule in it, and those in
[pre-send.json](rules/pre-send.json) are the user's:

```text
when message.preSend

rule forgot-file "Forgotten attachment"
  run message message=trigger.message
  if message.sendAnyway isNot true
  if message.text contains "see attached", "is attached"
  if message.hasFile is false
  holdMessage message=trigger.message text="You mention an attachment, but there isn't one." allowSendAnyway=true
```

- **Every hold counts,** and all come back together, each with its rule, its text and `allowSendAnyway`. One is enough: no
  order of rules, and no `sendMessage`, beats it.
- **The rule decides whether you can send it anyway** (the owner, 2026-12-29). "Send anyway" marks the draft, and the list
  runs once, as for any Send. A rule that asks about `message.sendAnyway` lets it go then. One that doesn't is firm. Editing the
  draft clears the mark.
- **`allowSendAnyway` only tells the client whether to offer the button,** which it does if every hold says true, or nothing.
  Core passes it on, and never compares it with the steps. A rule that says true and doesn't check holds the message again,
  which is harmless. One that says false but does check can only be got past by a client that offers the button anyway.
- **The mark is about the whole draft.** So a soft hold that you weren't shown gives way too, as when a rule was added in between.
- **`message.to` is everybody it goes to,** in To, Cc and Bcc, each once, and `message.toCount` is how many. A list `contains` text
  only if one of them is that text, whole, in any case.
- **`contacts email=` takes one address or a list,** and answers for all of them together. `count` is how many people were
  found, `labels` has every label that any of them has, and `id` is there only for exactly one. So "Blocked people" finds
  somebody you blocked in Bcc, among others. A rule may give the list to a plugin too.
- **After everything there is one more rule,** `rule send "Send it"`: if `message.held` is missing, `sendMessage`. Only core's rule can
  say that, as no rule that does can be saved.
- **What breaks holds nothing, and the message goes.** A hold doesn't count if its rule broke, or used a module that failed or
  is off. What else that rule asked for still counts. That goes for a firm rule too, so none is a guarantee. Only if "Send it"
  itself can't run does the message stay a draft, with nothing held and an error in the log.
- **`message.text` is only what you wrote,** without what you quoted. No rule here sees a note, as it isn't sent.
- **A rule here may do all that one for new mail can** (the owner, 2026-12-29), and [nothing is done until the message
  goes](#what-you-send-or-save).
- **`run thread thread=message.wantedThread` looks at the thread you are writing in.** With none, `thread` isn't called, so all of
  it is missing. `findThread` works, and gives a new thread, here and once you have sent it. Any plugin can be used, and reads what you write before you
  send it.

### What you send or save

**The third trigger, `message.saved`, runs for all that you send or save, notes too, and a rule puts it in its thread** (the
owner, 2026-12-29). What you write asks for the thread you wrote it in, `message.wantedThread`, and the first of these accepts:

```text
when message.saved

rule keep-place "Where you wrote it"
  run message message=trigger.message
  if message.wantedThread exists
  joinThread message=trigger.message thread=message.wantedThread

rule join-yours "Join"
  run message message=trigger.message
  if message.thread missing
  joinThread message=trigger.message thread=new

rule out-of-spam "Out of Spam"
  run message message=trigger.message
  run thread thread=message.thread
  if message.type is email
  if thread.place is spam
  moveThread thread=message.thread place=inbox

rule new-thread-of-yours "New thread of yours"
  run message message=trigger.message
  run thread thread=message.thread
  if thread.isNew is true
  moveThread thread=message.thread place=now

rule summarise-yours "Summarise what you write"
  run message message=trigger.message
  if message.canSummarise is true
  summariseThread thread=message.thread summariser=standard
```

- **So a rule of yours above it, or one before sending, can choose another.** The tests use a subject that `startsWith` a
  project's name, and a plugin that knows the order's thread by its tag. An answer then finds the thread that the rule chose.
- **If the thread was deleted, `wantedThread` is missing,** and the message gets a new thread. That also works if it goes while
  the rules run.
- **From `trash`, the thread comes back to `inbox`,** by "Not left in Trash". New mail can't join a thread in `spam`, and what
  you write can. Then "Out of Spam" brings the thread back, for mail you send and not for a note.
- **Each list runs once.** The rules before sending run when you press Send, and what they chose is written on the message.
  These run when the time to cancel is over, and that stands, as the first to choose wins. A thread that is gone by then counts
  as not chosen. If the message was held, nothing is written on it.
- **What you write takes no tag from another thread,** whatever joined it.
- **Mail that arrives with the ID of a message already here is that message, and runs no rules** (the owner, 2026-12-29). So mail
  you send to yourself is there once, and the rules for new mail never see it. Nor do they if a stranger sends your own mail back.
- **A rule before sending has to join the message first** if it is to label or move the thread: `thread=message.wantedThread` for
  one you wrote in, and in a second rule `thread=findThread.thread` for a new one.
- **With any of the five off, both lists shuffled, rules missing or broken, or a module that fails,** everything written was in
  one thread and one place, 120 times, and never left in `trash`.

**The handler needed nothing for this trigger.** Comparing text in a list, and how it starts or ends, took a few lines. Core has
these special cases for what you write: it can join a thread in `spam`, `wantedThread`, and moving no tag.

### Deleting the message

**`deleteForGood` works in every list, like any other action** (the owner, 2026-12-29). In the three for a message, it deletes
that message. [When a time comes](#timers), it deletes the thread. Nothing checks who sent a message. A `stop` above
it prevents it. **It doesn't stop by itself, so a rule that deletes usually ends with `stop`.**

- **What else was asked for still counts in a thread that is there already.** So "Build passed" can finish the open step, archive the
  thread and delete itself. The message isn't in the thread or summarised, and there is no notification. If it would have
  started a thread, none is made, and nothing else counts.
- **If no rule moves the thread, it is as it was.** Core's own rules after everything don't act, or a deleted message would bring
  a thread back out of `trash`.
- **It doesn't count if its rule broke, or used a module that failed or is off,** as for a hold. Otherwise `if order.number
  missing` would delete mail while `order` was down. The rule's other actions still count.
- **What you send still goes,** and then your copy is deleted.
- **A repeat doesn't bring it back.** Core keeps the ID. That goes for mail to yourself too.
- **An answer to a deleted message** joins the thread of the newest message it names that is still there. If there is none, it
  starts a thread.

### Timers

**A thread has at most one timer** (the owner, 2026-12-29): when it comes, `thread.timer`, and perhaps where the thread goes then,
`thread.next`. A rule sets it with `setTimer`, and you can by hand. **`at` is a moment, or a date,** which is when that day
starts. A timer that is already past comes within the hour. One more than 400 days ahead isn't set.

| To | Steps |
| --- | --- |
| Put it off until a day | `moveThread place=day`, and `setTimer at=pay.day next=now` |
| Archive it in an hour | `run dates from=trigger.now plusHours=1`, and `setTimer at=dates.time next=archive` |
| Delete it in 30 days | It is in `trash`, and `setTimer at=dates.time` with no `next` |

`moveThreadLater`, `moveThread date=` and the setting for days in a place are all gone. **Moving to `day` without a timer can't be
saved.** A rule should ask `if pay.day exists` before it moves the thread. Without that, a bad date leaves it in `day`, and nothing brings
it back.

#### Moving a thread cancels its timer

**This happens without being asked for, so it is easy to be surprised by it.** It is the only thing here that does (the owner,
2026-12-29). Without it, a bill that you put off to Friday and archive on Wednesday would be back on Friday.

- **When a thread's place changes, its timer and `next` are gone,** whoever moved it: you, a rule in any list, or "Its time".
- **A timer set in the same run as the move stays,** whichever step came first, and whichever rules they are in. By hand, that is a
  timer in the same request as the move.
- **Moving it to the place where it is already changes nothing.** So the timer stays, and its 30 days don't start again.
- **Nothing else cancels it:** no new message, label, note, or answer of yours, unless a rule moves the thread for it.
- **To undo a move by hand,** the move gives back the place and timer that were there, and those can be sent as the next move.

It is one line in core, in `put`, which is the only way a thread changes place.

#### When its timer comes

**The fourth trigger, `time.comes`, is for a thread, and is the only one that time sets off** (the owner, 2026-12-29):

```text
when time.comes

rule emptying "Emptying"
  run thread thread=trigger.thread
  if thread.place is ["trash", "spam"]
  if thread.next missing
  deleteForGood thread=trigger.thread
  stop

rule its-time "Its time"
  run thread thread=trigger.thread
  if thread.next exists
  moveThread thread=trigger.thread place=thread.next

rule back "Notify when it's back"
  run thread thread=trigger.thread
  if thread.place is now
  notify thread=trigger.thread phone=true
```

- **Core sorts the threads by when they are due, reads that list up to now, and runs the rules once for each.** After an
  outage of three days, all that was due ran once, in order.
- **The timer is then over, even if nothing moved.** So with "Emptying" off nothing is deleted, and it doesn't come again.
- **If a rule broke or a module failed, nothing is deleted.** What else was asked for counts. If the thread didn't move, its timer
  stays, to be tried again, with no notification until it works. A rule that names a deleted label isn't broken.
- **`thread` shows the thread as the rules above left it.** So "Emptying" must be above "Its time". Below it, a thread that has just been
  moved to `trash` has no `next`, and is deleted at once, and not after 30 days. Core doesn't prevent that.
- **"Emptying" leaves a thread that has a `next`** (the owner, 2026-12-29), so one in `trash` that is set to go somewhere goes there.
  If that is `trash` itself, nothing moves. It then has no timer, and isn't deleted.
- **A rule of yours above "Emptying" can keep a label out of it:** `if thread.labels contains lb_family`, then `stop`.
- **There is no `trigger.message` here,** so a module that needs one can't be given it, and the rule can't be saved. These rules can
  only label, move, set a timer, notify and delete.

#### After a thread moves

**The fifth trigger, `thread.moved`, runs once after a thread has moved, whoever moved it** (the owner, 2026-12-29). A new thread's
first place counts too. The number of days is now a rule:

```text
when thread.moved

rule keep-30 "Keep for 30 days"
  run thread thread=trigger.thread
  if thread.place is ["trash", "spam"]
  if thread.timer missing
  run dates from=trigger.now plusDays=30
  setTimer thread=trigger.thread at=dates.time
```

- **The move is done, and has cancelled the timer.** A timer that came with the move is there to see, so the rule leaves it alone.
- **It is saved in the same commit as the move.** A move that these rules make doesn't run them again, so nothing can loop.
- **What `spam` and `trash` refuse goes by where the thread ends up:** no label, added message or notification from either list, and in
  `spam` no tag either. The summary that the rules chose stands. If this list takes the thread out again, it doesn't gain what the first list was refused.
- **A rule here can also label, notify or delete,** and a move by hand answers with what was done.
- **If they break, the move stands.** A thread in `trash` then has no timer, and is never deleted.
- **They don't run for a message that core stored because the other rules failed.**
- **A changed number is only for threads that move from then on.** Nothing goes over the others.

## What core and a module say to each other

A module has no access to core. Core calls it with its arguments and the answers so far, and it replies with
questions or a result. This is `order`, reading the shop's second email about an order.

```text
core    {"message": {"subject": "Order 1001 is on its way", "text": "Tracking TRK-A1."},
         "args": {"issuer": "ct_shop"}, "answers": []}
order   {"questions": [{"find": "thread", "by": "order.number", "is": "ct_shop/1001"},
                       {"find": "thread", "by": "order.tracking", "is": "TRK-A1"}]}
core    the same again, with "answers": [
           {…, "answer": {"thread": {"id": "th_2"}, "isNew": false}},
           {…, "answer": {"thread": {"id": "new:order.tracking=TRK-A1"}, "isNew": true}}]
order   {"questions": [{"find": "tags", "by": "order.tracking", "is": "th_2"},
                       {"find": "tags", "by": "order.deliveredTracking", "is": "th_2"}]}
core    the same again, with two more answers, both []
order   {"result": {"isOrder": true, "number": "ct_shop/1001", "tracking": "TRK-A1",
                    "status": "dispatched", "allDelivered": false, "thread": {"id": "th_2"}}}
```

#### What a module is given

**A module gets only its arguments** (the owner, 2026-12-29), built in or not. The first values come from the trigger, and
all others from a `run`:

| | In | Is |
| --- | --- | --- |
| `trigger.message` | The three lists for a message | The message that the rules run for |
| `trigger.thread` | `time.comes` and `thread.moved` | The thread whose timer has come, or that has moved |
| `trigger.now` | All five | The date and time now, in the account's time zone |

```text
run findThread message=trigger.message
run thread thread=findThread.thread
if thread.place is archive
```

- **So a rule can look at a thread before the message joins it,** and act on what it sees. Its actions still touch only the
  message's own thread, or `trigger.thread`.
- **Of a message or a thread, a module lists the parts it wants,** and is sent only those: a subject, say, or the labels. A plugin
  that lists a part there isn't is refused.
- **`thread` takes any thread.** The one the message is in is as the rules above have left it, and any other as it is stored.
  A place chosen before the message has a thread shows only once it has one.
- **If what it needs has no value, it isn't called, and gives nothing.** That isn't a failure. So `contacts` isn't called for a
  sender who isn't verified, and "Spam check" asks `if contacts.id missing`. "Newsletters" still asks `contacts.count is 0`, which
  is safe if contacts fail, but now leaves a newsletter from an unverified sender in the inbox.
- **A message can look at 2 threads besides its own.** The commit checks each again. A third fails, but the message's own can always
  be looked at, or "No place yet" would move it.
- **A result is used again only if its arguments are the same,** and the parts it was sent. So nothing given `trigger.now` is used
  an hour later.
- **Saving checks no list by name any more:** only that what a module needs is there, of the right kind, and given by that trigger.

#### What it may ask

- **`order` could only hand back one of those two threads,** and only as `thread`, which its manifest says is one. Any
  other ID, or one of another kind, refuses the whole result.
- **Every plugin may ask the same two questions, with nothing to list or approve** (the owner, 2026-12-29): which thread has
  one of its own tags, and what those tags are on a thread it was just given. A tag is its own if it has the plugin's name and
  one of the values in its manifest. Any other question, and nothing it says is used.
- **The operator can turn a plugin off, for every account.** It isn't called, and gives nothing, just as when it fails. The
  rules that use it are left as they are, can still be saved, and work again once it is on.
- **That is both of its two rounds,** so `order` has none left.
- **At commit core asks again.** If any answer has changed, all the rules run again. A module whose own answers are the
  same isn't run again. In the walk-through with two emails at once, only those that ask about threads ran again.
- **Built-in modules work the same way,** and aren't held to those two questions, as they are part of core. `message` asks "what has it
  joined?", so the handler has no special case. Core asks again at each `run`. So a rule below a join sees
  `message.thread`, though one above it ran `message` before there was a thread. No plugin is told it.
- **That made no rules run again,** in 2,000 random messages, half of them arriving in pairs. `message` itself ran about
  twice for each, once before the join and once after. It is built in and does no work, so that costs nothing.

**A new thread is an answer, not an empty value.** The owner wanted "null means a new thread", and joining the reference
does just that. It earns its place, but only just: when `order` crashes, the next rule can put a reply in its
conversation. If a crash looked like "new", it would split the conversation. The cost is one field, `isNew`.

## What held

- **Four verbs were enough.** Nothing needed an "else", a loop or a new verb.
- **`run` as the only source of values.** Two rules never shared a name, and a check when saving finds a name with no `run`.
- **`message.from` only for a verified sender.** It removed every special case about forgery from the handler.
- **References only from what a module was given.** Every hostile module was stopped.
- **Core's guarantees,** with the whole list shuffled, any rules missing, and their steps shuffled too, 120 times.
- **One list for each trigger.** The second changed nothing in the first.
- **Labels on people.** They come from the same list as those on threads: only your own, up to 9. [A new
  shop](rulespike/walks.py) needs no change to any rule. The handler needed one more check, that a list `contains` a
  value.
- **A contact's ID as who issued an order.** `run order issuer=contacts.id` is one argument, and covers a shop that writes
  from two domains.
- **`dates` as a module of its own.** Bills repeat no date sums. Given `now=trigger.now`, it says nothing for a day that has gone by, or is more than 60 days
  ahead. So a rule applied to old mail picks no day that has gone by.

## What broke, and what changed

Each has a test, most in [test_breaks.py](tests/test_breaks.py).

| Broke | Now |
| --- | --- |
| **Core's guard on archiving needed one sender,** so a delivered order was never archived | Core has no guard. The rule asks `thread.hasOpen` |
| **A rule that ends early lets a wider one below hide the mail,** as when `bill` crashes and "Newsletters" archives the bill | "Newsletters" leaves people in your contacts alone, with `contacts.count is 0`, which doesn't hold if contacts failed |
| **A bad date ended the bill's rule** before the steps below it | A `run` never ends a rule. What is needed whatever the date goes above `if pay.day exists` |
| **`isNot` holds when a module failed.** With the sketch's `contacts.count isNot 0`, a stranger was trusted | `atLeast 1`, and for an exception, `containsNot`. Neither holds then |
| Two shops both had an order 1001 | The rule passes the contact's ID, and `order` puts it in the value: `ct_shop/1001`. That belongs in the plugin, as only it knows a number isn't unique. With no issuer it gives no number. Tracking numbers stay as they are, so the courier still matches |
| **An order in two parcels was finished by the first** | Tags are the memory. The rule tags `order.deliveredTracking`. `order` asks for its own tags on the thread, adds the current message's, which aren't stored yet, and gives `order.allDelivered`. Two deliveries at once work too |
| A shop's marketing was labelled Shopping | `if order.isOrder is true`, as with `bill.isBill`. "Newsletters" leaves it in `inbox`, as the shop is in the contacts |
| Own text of "none" was carried out as `none`, but the check on failed modules missed it | One function says what a summary step means, for saving, carrying out and that check |
| One stored rule that makes no sense stopped every rule, for all mail | A rule that raises an error ends there, keeps what it had collected, and the next one runs. If it could have said `summariser=none`, the text is kept back |
| A step that isn't one was skipped, so a mistyped `if` would have made a rule match more | It is an error |
| An action that core couldn't carry out lost the message | None of the actions count, and core stores it in a thread of its own, in `inbox` |
| A repeat of a message ran every rule again | Core looks for it first, and again at commit |
| A newer date from the same rule didn't move a thread's day | The first rule to set a timer sets it, whoever set the last |
| A thread taken out of spam was still said to have a tag that had moved on | Only tags that lead to that thread count |
| A plugin was sent the whole message, with its ID | Its manifest lists the parts it wants, and that is all it gets |
| Two waits of an hour never set off a delay of 2 hours | Core keeps a clock, and the thread its due time |
| **The courier wrote first,** so its thread kept the tracking tag, and delivery never reached the order | A tag moves when a rule knew which thread the message belongs in. A reply that only quotes an order still doesn't move it |
| "How did we do?" added "Watch for order" again after delivery | "Order placed" is a rule of its own, for the first email only |
| Spam filed by the user still held the order's tag | A tag that leads to a thread in spam leads nowhere |
| An answer names every message before it, and `findThread` took the oldest, which a rule may have put in another thread | It starts from the newest that isn't in `spam` |
| A forged email could tag its thread, and catch the real mail later | Core drops tags for a sender who isn't verified, as it does joins |
| A rule that says `summariser=none` after a module that crashed let the text reach the AI | Core keeps the text back if a module failed that such a rule uses, even if a later rule gave text of the user's own |

### Where the handler knows more than intended

Two things, both general:

1. **Where a value came from.** It passes on `order.number` with the value, or `tagThread` couldn't know the key. It is
   the module's real name, whatever `as` says. Core also uses it to tell what an ID is the ID of, below.
2. **What was collected so far** goes with each call, so that `thread` and `message.thread` can be answered. The
   handler doesn't look inside.

**It no longer knows which group a rule is in,** as there are none. What a `stop` skipped is what is left of the iterator
that core gave it, so that needed nothing either.

### IDs that don't say their kind

IDs were once written with their kind, as `place:day`. Bare ones are easier to read, but **the kind was also a safety
check, so core now does that work.** [test_ids.py](tests/test_ids.py) tries each of these while the rules run:

- **A label and a place can have the same ID.** If a module gave the ID, core looks up its kind in that module's
  manifest. So a label called `trash` can't move a thread to trash. This needs nothing new of the handler, only that it
  passes on where a module's arguments came from, as it did for actions.
- **An ID that you picked** is looked for only among things of the kind its argument takes. If it isn't there, nothing
  happens. Core needs a list of the labels for that.
- **Text from a message is never an ID.** Nor is it the key of a tag, which must be written in the rule. That needs a
  check of its own, as the key is now plain text.

**One thing reads worse than before.** In the JSON, `{"id": "day"}` means nothing on its own.

## Still a danger, or not solved

- **An `if` that compares IDs of two kinds holds if they are the same,** such as a place and a label both called `trash`.
  Only the check on saving refuses it. The handler can't tell, and used to by accident.
- **A security alert isn't protected.** If a reply header or an order number puts it in the order's thread, delivery archives it
  unread. A rule that also asks `if thread.hasUnread is false` leaves the thread, but then most orders would stay too.
- **Anyone with the Orders label is trusted with the others' parcels.** A shop that quotes another's tracking number can finish that
  order, or draw the courier's later mail to its own thread. An order number can't be used this way. The mail is never
  lost, stays unread and is in every search. "You chose who has the label" seems enough.
- **A parcel delivered before the shop mentions it** is remembered on a thread of its own, so the order's next step stays
  open. A second parcel first heard of after the first is delivered brings the thread back, with no next step.
- **One shop held as two contacts** has two sets of order numbers. So does one whose contact is deleted and made again.
- **If "Suspect mail" or "Spam check" itself breaks,** the later rules run and the mail is in `inbox`, where you see it.
  Core never lets suspect mail join or tag a thread, whatever the rules do. Spam is treated like any other mail, so it
  could join a thread by a reply header. Each broken rule is logged with its ID.
- **A new order that arrives as a reply** to an earlier email starts a thread of its own, away from that email.
- **A pass before its failure** leaves "Fix the build" open for the user.

**A contact's `@shop.example` covers its subdomains,** as whoever owns a domain controls those. The most exact match wins:
the address, then its domain, then each one above. **The exception is a domain that gives names to others,** such as a
mail host. `@freemail.example` can't be a contact, and a host's name never covers a customer's. A made-up list of four
stands in for the Public Suffix List.

## One plugin for orders, or two?

`order` can read the couriers' mail too, or a separate `courier` plugin can. Both keep an order in one thread, from start
to delivered.

| | One plugin, [yours.json](rules/yours.json) | Two, [orders-two-plugins.json](rules/orders-two-plugins.json) |
| --- | --- | --- |
| Rules, steps | 3, 25 | 4, 32 |
| Labels on people | 1 | 2 |
| An order in two parcels | Waits for both | The first finishes it, as `courier` can't see the user's tags |
| Needs a key of the user's own | No | Yes, `key="my.parcel"`, and `taggedThread` to look it up |

**One plugin is simpler and does more,** and is the version to ship. **Both kinds of key still earn their place.** A module's own key
does nearly everything. The user's own is the only way to connect two plugins that don't know of each other. It costs a
small module and one argument, `tagThread value=order.tracking key="my.parcel"`, so it can wait until there are two such plugins.

A tag is a key and a value, and a thread can hold several values for one key. A rule can't write under a module's name:
the key comes from the reference, or is one that starts with `my.`.

## Not proven here

- **Real parsers.** These look for a few words. A real one will misread things.
- **Speed.** A module that times out is only one that raises an error. Each round of questions is another call.
- **The commit.** Whether the tags, answers and added messages fit in 100 items, and how often real mail runs rules again.
- **Cost,** above all of a plugin that runs again.

## Not built

[RULES.md](../../docs/design/architecture/RULES.md) and [MODULES.md](../../docs/design/architecture/MODULES.md) promise
more than this. **These are known gaps, left out as the spike needn't prove them:**

**Rules and events**

- Time zones, and choosing the hour that a day starts. Here it is 7 am, on one clock.
- The rules for what you save run at once here, and not in the background after a first commit. `message.suspect` and `automatic` are just given.
- Previews, making a rule from a message, rules over old mail, and undoing any of it.
- The limits of 200 rules for an account, and of 4 tags and 10 modules for a message. No commit is counted, so whether
  a move and what `thread.moved` does fit in one is only worked out in the spec.
- Which message a draft answers, the headers that say so, and the time to cancel a send.
- Really sending. A sent draft is only stored as yours. Nor is there a check that the draft is the one you saw, or a
  way to tell what you wrote from what you quoted: the draft just says.

**Actions**

- `joinThread`: the limit of 20 open messages in a thread, threads that were merged, and the exception that lets the same verified sender join
  a thread in spam. Here nothing joins one.
- Thread keys. `findThread` follows only the IDs a message refers to.
- `tagThread`: the limit of 50 tags on a thread.
- Deleting a label. So no rule is stopped by one, which counts as broken and not as off.
- `labelThread`: a label you took off by hand can come back, nothing stops a tenth, and a rule can't use `flagged`.
- `addMessage`: the 20 rules a thread remembers. Here it looks at every message.
- `finishMessages`: open messages you wrote or changed by hand.
- `moveThread`: saying you still want a thread, and
  [moves that cross a message](../../docs/design/architecture/ORGANISING.md#moving-a-thread-that-has-just-changed).
- Applying "Keep for 30 days" to what is in `trash` already.
- Telling you that the starting rules have changed since they were copied.
- `summariseThread`: only the choice for each message is kept. No summary is made, and nothing works out the thread's.
- Which rule decided each thing is kept for labels, timers and added messages only.

**Modules**

- Plugins as Lambdas: signing, the time and size limits, contract versions, `choice` values, `sendsTo` and `words`.
- `moduleOff` on a rule whose plugin is off, alarms, and resting one that keeps failing.
- Stand-ins such as `r1`. A plugin sees the real ID of a thread here.
- Keeping results after the commit. Here they last only while the message is being stored.
- Asking for the tags of only one thread for each message.

**Where the two differ**

- **Every answer is checked again at commit here.** The spec leaves out contacts, and threads that have gone to spam.
- Some questions have other names: `contact by email`, `soFar by message` and `thread by message.id` here,
  `contact by address` and `thread by key` there.

## Size

Lines of code, without blank lines, comments and docstrings:

| Handler | Modules | Exchange | Core | Check on saving | Printer |
| --- | --- | --- | --- | --- | --- |
| **67** | 184 | 95 | 637 | 227 | 37 |

**Core is the big part,** not the modules. Over a third of it decides what the actions come to, with every guarantee in it.
