# What a client needs from core

Everything the client designed in the [`jmail-web`](https://github.com/jarrod-lowe/jmail-web) mock-up does, and what in
core makes it work. **Check this list to see whether core is ready for a screen.** When the client's design changes, change
this first.

Nothing is built. **Designed** means another page says how. **Proposed** means it was missing, and is designed
[below](#what-was-missing). The last column is the goal in the [plan](../IMPLEMENTATION-PLAN.md).

## The list

| The client | Core gives | State | Goal |
| --- | --- | --- | --- |
| **Starting up** | | | |
| Logs in, and stays logged in | [Login](PROTOCOL.md#login) | Designed | 2, 10 |
| Opens with one call | `GET /v1/startup` | Designed | 1 to 3, 10 |
| Shows "26" on Sweep, "12" on Now | Totals for each place | [Proposed](#totals-for-each-place) | 10 |
| Shows its own words, and the types', in one language | `GET /v1/words` | Designed | 3 |
| Remembers its own settings on every device | [App settings](PROTOCOL.md#settings-for-each-app) | Designed | 10 |
| Shows a change made on another device, and works offline | `sync`, `threads:get`, live updates | Designed | 10 |
| Tells you on your phone | Push | [Proposed](#phone-notifications) | 13 |
| **Sweep** | | | |
| Lists what is new, with a summary | `GET /threads`, [summaries](README.md#background-work) | Designed | 3, 7 |
| Says whether it is a person, a shop or a machine, and folds together what belongs together | [`senderKind` and `about`](ORGANISING.md#who-sent-it-and-what-its-about) | Designed | 5 |
| Moves a thread, or a dozen, at once | `threads:modify` | Designed | 5 |
| Never hides a reply that came meanwhile | [`seen`](ORGANISING.md#moving-a-thread-that-has-just-changed) | Designed | 5 |
| Undoes a move | The opposite change | Designed | 5 |
| Leaves some for later and shows the next few | `leftAt` | [Proposed](#left-for-later) | 10 |
| **Now and Waiting** | | | |
| Lists each place, the day a thread comes back, and why it did | [The place's entry](ORGANISING.md#places) on the thread | Designed | 5, 6 |
| Asks "Still want this?" once | `at` and `keptAt`, on [the place's entry](ORGANISING.md#places) | Designed | 10 |
| Shows what is to be done, such as a next step, how many more there are, and marks one done | [`open`](ORGANISING.md#messages-to-be-done) on the thread, `messages:modify` | Designed | 11 |
| Shows what someone is asking you | The preview for now, and `ask` later | [Put off](#what-someone-is-asking) | Later |
| **A thread** | | | |
| Shows messages of any type, safely | `GET /threads/{id}`, [manifest](TYPE-CONTRACT.md#1-registration) | Designed | 4 |
| Shows pictures without downloading the originals | Small copies | [Proposed](#small-pictures) | 10 |
| Unsubscribes in one tap | An action | [Proposed](#unsubscribing) | 12 |
| Adds a note | `POST /messages` | Designed | 11 |
| Corrects or deletes a note, and undoes saving one | `PATCH /messages/{id}`, `messages:delete` | [Proposed](#changing-and-deleting-a-note) | 11 |
| **Labels and rules** | | | |
| Adds, takes off, makes and renames labels | `/labels`, `threads:modify` | Designed | 5 |
| Undoes deleting a label | `labels:restore` | [Proposed](#undoing-a-deleted-label) | 10 |
| Builds a rule from an email, with matches and near misses | [Rules](RULES.md#making-one) | Designed | 6 |
| Blocks a sender, or a whole domain | The label "Blocked" [on the person](ORGANISING.md#contacts), like any other. [The rule](RULES.md#trash-and-spam) does the rest. No call or button of its own. On taking it off, says that the person is still a contact, and so skips the spam check | Designed. **Not in the mock-up yet** | 6 |
| Leaves mail out of summaries, or gives it a summary of your own | [Summaries by rule](RULES.md#summaries) | Designed. **Not in the mock-up yet** | 7 |
| Archives, files or marks mail read by rule, and says which rule did it | [Your rules](RULES.md#when-your-rule-moves-a-thread) | Designed. **Not in the mock-up yet** | 6 |
| Sends messages like this one to a thread you pick | [Joining a thread](RULES.md#joining-a-thread) | Designed. **Not in the mock-up yet** | 6 |
| Archives a thread by rule after a delay, or brings it back on a date in the message, and says so on the card | [Days and delays](RULES.md#days-and-delays) | Designed. **Not in the mock-up yet** | 6 |
| Adds a next step or note by rule, or [finishes one](RULES.md#finishing-messages), and says which rule did | [Adding a message](RULES.md#adding-a-message) | Designed. **Not in the mock-up yet** | 11 |
| Shows the rules of each trigger in one list, all of which can be edited, moved, turned off and deleted, and apart from it those that always run after everything. Warns where a change could hide mail, lose it, keep it for ever or send it to the summary model. Shows one that jmail stopped, and why | [Order](RULES.md#order-and-stop), [turning a rule off](RULES.md#turning-a-rule-off), [starting rules](RULES.md#the-starting-rules) | Designed. **Not in the mock-up yet** | 6, 9 |
| Says when the starting rules have changed, shows yours beside the new one, and puts back one you deleted. An `important` one shows above every list of mail | [When starting rules change](RULES.md#when-starting-rules-change) | Designed. **Not in the mock-up yet** | 6 |
| Gives a rule a description, and says when no rule chose a message's thread | [The stored form](RULES.md#the-stored-form), [after everything](RULES.md#after-everything) | Designed. **Not in the mock-up yet** | 6 |
| Keeps contacts, with labels and whole domains | [Contacts](ORGANISING.md#contacts) | Designed. **Not in the mock-up yet** | 6 |
| Turns a plugin on, after showing what it sees and may ask | [Approving a plugin](MODULES.md#approving-a-plugin) | Designed. **Not in the mock-up yet** | Later |
| **Everything** | | | |
| Finds by words, meaning, place, label, person and date | `POST /search` | Designed | 6 |
| Scrolls anywhere in a long list | [Month totals](DATA-MODEL.md#any-position-in-a-big-inbox) | Designed | 5 |
| **Create** | | | |
| Offers the types you can create | [Startup](PROTOCOL.md#message-types) | Designed | 11, 12 |
| Chooses which of your addresses it is from | Your addresses | [Proposed](#your-own-addresses) | 10 |
| Finds people as you type | `GET /people?starting=` | [Proposed](#finding-people-as-you-type) | 12 |
| Keeps a draft, and throws it away | `/drafts` | Designed, but [deleting is proposed](#drafts) | 12 |
| Sends, and lets you change your mind | The `send` action | Designed, but [cancelling is proposed](#cancelling-a-send) | 12 |
| Says why a rule held a message, with "Go back" and, if every hold allows it, "Send anyway" | [When a message is held](#when-a-message-is-held) | Designed. **Not in the mock-up yet** | 12 |
| Attaches a file | `POST /uploads` | Designed | 12 |

## What was missing

All of this is **proposed**.

### Totals for each place

Startup gives the total and unread count of each place but archive, trash and spam. They are the sums of that place's
[month rows](DATA-MODEL.md#sync), read side by side, so there is nothing new to store or keep right. Archive is left out,
as it covers many years. A client then adjusts them from the changes it sees.

### Your own addresses

Startup gives, for each account, the addresses it holds: kind, value, the name to send as, whether it is the default,
and whether it can send. The row is `OWN`, written in the same transaction as the [directory
row](DATA-MODEL.md#directory-rows) that decides ownership. A `*@domain` is given as that, and the client may offer any
address in it. Sending [checks ownership again](EMAIL.md#sending-03).

A reply is from the address the message was sent to, which `deliveredTo` gives, and otherwise the default.

### Left for later

`threads:modify` can set `leftAt` on the [entry](ORGANISING.md#places) of a thread in `inbox`. The client shows threads without it first, then the rest, oldest
`leftAt` first. A move or a new incoming message clears it. Every device then agrees on what comes next.

### What someone is asking

**Put off until later** (the owner, 2026-12-27). Until then the client shows the preview. This is the idea to start from.

On a card kept for thinking about, the client shows the question itself, such as "Reply with a day that suits".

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
is never changed, and is deleted by the thread.

- **`PATCH /messages/{id}`** replaces its content, as a new version, and sets `editedAt`. It carries the `rev` it
  started from, so two devices can't overwrite each other: the second gets `conflict`.
- **`POST /messages:delete`** hides it at once, and `jobs` erases it after 30 days, as for trash. `POST /messages:restore`
  brings it back before then. Undoing a save is a delete.
- Deleting the only message in a thread puts the thread in `trash` instead.

### Undoing a deleted label

Deleting a label marks it `deleted` and stops its rules. Clients and search ignore it from then on, but **it still
counts towards a thread's limit of 9** until it is really gone, so restoring it always fits. **The job that takes
it off every thread and person waits a day**, and until then `POST /labels/{id}:restore` puts everything back,
because no thread or person has changed yet. A new label may take the name
meanwhile. The restored one then needs another, and the reply says so.

**Its rules run again too, but only those you hadn't [turned off](RULES.md#turning-a-rule-off) yourself.** Deleting the
label never changed their `enabled`. The client says which rules will stop before you delete one.

### Small pictures

A new Lambda, `pictures`, makes one copy of each JPEG, PNG, GIF and WebP image over 200 KB, at most 1,200 pixels a side.

- It has a role of its own that can only read and write files, as **it opens pictures from strangers.** It refuses any over
  50 million pixels before decoding, and runs in Go with no outside program.
- It saves the copy under the message's own prefix, so a purge removes it too.
- `files:link` takes `small: true`, and gives the original when there is no copy. A failure costs only speed.

### Drafts

- **`DELETE /drafts/{id}`** removes it, and its files with it. The client offers undo by holding the call back for
  a few seconds.
- **`PATCH` carries the `rev` it started from.** Someone may write on a phone and then a computer, and the older copy
  gets `conflict` rather than winning.
- `GET /threads/{id}` includes a thread's drafts, marked as such. A draft with no thread yet is in the `drafts` list.

### Cancelling a send

Once [no rule holds it](#when-a-message-is-held), `send` is first committed as `leaving`. Its event goes through a
queue with a **10-second delay**, and `jobs` then commits `requested`, which is what the type acts on.
`POST /messages/{id}/actions/send:cancel` commits `cancelled` if it is still `leaving`, and the message is a draft
again. Otherwise it gets `conflict`: it has gone.

Both commits depend on the state being `leaving`, so exactly one wins. One that stays so for over 5 minutes raises an
alarm.

### When a message is held

**[Rules](RULES.md#before-a-message-goes) run when the user presses Send, before the 10 seconds start** (the owner,
2026-12-29). If one holds the message, it stays a draft, and core answers `conflict` with `held`: for each hold, the
rule, its text and `allowSendAnyway`. The client shows the texts with "Go back" and, if all of them allow it, "Send
anyway". That sends the same draft again, with `sendAnyway`, and the rules run again. If one still holds it, the
client shows that in the same way. The rest is proposed:

- **`send` carries the draft's `rev`.** So what goes is what the user saw and the rules read. An older `rev` gets
  `conflict` without `held`.
- **Sending twice by mistake:** a repeat with the same `Idempotency-Key` gets the same answer and runs nothing. Two
  presses with different keys both depend on the draft still being a draft, so one goes. "Send anyway" has a key of
  its own.
- **Offline,** the client can't know whether a rule will hold it. So it says "Waiting to send", and the rules run when
  it is back online. It never sets `sendAnyway` for a draft that the user hasn't seen held.
- **The draft keeps its holds** until it is edited or sent. So every device shows "Not sent" on it, even if the one that
  sent it is closed. The client shows that above every list of mail, until the user opens it or goes back.
- **A client that doesn't know about holds** sees a `conflict` like any other: the message hasn't gone, and is still a
  draft. That is why it is an error, and not a success with a note.

### Finding people as you type

`GET /people?starting=` matches the start of any word in a name, or of an address, and returns up to 20. **People you have
written to come first**, most recent first, as every shop that ever emailed you is a person too. It reads rows
kept for this: `PF`, one for each word of a name and each address.

### Unsubscribing

An action of `jmail-email`, `unsubscribe`, offered on a message only when the sender supports the one-click standard
(RFC 8058) and `senderVerified` is `yes`. Otherwise the client shows the link, if there is one.

- `jmail-email` makes the request, as a browser can't: other sites don't allow it. **Two functions share the work,** so
  the one that contacts a stranger's site can't read mail. `unsubscribe-start` gets the event, which holds only IDs, reads
  that message and puts the address and the action's ID on a queue. `unsubscribe` takes them from there, makes the
  request and reports the result. It can call nothing else in core.
- **The address came from a stranger.** So: `https` only, public addresses only, checked after the name is looked up; no
  redirects; 5 seconds; and the reply is thrown away.
- It tells the sender that the address is real, so it happens only when the user taps.

### Phone notifications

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

**What it says is the user's choice** (the owner, 2026-12-27): the sender and subject, or only "New message". The app asks
when notifications are turned on, so there is no default to get wrong. This and the choices above are kept for each
device, as a shared tablet may need to say less than your own phone.

A notification passes through Apple, Google or Mozilla, outside Australia. Its content is encrypted so that only the
device can read it, but they see when one is sent. The app says so when it asks.

## Undecided

- **What an app someone else wrote may do.** Any app the operator adds can read all your mail today.
- **Deleting one email out of a thread,** rather than the whole thread.
