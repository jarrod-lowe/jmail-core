# What a client may want from core

What a UI may want to do, and the core call that supports it. **Any client may do all, some or none of it, in its own
way** (the owner, 2026-12-29). Nothing here says how something looks, what it is called, or when it is shown. [What core
says about clients](README.md#invariants) has the rule.

The list began with the [`jmail-web`](https://github.com/jarrod-lowe/jmail-web) mock-up, which is one such UI. **Check
it to see whether core is ready.** If a UI needs something that isn't here, add it here first.

**Built** means that core has all of it. Some of the others are partly built: the [plan](../IMPLEMENTATION-PLAN.md) says
what. **Designed** means another page says how. **Proposed** means it was missing, and is designed
[below](#what-was-missing). The last column is the goal in the plan.

## The list

| A client may want to | Core gives | State | Goal |
| --- | --- | --- | --- |
| **Start up** | | | |
| Find core, and how to log in, from one address | [`GET /v1/clients/{name}`](PROTOCOL.md#how-a-client-connects) | Designed | 10 |
| Log in, and stay logged in | [Login](PROTOCOL.md#login) | Designed | 2, 10 |
| Open with one call | `GET /v1/startup` | Designed | 1 to 3, 10 |
| Know how many threads each place has | `counts` in startup | [Built](#totals-for-each-place) | 10 |
| Have core's words, and the types', in one language | [`GET /v1/words`](PROTOCOL.md#languages) | Built | 3 |
| Keep its own settings on every device | [App settings](PROTOCOL.md#settings-for-each-app) | Designed | 10 |
| Follow changes made on another device, and work offline | `sync`, `threads:get`, live updates | Designed | 10 |
| Notify a person, only while the app is open | Live updates | [To settle](#phone-notifications) | 13 |
| **Sort new mail** | | | |
| List what is new, with a summary | `GET /threads`, [summaries](README.md#background-work) | Designed | 3, 7 |
| Tell a person from a shop or a machine, and what belongs together | [`senderKind` and `about`](ORGANISING.md#who-sent-it-and-what-its-about), on each message and thread | Built, for email from GitHub. Email gives its own guess of `senderKind` with the rest of 5.8 | 5 |
| Mark a thread seen or unseen | `seen` in `threads:modify`, with [`arrived`](ORGANISING.md#moving-a-thread-that-has-just-changed). [Which messages that marks](DATA-MODEL.md#read-state) | Built | 5 |
| Mark single messages seen or unseen, and leave the others alone | `messages:modify` | Built (5.6) | 5 |
| Move a thread, or many, in one call | `place` in `threads:modify` | Built, for up to 100 | 5 |
| Move a thread without hiding a reply that came meanwhile | [`arrived`](ORGANISING.md#moving-a-thread-that-has-just-changed) | Built | 5 |
| Undo a move | The opposite change, with the timer that the thread had, as [a move cancels it](RULES.md#moving-a-thread-cancels-its-timer), and with `seen` as false if it was unseen, as [a rule can mark it](RULES.md#after-a-thread-moves) (6.26) | Built | 5, 6 |
| Set, change or clear a thread's timer, alone or with a move | `timer` and `clearTimer` in `threads:modify`. [**A move without one cancels it**](RULES.md#moving-a-thread-cancels-its-timer) | Built (6.12), for any time since 6.20. [Rules](RULES.md#when-its-time-comes) bring it back (6.25) | 6 |
| Leave some for later | `leftAt` | [Proposed](#left-for-later) | 10 |
| **Keep track of threads** | | | |
| Know which places there are, and how to show them | `places` in startup, with [the words](PROTOCOL.md#languages) | Built | 5 |
| List a place, with when each thread comes back, and why one did | `timer` on the thread, and [the place's entry](ORGANISING.md#places) | Built | 5, 6 |
| Ask now and then whether a thread is still wanted | `at` and `keptAt`, on [the place's entry](ORGANISING.md#places) | Designed | 10 |
| Know what is to be done, such as a next step, and how many more there are, and mark one done | [`open`](ORGANISING.md#messages-to-be-done) on the thread, `messages:modify` | Designed | 11 |
| Know what someone is asking | The preview for now, and `ask` later | [Put off](#what-someone-is-asking) | Later |
| **Read a thread** | | | |
| Show messages of any type | `GET /threads/{id}`, [manifest](TYPE-CONTRACT.md#1-registration) | Designed | 4 |
| Show pictures without downloading the originals | Small copies | [Proposed](#small-pictures) | 10 |
| Unsubscribe | An action | [Proposed](#unsubscribing) | 12 |
| Add a note | `POST /messages` | Built (11.1) | 11 |
| Correct a note | `PATCH /messages/{id}` | [Built](#changing-and-deleting-a-note) (11.2) | 11 |
| Delete a note, and undo saving one | Move its thread to `trash`, if it is alone there. Otherwise [it stays](#changing-and-deleting-a-note) | Built | 5 |
| **Labels and rules** | | | |
| Put on, take off, make and rename labels | `/labels`, `threads:modify` | Built (5.5). `flagged` is one that every account has | 5 |
| Undo deleting a label | `labels:restore` | [Built](#undoing-a-deleted-label) (5.5, and 6.14 for rules) | 5, 10 |
| Build a rule from an email, with matches and near misses | [Rules](RULES.md#making-one) | Designed | 6 |
| Say what a change to a rule would do before it is saved, such as how many threads would be deleted | [`rules:preview`](RULES.md#making-one) | Designed | 6, 9 |
| Change how long mail stays in trash, spam or any other place | A rule, ["Keep for 30 days"](RULES.md#after-a-thread-moves) or one like it | Designed | 9 |
| Block a sender, or a whole domain | The label "Blocked" [on a contact](ORGANISING.md#contacts) with that address, like any other. [The rule](RULES.md#trash-and-spam) does the rest. A client finds the label by the one that the rule "Blocked senders" names, as it can have another name | Built (6.21). An account with its own copy of the rules from before has to [add the rule](RULES.md#when-starting-rules-change), which brings the label | 6 |
| Leave mail out of summaries, or give it a summary of the user's own | [Summaries by rule](RULES.md#summaries) | Designed | 7 |
| Archive, file or mark mail seen by rule, and know which rule did it | [Your rules](RULES.md#when-your-rule-moves-a-thread) | Built (6.14) | 6 |
| Send messages like one to a thread the user picks | [Joining a thread](RULES.md#joining-a-thread) | Designed | 6 |
| Archive a thread by rule after an hour, say, or bring it back on a date in the message, and know when | [Timers](RULES.md#timers) | Built (6.20), but for the date, which needs a module that reads it | 6 |
| Add a next step or note by rule, or [finish one](RULES.md#finishing-messages), and know which rule did | [Adding a message](RULES.md#adding-a-message) | Designed | 11 |
| List, edit, move, turn off and delete the rules of each trigger, and know which always run, and which jmail stopped and why | [Order](RULES.md#order-and-stop), [`enabled` and `problem`](RULES.md#turning-a-rule-off), [after everything](RULES.md#after-everything) | Built (6.14) for mail that arrives | 6, 9 |
| Know which starting rules are new or changed, take or keep each, and put one back | [`GET /v1/default-rules`](RULES.md#when-starting-rules-change), its version in startup, and `from` when a rule is added or changed | Built (6.23) | 6 |
| Give a rule a description, and know when no rule chose a message's thread | [The stored form](RULES.md#the-stored-form), [after everything](RULES.md#after-everything) | Designed | 6 |
| Keep contacts, with labels and whole domains, and find the one that an address belongs to | [`/contacts`, `contacts:find`](ORGANISING.md#contacts) | Built (6.21), and rules can go by them | 6 |
| Warn that strangers share a domain, before it is saved as a contact's | The client's own, as [core takes any domain](ORGANISING.md#a-contacts-addresses) | – | – |
| **Find** | | | |
| Find by words and meaning | [`POST /search`](PROTOCOL.md#search) | Built (6.6) | 6 |
| Find by place, label, person and date | [`POST /search`](PROTOCOL.md#search), with filters | Built for all but people (6.8), which are 6.9 | 6 |
| Show what matched in a message, and find an exact phrase | `POST /search` | To design (6.28) | 6 |
| Go anywhere in a long list | [Month totals](DATA-MODEL.md#any-position-in-a-big-inbox) | Designed | 5 |
| **Create** | | | |
| Know which types the user can create | [Startup](PROTOCOL.md#message-types) | Designed | 11, 12 |
| Choose which address it is from | Your addresses | [Proposed](#your-own-addresses) | 12 |
| Find people as the user types | `GET /people?starting=` | [Proposed](#finding-people-as-you-type) | 12 |
| Answer a message, and ask for it to go in a thread | `wantedThread` and `answers` on [the draft](#which-thread-a-message-of-yours-goes-in) | Designed, but part is proposed | 12 |
| Keep a draft, and throw it away | `/drafts` | Designed, but [deleting is proposed](#drafts) | 12 |
| Send, and cancel within a few seconds | The `send` action | Designed, but [cancelling is proposed](#cancelling-a-send) | 12 |
| Know why a rule held a message, whether sending it anyway may help, and do that | `held` and [`sendAnyway`](#when-a-message-is-held) | Designed | 12 |
| Attach a file | `POST /uploads` | Designed | 12 |

## What was missing

All of this is **proposed**, but for the totals, which core has.

### Totals for each place

Startup gives the total and unseen count of each place but archive, trash and spam, and of `unseen`, in `counts`. They are
the sums of that list's [month rows](DATA-MODEL.md#sync), read side by side, so there is nothing new to store or keep right.
Archive is left out, as it covers many years. Which are counted is `counted` in [core's own
labels](ORGANISING.md#places). Sync gives the changes, from which a client can keep them right.

### Your own addresses

**This waits for sending** (the owner, 2026-12-31), as nothing needs it before.

Startup gives, for each account, the addresses it holds: kind, value, the name to send as, whether it is the default,
and whether it can send. The row is `OWN`, written in the same transaction as the [directory
row](DATA-MODEL.md#directory-rows) that decides ownership. A `*@domain` is given as that, and any address in it can be
used. Sending [checks ownership again](EMAIL.md#sending-03).

A reply is from the address the message was sent to, which `deliveredTo` gives, and otherwise the default.

### Left for later

`threads:modify` can set `leftAt` on the [entry](ORGANISING.md#places) of a thread in `inbox`. A move or a new
incoming message clears it. It is the same on every device, so they can all agree on what comes next.

### What someone is asking

**Put off until later** (the owner, 2026-12-27). Until then there is the preview. The idea to start from is that a
thread gives the question itself, such as "Reply with a day that suits".

- The summary worker asks for it in the same call: `ask`, one short sentence, or nothing if nothing is asked.
- It is made only when the latest message is incoming and its `senderKind` is `person`, `organisation` or `unknown`. The
  user's own reply clears it.
- [The rules for summaries](README.md#background-work) hold: plain text, marked as written by AI, no links, and nothing
  acts on it.
- **To test first, as the summary spike didn't cover it:** how often Nano invents a question or misses one. That spends
  a little on Bedrock, so it needs the owner's approval.

### Changing and deleting a note

The same for any private message, such as a next step. Only for messages of a [type that only
saves](TYPE-CONTRACT.md#types-that-only-save), written by you or [by your rule](RULES.md#adding-a-message). Changing a rule's makes it yours. Mail that arrived
is never changed.

- **`PATCH /messages/{id}`** (11.2) replaces what it says, and sets `editedAt`. It carries the `version` of the content that it
  started from, so two devices can't overwrite each other: the second gets a 409 that names `/version`. That it carried a `rev`
  is **superseded**, as the version is the same after changes that don't touch the text, such as marking it seen.
- **Nothing else of it changes:** it keeps its time, its thread and its place, and the thread stays as seen as it was. If it is
  changed to what it says already, nothing changes, and there is no `editedAt`.
- **`canChange`** on a message says whether it can be changed.
- **The old wording's file stays** until the message is erased. Nothing shows it, and search finds only the new one.
- **A single message can't be removed** (the owner, 2027-01-02). You move its thread to `trash`, and only rules delete for good.
  So you can undo saving a note if it is alone in its thread, and otherwise only change what it says. This **supersedes**
  `POST /messages:delete`, which hid a message and had it erased after 30 days, and `POST /messages:restore`.

### Undoing a deleted label

Deleting a label marks it `deleted` and stops its rules. Clients and search ignore it from then on, but **it still
counts towards a thread's limit of 9** until it is really gone, so restoring it always fits. **The job that takes
it off every thread and contact waits a day**, and until then `POST /labels:restore` puts everything back,
because no thread or contact has changed yet. A new label may take the name
meanwhile. The restored one then needs another: the reply is a 409 that names `/name`, and the client asks for a name and
sends it with the same call.

**So far** (6.14) rules stop and run again like that, and there is no such job, which waits for 6.5 (the owner, 2026-12-31). Until then
restoring always works, however long ago the label was deleted.

**Its rules run again too, but only those you hadn't [turned off](RULES.md#turning-a-rule-off) yourself.** Deleting the
label never changed their `enabled`. The rules that use a label can be found from `GET /rules`.

### Small pictures

A new Lambda, `pictures`, makes one copy of each JPEG, PNG, GIF and WebP image over 200 KB, at most 1,200 pixels a side.

- It has a role of its own that can only read and write files under [`mail/`](DATA-MODEL.md#names-in-files), as
  **it opens pictures from strangers.** It refuses any over 50 million pixels before decoding, and runs in Go with no outside program.
- It saves the copy under the message's own prefix there, so a purge removes it too.
- `files:link` takes `small: true`, and gives the original when there is no copy. A failure costs only speed.

### Drafts

- **`DELETE /drafts/{id}`** removes it, and its files with it, at once. Core has no undo for this.
- **`PATCH` carries the `rev` it started from.** Someone may write on a phone and then a computer, and the older copy
  gets `conflict` rather than winning.
- **A draft is in no thread yet, and may ask for one.** `GET /threads/{id}` includes the drafts that ask for it,
  marked as such. `GET /drafts` lists them all.

### Which thread a message of yours goes in

**The call asks for a thread, and [the rules](RULES.md#after-you-save-or-send) decide** (the owner, 2026-12-29). The
rest is proposed:

- **`POST /drafts` and `POST /messages` take `wantedThread`,** which may be left out. A draft keeps it, and `PATCH` can
  change it.
- **A draft can also have `answers`,** the message it answers. [The type](EMAIL.md#sending-03) makes the headers that
  tell the recipient's program so, and they are the same whatever thread the message ends up in. If that message is
  deleted for good first, there are none.
- **The answer to `POST /messages` has the thread that it is in,** as a list shows it (the owner, 2027-01-02). That may not be the one
  it asked for, as the rules decide, and that one may be gone. That the answer doesn't say which is **superseded**.
- **The answer to `send` can't say which thread it will be in,** as the rules run later. The message can be read
  by its ID, with `wantedThread`, and `GET /threads/{id}` gives it with the drafts. Sync brings the thread. A client may
  do as it likes meanwhile. So a second message for the same new thread has to wait for that.
- **An answer to it finds its thread,** wherever a rule put it. The type reports the Message-ID it was sent with, and
  core points that [key](TYPE-CONTRACT.md#how-core-finds-the-thread) at the thread, where `findThread` looks.

### Cancelling a send

Once [no rule holds it](#when-a-message-is-held), `send` is first committed as `leaving`. Its event goes through a
queue with a **10-second delay**. Then `jobs` runs [the `message.saved` rules](RULES.md#after-you-save-or-send), and
one commit puts the message in its thread and makes the send `requested`, which is what the type acts on (proposed).
`POST /messages/{id}/actions/send:cancel` commits `cancelled` if it is still `leaving`, and the message is a draft
again. Otherwise it gets `conflict`: it has gone.

Both commits depend on the state being `leaving`, so exactly one wins. One that stays so for over 5 minutes raises an
alarm.

- **A crash before that commit** leaves it `leaving`, and `jobs` tries again. **After it,** the commit's own event
  reaches the type, and can't be [forgotten](README.md#background-work). The type [never sends
  twice](TYPE-CONTRACT.md#4-actions-and-reports).
- **If the type can't send it,** the message is in its thread, with the state `failed`, or `unknown` if nobody can tell.

### When a message is held

**[Rules](RULES.md#before-a-message-goes) run when `send` is called, before the 10 seconds start** (the owner,
2026-12-29). If one holds the message, it stays a draft, and core answers `conflict` with `held`: for each hold, the
rule, its text and `allowSendAnyway`. A client may send the same draft again with `sendAnyway`, and the rules run
again. If one still holds it, the answer is the same kind. The rest is proposed:

- **`send` carries the draft's `rev`.** So what goes is what the client held and the rules read. An older `rev` gets
  `conflict` without `held`.
- **Sending twice by mistake:** a repeat with the same `Idempotency-Key` gets the same answer and runs nothing. Two
  with different keys both depend on the draft still being a draft, so one goes. Sending it anyway needs a new key.
- **`sendAnyway` may come with any send, the first one too.** It is for the draft at that `rev`. Core doesn't ask
  whether anybody has seen a hold, as that is the client's affair.
- **The rules run only when the call reaches core.** So a client that was offline may get `held` long after the user
  pressed Send.
- **The draft keeps its holds** until it is edited or sent. So every device gets them by sync, even if the one that
  sent it is closed. Core tells nobody in any other way, and sends no notification.
- **A client that doesn't know about holds** sees a `conflict` like any other: the message hasn't gone, and is still a
  draft. That is why it is an error, and not a success with a note.

### Finding people as you type

`GET /people?starting=` matches the start of any word in a name, or of an address, and returns up to 20. **People you have
written to come first**, most recent first, as every shop that ever emailed you is a person too. It reads rows
kept for this: `PF`, one for each word of a name and each address. These aren't only your [contacts](ORGANISING.md#contacts), and
the name `people` is [to change](../IMPLEMENTATION-PLAN.md) (6.9).

### Unsubscribing

An action of `jmail-email`, `unsubscribe`, which a message has only when the sender supports the one-click standard
(RFC 8058) and `senderVerified` is `yes`. Otherwise core gives only the link, if there is one.

- `jmail-email` makes the request, as a browser can't: other sites don't allow it. **Two functions share the work,** so
  the one that contacts a stranger's site can't read mail. `unsubscribe-start` gets the event, which holds only IDs, reads
  that message and puts the address and the action's ID on a queue. `unsubscribe` takes them from there, makes the
  request and reports the result. It can call nothing else in core.
- **The address came from a stranger.** So: `https` only, public addresses only, checked after the name is looked up; no
  redirects; 5 seconds; and the reply is thrown away.
- It tells the sender that the address is real. So nothing in core does it unless a client calls the action, and no
  rule can.

### Phone notifications

**Notifications come only while the app is open** (the owner, 2026-12-31), and the app shows them itself when [a live
update](PROTOCOL.md#live-updates) comes. **So the push service, the `notify` Lambda, `/devices` and the signing key below
are superseded.** The rules still say what to notify about. The rest is settled when
[goal 13](../IMPLEMENTATION-PLAN.md#goal-13-notifications) starts.

A new Lambda, `notify`, listens to the bus and uses Web Push. The [starting rules](RULES.md#the-starting-rules)
"Notify" and "Notify when it's back" say which messages and threads count, and [others](RULES.md#actions) can say
otherwise. The Lambda follows what is stored on the message.

- **`PUT` and `DELETE /devices/{id}`** add and remove one. Logging out removes it, and so does a push service that says it
  has gone.
- The user chooses **nothing, people only, or everything**, and whether threads that come back count. "People only"
  leaves out `bulk` and `notification`, so a wrong guess can cost a notification but never the message.
- One is sent at most once for each message, and not for spam, for anything already read, or for what [a rule of yours
  filed](RULES.md#when-your-rule-moves-a-thread) anywhere but `inbox` or `now`, unless a rule says `notify`.
- The key that signs them is a secret in SSM, and [can be changed](../CONCEPT.md#files-and-attachments) without every device
  signing up again on the same day.

**What it says is the user's choice** (the owner, 2026-12-27): the sender and subject, or nothing about the message.
`PUT /devices/{id}` must say which, and is refused without it, so there is no default to get wrong. This and the
choices above are kept for each device, as a shared tablet may need to say less than your own phone.

A notification passes through Apple, Google or Mozilla, outside Australia. Its content is encrypted so that only the
device can read it, but they see when one is sent. Core doesn't tell the user that.

## Undecided

- **What an app someone else wrote may do.** Any app the operator adds can read all your mail today.
- **Deleting one email out of a thread,** rather than the whole thread.
