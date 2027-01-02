# Modules

What a [rule's](RULES.md) `run` calls. **A module gets only the arguments that the rule gives it** (the owner,
2026-12-29), may ask core two kinds of
question, and gives back named values.

**Modules are plugins that can be added** (the owner, 2026-12-28). Core has some built in, each message type brings
one, and later other repos can too. The rule handler can't tell them apart. The details here are proposed, and [a
spike](../../../spikes/rules/README.md) has run them, in memory only.

| | Whose | Runs in | Examples |
| --- | --- | --- | --- |
| **Built in** | Core's | Core | `message`, `contacts`, `findThread`, `thread`, [`github`](#github) |
| **A type's own** | The type's repo | The type, before it calls core. [Its values come with the message](#a-message-types-own) | `email` |
| **A plugin** | Its own repo, later | Its own Lambda, called by core | `order`, `build`, `bill`, `spam` |

**No module is ever code that a user uploads.**

**So far** (5.3) `message` gives `suspect`, `automatic`, `thread` and, since 5.8, `senderKind`. `findThread` gives all
that it has below, and `thread` only `place`. They are functions in core, and read what they need with the commit, so
that it checks what they read. [`github`](#github) gives all that it has below (5.8). The [questions and
answers](#a-call-and-its-reply) wait for step 6.22, the first that needs them (the owner, 2026-12-31). That [keeping
results](#keeping-results) waits for it too is **superseded**, as `github` needs that (5.8).

## The registry

**One list in core says which modules there are, each with [its manifest](#the-manifest)** (the owner, 2026-12-31). The same
manifest is used to check a rule when it is saved, and to find the module when the rule runs. So the two can't differ. That
each has a table of its own is **superseded**. [The engine](RULES.md) knows nothing of the list: core gives it a function
that runs a module by name.

- **`internal/kernel/modules` has the list.** A module that is wrong fails a test, and not a delivery: a name that two have
  or that is taken, a kind that there isn't, or no code.
- **`internal/kernel/modules/manifest` has the form of a manifest,** and needs nothing else of core's.
- **`message`, `findThread` and `thread` have their manifests in the list, and their code in `internal/kernel/intake`,** as
  they read with the commit.
- **A module that only works on what it is given has a package of its own** beside `manifest`, as `github` has. It needs none
  of core's storage. Core gives it the parts that its manifest [`reads`](#the-manifest), and [keeps what it
  gave](#keeping-results).
- **Clients get it too,** with names and explanations in [`GET /v1/rule-parts`](RULES.md#what-a-rule-can-be-made-of) (6.27). Those of
  core's own modules are in `internal/kernel/ownrules/parts.json`, and a test fails if one is missing. An entry there, and one in the
  list of [an event](RULES.md#what-a-rule-can-be-made-of), are all that a new module needs besides its own code.
- **Each type of message that registered with variables [is one more](#a-message-types-own)** (6.13), after core's own. Its manifest
  is read from the table with the request. So the list in the code has none of them.
- **A module in another repo is for later.** It will send the same manifest, as [below](#the-manifest), and its entry will
  call its Lambda.

## Built-in modules

| Module | Takes | Gives |
| --- | --- | --- |
| `message` | `message` | What every message has: `type`, `subject`, `text`, [`senderKind`](ORGANISING.md#who-sent-it-and-what-its-about), which is `unknown` if nothing says, `hasFile`, `arrived` (a date), `incoming`, whether it came to you and isn't one of yours, [`suspect` and `automatic`](TYPE-CONTRACT.md#variables), and `canSummarise`, which [its type says](TYPE-CONTRACT.md#1-registration). **`from` and [`domains`](#the-senders-domains) only if the sender is verified.** `claimedFrom` and `claimedDomains` whoever sent it. [`to` and `toCount`](#who-a-message-is-to). `thread`, the ID of the thread it is in, missing until a rule has joined it to one. [`joinThread`](RULES.md#joining-a-thread) changes it. For one of yours, `wantedThread`, [the thread it asks for](RULES.md#after-you-save-or-send), even if that is gone by now. [Before a message goes](RULES.md#before-a-message-goes), it has no sender, `text` is only what you wrote, and there are `sendAnyway` and `held` |
| [`contacts`](#contacts) (6.21) | `address`, one or a list of them | `id`, `count`, and `labels`, those on the [contact](ORGANISING.md#contacts) it belongs to. [With a list](#who-a-message-is-to), for all of them together |
| `findThread` | `message` | The best thread for the message: `thread`, where [the message's keys](TYPE-CONTRACT.md#how-core-finds-the-thread) lead, or a new one. `youWrote`, if that thread holds a message you sent. `inSpam`, only with a new one: the thread in `spam` that they lead to, if they do |
| `thread` | `thread` | [That thread](#looking-at-a-thread) as things stand now: `id`, its ID, to compare with that of one you picked; `isNew`; `place`, missing until a new one is given one; `labels`, those on it; `hasUnread`, whether anything in it is [unread](DATA-MODEL.md#read-state), and `hasOpen`, whether anything is still [to be done](ORGANISING.md#messages-to-be-done), this message aside; `onlyFrom`, the address that [all its incoming mail](DATA-MODEL.md#trash-spam-and-new-mail) is from, if that is one, is verified, is of the same kind as this message's, and doesn't differ from that in capitals alone; and `timer`, which is `true` if it has [a timer](RULES.md#timers), and missing if not or [once a rule has moved it](RULES.md#moving-a-thread-cancels-its-timer) (6.20). [What is in that](#timer) has a module of its own |
| [`timer`](#timer) (6.20) | `thread` | That thread's [timer](RULES.md#timers): `at`, `by`, and each value that it was given, under its own name |
| [`times`](#times) (6.20) | `from`, a moment, `timeZone`, and perhaps `plusDays`, `plusHours` and `atHour` | `time`, the moment that comes to |
| [`account`](#account) (6.20) | – | `timeZone` and `dayStartsAt` |
| `taggedThread`, later | `key`, a [tag of your own](RULES.md#tags), and `value` | `thread` |

- **They work as a plugin does,** with the same manifest and checks. But they are core's own code, and may ask it more.
- **`message` and `thread` give things as they are now,** with what earlier rules decided, the `senderKind` too. "No
  thread yet" needs to know whether a rule has joined the message, and "Notify" where the thread will be. In one rule, a
  value stays as its `run` found it. To see what a step below changed, `run` it again.
- **For a message of yours, `findThread` gives a new thread.** Core doesn't look one up by its keys.

| [`github`](#github) (5.8) | `message` | What an email from GitHub says: `kind`, `result`, `repo`, `workflow`, `branch` and `about` |

### Contacts

**`run contacts` gives what you have on an address:** the labels of the [contact](ORGANISING.md#contacts) that it belongs to, by [the
closest match](ORGANISING.md#a-contacts-addresses) (6.21). With a list of addresses, it answers for [all of them
together](#who-a-message-is-to).

| | Says |
| --- | --- |
| `labels` | Every label that any of the contacts has, each once. Empty, and not missing, if none was found |
| `count` | How many different contacts were found |
| `id` | The contact, if exactly one was found |

- **With an address that is missing, all three are missing,** as for any module. So `address=message.from` finds nothing for a
  sender who isn't verified, and `message.claimedFrom` is for a rule that is safer done than not.
- **Every event's rules can use it,** as `thread.onlyFrom` is an address too.
- **A rule has only the text of an address,** so it is looked for as an `email`, which is the only kind there is.
- **The [commit](DATA-MODEL.md#commits) doesn't check what it read.** If a contact changes at the same moment, the message is stored
  as though it had come just before that.

### GitHub

**The module `github` knows what GitHub's emails look like, and nothing else in core does** (the owner, 2026-12-31). It doesn't
ask who sent the message, so a rule has to: the starting rule ["GitHub"](RULES.md#the-starting-rules) runs it for what is
surely from `notifications@github.com`. **Any value that isn't sure is missing.**

| Value | Is |
| --- | --- |
| `kind` | `build`, `pullRequest` or `issue` |
| `result` | Of a build, `failed`, `cancelled` or `failedAtStartup`. Of the others, `merged` or `closed` |
| `repo` | Such as `ana/site` |
| `workflow`, `branch` | Of a build. One for a pull request has no `branch`, as the email doesn't say it |
| `about` | [What it is about](ORGANISING.md#who-sent-it-and-what-its-about), for `setMessage` |

- **A build is about that workflow on that branch,** or for that pull request, which it knows only by its title. So if the title
  changes, it is about something else. Another attempt is about the same thing.
- **A pull request or an issue is about its number,** whatever its title is by now.
- **`about.state` is `bad` for a build that failed,** at startup too, `good` for a pull request that was merged, and `none` for
  anything else. `about.says` has GitHub's own words, such as "Failed" or "Closed as not planned".
- **Both a workflow and a branch can have " - " in them,** which is what the subject has between them. The first line of the text
  says where the workflow ends. If it doesn't, and there are two ways, both are missing.
- **Only `repo` is given for a build that worked, a discussion or a security alert.** A pull request that somebody asks you to
  review is only a pull request, as nothing here says `waiting`.
- **A stranger can write a title, a comment, or the name of a branch.** So a link is always made from what GitHub itself puts at
  the two ends of the subject, or is that to a run in the same repository, less all that GitHub adds to it. What a comment says
  is never a `result`.

### Timer

**`run timer` gives what is in a thread's timer** (the owner, 2027-01-02): `at`, when it comes; `by`, who set it, as `you` or `rule:`
and the rule's ID, like [`trigger.movedBy`](RULES.md#order-and-stop); and all that whoever set it gave it, under the same names. So
`setTimer … what="newsletter"` is later `timer.what`.

- **With no timer, it gives nothing.** What is there is as [the rules above have left it](RULES.md#moving-a-thread-cancels-its-timer),
  but [when its time comes](RULES.md#when-its-time-comes) it is the one that came.
- **Any name can be asked for,** as the module's manifest can't know them. One that isn't there is missing.
- **It looks at a thread like `thread` does,** so the same [limits](#looking-at-a-thread) hold.

### Times

**`run times` works out a moment from another,** so that this is the one place that knows of days, hours and time zones (the owner,
2027-01-02). It starts at `from`, and then, in this order:

| | Does | Can be |
| --- | --- | --- |
| `plusDays` | Goes that many days on, to the same time by the clock | A whole number. One less than 0 goes back |
| `plusHours` | Goes that many hours on | The same |
| `atHour` | Goes to the start of that hour, on the day that it is by then | 0 to 23 |

- **`timeZone` has to be given,** by a name such as `Pacific/Auckland`, as the days are those of that zone. The module asks nobody,
  not even for the account's own.
- **A day is a day also when the clocks change,** and not 24 hours. An hour that the clock skips that day is the one after it.
- **If anything isn't as it should be, it gives nothing,** and so a `setTimer` with it is skipped.
- **This replaces the module `dates`,** which was designed and never built. What that had to [limit a stranger's
  date](RULES.md#timers) comes with the first module that reads one from a message.

### Account

**`run account` gives what the account prefers:** `timeZone`, and `dayStartsAt`, [the hour when a day
starts](ORGANISING.md#when-a-day-starts) (the owner, 2027-01-02). They are the same for every account, until there are settings.
[Startup](PROTOCOL.md#calls) gives clients the same two, and nothing else in core has them.

### Looking at a thread

**`run thread` takes any thread the rule has:** `trigger.thread`, `message.thread`, `findThread.thread`,
`message.wantedThread`, one you picked, or one that a module gave. So a rule can look at a thread before the message
joins it:

```text
run order message=trigger.message issuer=contacts.id
run thread thread=order.thread
if thread.place is archive
```

- **It is the thread as the rules above have left it,** if it is the one they acted on.
- **`labels` is without its place,** which has a value of its own. With no labels it is an empty list, and not missing.
- **`hasUnread` counts the message itself in one case:** when [a move runs the rules again](ORGANISING.md#moving-a-thread-that-has-just-changed)
  for messages that somebody hadn't seen. So a rule that archives only a thread with nothing unread can't hide them.
- **A message can look at 2 threads besides its own,** as [the commit](DATA-MODEL.md#commits) checks that each is still
  as it was. Those whose tags a module read count. A third [fails](#when-a-module-fails), and is logged. It counts a thread
  that isn't there too.
- **The one that `findThread` found doesn't count** (6.18). So a rule can't stop "Join" from finding a thread by looking at
  others first. That it counted is **superseded**.
- **When a move runs the rules again, the 2 are for all its messages together,** as they share a commit.
- **A `joinThread` that can't join takes no room in the commit,** so any number of rules can name threads that are gone.
- **A stranger can choose which thread `findThread.thread` is,** with a forged reply header, if they know the ID of a
  message in it. The same goes for `findThread.inSpam`. So they can decide whether an `if` on it holds for their own message, and a label on the thread is no
  check of [who sent it](RULES.md#joining-a-thread). Looking changes nothing in that thread, and tells them nothing.

### The sender's domains

**`message.domains` is a list: the domain of the sender's address, and each one above it that has the same owner** (the
owner, 2026-12-31). So for mail from `mail.shop.example`, `if message.domains contains "shop.example"` holds, and also with
`"mail.shop.example"`. It never has an ending such as `co.nz`, under which others have names.

- **[The type supplies them](TYPE-CONTRACT.md#the-envelope).** If it gave none, `domains` is missing, and so neither
  `contains` nor `containsNot` holds.
- **`claimedDomains` is the same for `claimedFrom`.** If a message says that it is from several addresses, both are of the
  first, and `from` and `domains` are missing.

### Who a message is to

**`message.to` is a list of every address the message goes to, in To, Cc and Bcc, each once. `message.toCount` is how
many** (proposed). They mean the same for every trigger, as in `if message.to contains "everyone@club.example"` or
`if message.toCount atLeast 10`. `contains` matches whole addresses, and `endsWith "@club.example"` any at that domain.

- **For mail that arrives, they are what its headers say.** A stranger can write anything there. Your own address is
  missing if you got it by Bcc or through a mailing list, so they can't say whether mail was sent to you.
- **Both are missing when [a move runs the rules again](ORGANISING.md#moving-a-thread-that-has-just-changed) for a message
  to more people than its row holds,** about 100. An exception that goes by a part of them could hide the message.
- **`run contacts address=message.to` looks them all up,** as `address` takes one address or a list. So a rule can find
  that you are about to [write to somebody you blocked](RULES.md#before-a-message-goes).

**With a list, `contacts` answers for all of them together.** `count` is how many contacts were found, so
`contacts.count is 0` means none of them is known. `labels` has every label that any of them has, so
`contains lb_family` means at least one is Family, and `containsNot` that none is. `id` is there only when exactly one
was found.

**100 people take a few DynamoDB calls,** of up to 100 small reads each, for far less than a cent: one for each address, and one
for each of [its domains](ORGANISING.md#a-contacts-addresses). Not timed yet. The
limit is the envelope's own [1,000 addresses](TYPE-CONTRACT.md#the-envelope). In the kept result a list is only a
hash, so that it fits (proposed).

## The manifest

```json
{
  "module": "order",
  "contractVersion": 1,
  "version": 3,
  "args": [
    { "key": "message", "kind": "message", "reads": ["type", "subject", "text"], "needed": true },
    { "key": "issuer", "kind": "text", "needed": true }
  ],
  "variables": [
    { "key": "isOrder", "kind": "yesNo" },
    { "key": "number", "kind": "text" },
    { "key": "status", "kind": "choice", "values": ["placed", "dispatched", "delivered"] },
    { "key": "thread", "kind": "thread" }
  ],
  "call": "arn:aws:lambda:ap-southeast-2:…:function:jmail-order-prod-module",
  "words": { "en": { "name": "Orders", "about": "Finds order and tracking numbers", "variable.status.placed": "Placed" } }
}
```

| Field | Says |
| --- | --- |
| `module` | Its name, which goes in front of its values. **Modules and types share one list of names,** and one already taken is refused. So are `my`, `trigger`, `joinThread`, and any that starts `my-` |
| `version` | Goes up when its answers might change |
| `args` | All that it gets. A rule may pass any value of the right kind. **A `message` or a `thread` lists in `reads` the parts it wants,** of what [`message` or `thread`](#built-in-modules) gives, and core sends only those. **One more can be asked for, `html`** (5.8): what a client can show, if the message has it. `message` gives rules no such value. A file is too big for a call. One with `"needed": true` must be in the rule, or it can't be saved. **If its value is missing when the rule runs, the module isn't called and gives nothing,** which isn't a failure. Any other is then left out |
| `variables` | What it gives, at most 20. The same entries as [a type's](TYPE-CONTRACT.md#variables). Kinds are in [RULES.md](RULES.md#values) |
| `call` | How core reaches it. Not for a type |
| `words` | As for [a type](TYPE-CONTRACT.md#words-and-languages) |

**So far** (5.8) core's own modules have `module`, `contractVersion`, `version`, `args` and `variables`, and:

- **`call` and `words` are left out,** as nothing uses them yet. A module of another repo will need `words` for [`GET
  /v1/rule-parts`](RULES.md#what-a-rule-can-be-made-of).
- **`reads` is there for a module that gets no more than those parts of the message,** as `github` does. They can be `subject`,
  `text`, which is without quotes and signatures, and `html`. The three that work inside core have none. Core has read the
  message's `content.json` by then, to check it, so this reads nothing more. That `reads` is left out is **superseded**.
- **Every one of the `args` has to be needed.** The engine doesn't call a module if the value for any of them is missing, so
  one that is then left out can't be had yet.
- **The kinds are** `message`, `thread`, `place`, `labels`, `text`, `texts`, `number`, `yesNo`, `choice`, `about` and `moment`. An address is a
  `text` until something needs to tell them apart. An argument can also be an `addressOrList`, which is one address or a list of
  them, as [`contacts`](#contacts) takes (6.21).
- **A `choice` lists its `values`.** A rule can use it where another choice goes if that one has all of them, such as in
  `setMessage`.
- **An `about` is [what a message is about](ORGANISING.md#who-sent-it-and-what-its-about),** in one value with all its parts. Only a
  module can give one. A rule can pass it on, and compare it only with `exists` and `missing`.
- **A name is a small letter and then up to 39 letters, digits or `-`,** as the API takes it. A `key` is the same without `-`.
- **A type can't register with the name of a module of core's,** nor with `my`, `trigger`, `joinThread`, or one that starts `my-`
  (6.13). That nothing checks it is **superseded**. If core gets a module later with the name of a type that is there, core's
  counts, and the type's values can't be had until it has another name.

**There is one way to register anything.** (Only types can so far.) A type's manifest has these fields and more, and is
sent, checked and kept [in the same way](TYPE-CONTRACT.md#1-registration). A plugin has a small function that only
registers, on a schedule. It sends the manifest to `/sys/v1/modules/<name>/manifest`, IAM-signed. If core refuses it,
the last good one stays in use.

## A message type's own

**`run email message=trigger.message` gives what the type found when it read the message.** Its values come in the
[envelope](TYPE-CONTRACT.md#the-envelope), so core doesn't call it again:

- **It takes only `message`,** asks no questions and has no `call`. It gives no `thread`: the keys it supplies are for
  `findThread`.
- **On a message of another type it gives nothing.** Nor does it if no type with that name is there any more. Such a rule stays
  as it is, and goes on with the value missing.
- **It gives what was stored with the message,** so it is the same when [a move runs the rules
  again](ORGANISING.md#moving-a-thread-that-has-just-changed). `suspect` and `automatic` aren't among it, as `message` gives those.
- **Built in 6.13,** for the kinds `text`, `choice`, `yesNo` and `number`. A type with no variables brings no module.
- A rule can [tag](RULES.md#tags) with one, but nothing can look that tag up. So a type that wants more than this adds
  a plugin beside itself.

## A call and its reply

Core calls the module with all it will ever get. **The reply is either questions or a result.** With questions, core
answers them and calls again, with every answer so far. The module keeps nothing in between.

```json
{ "contractVersion": 1, "call": "c_81",
  "args": { "message": { "type": { "id": "email" }, "subject": "Order 1001 is on its way",
                         "text": "Tracking TRK-A1." },
            "issuer": "ct_shop" },
  "answers": [] }
```

```json
{ "questions": [
    { "find": "thread", "by": "order.number", "is": "ct_shop/1001" },
    { "find": "thread", "by": "order.tracking", "is": "TRK-A1" } ] }
```

The same call again, now with these `answers`:

```json
[ { "find": "thread", "by": "order.number", "is": "ct_shop/1001",
    "answer": { "thread": { "id": "r1" }, "isNew": false } },
  { "find": "thread", "by": "order.tracking", "is": "TRK-A1",
    "answer": { "thread": { "id": "r2" }, "isNew": true } } ]
```

```json
{ "result": { "isOrder": true, "number": "ct_shop/1001", "status": "dispatched", "thread": { "id": "r1" } } }
```

- **What is sent is the rule's arguments,** with a message or a thread cut to the parts that the manifest lists. So a
  new version can want one more part, and no rule changes.
- **A value that isn't there is left out.** It is not empty text.
- **Core checks the whole result:** each value is in the manifest and of its kind. If anything is wrong, none of it is
  used.
- **A value should say who it belongs to, if it isn't unique.** Two shops both have an order 1001. So `order` puts the
  contact's ID, passed as `issuer`, in the value. Only the module can know that a number isn't unique.
- Unknown fields are ignored, and core accepts versions N and N−1 of the contract, as for [a
  type](TYPE-CONTRACT.md#compatibility).

### Questions

**Every plugin may ask the same two, with nothing to approve** (the owner, 2026-12-29). Any other makes it fail. Each
is an exact match, so a plugin can't search or look around.

| Question | Answer |
| --- | --- |
| `thread by <module>.<value>` | The thread with that [tag](RULES.md#tags) and whether it is new. **There always is one:** if none has the tag, a reference to a new one |
| `tags by <module>.<value>` | The values a thread has for that key. Only of a thread it was just given, and only one thread for each message |

**`<module>` is its own name,** which keeps two plugins' tags apart. `<value>` is one that its manifest lists.

**Tags can then be a module's memory.** Rules tag the thread with each tracking number, and with each one delivered.
By asking for both, `order` can tell that the last of two parcels has come, and nothing has to count.

Nothing here is about people, as a rule can pass on what `contacts` gave.

### References

**A thread, place, label or message type in a result must be one the module was given,** in the message, its arguments
or an answer. Any other refuses the whole result. So a module can choose between threads that core found, and can never
name one.

- **All are written `{ "id": … }`,** as [a constant in a rule](RULES.md#the-stored-form) is. Core checks each against
  the kind its manifest says, as a label and a place could share an ID. Text is refused there, so text from a message
  is never an ID.
- **A plugin gets only a stand-in,** such as `r1`, good for that call. Real thread IDs stay in core. A message type or a
  place is sent by its own ID.

### Limits

- **Two rounds of questions,** so three calls at most. A message's [4 tags](RULES.md#checks-when-saving) count what is
  asked about by every module.
- **2 seconds in all for one message,** for every plugin and every round, runs again included. After that each counts as
  failed.
- 1 MB a call, 4 KB a result, and 10 different modules a message. `text` is cut to 200 KB, and so is `html`.

## When a module fails

A crash, a time-out, a result that doesn't fit, a question that isn't one of the two, a plugin that isn't there or [is
off](#turning-a-plugin-off): all are the same. **It gives no values, the rule goes on, and the message is stored and
shown.** [RULES.md](RULES.md#when-something-fails) says what the rules make of that.

- **It isn't tried again for that message,** even if an answer it was given has changed since. The failure is kept with
  the results.
- **An alarm goes off for a plugin that keeps failing,** and core stops calling it for 10 minutes, so that it doesn't
  cost every message 2 seconds.

## Keeping results

**A module runs once for a message, and what it gave is kept** (the owner, 2026-12-27). A later `run` with the same
arguments, in any rule, uses that. A message or thread is the same if the parts it sends are. In `time.comes` and
`thread.moved`, what it gave is kept only for that run of the list.

- **What it was asked and told is kept with the result.** If the rules run again, as when a commit has to start over,
  core works out the answers again. **If they are all the same, the result stands. If not, the module runs again.** So
  with two emails at once, only the modules whose answers changed run twice. [A failure](#when-a-module-fails) stands
  either way.
- **The commit checks the answers that matter:** each tag asked about, the thread joined, and [each one looked
  at](#looking-at-a-thread). [How](DATA-MODEL.md#commits).
- **Contacts aren't checked,** nor whether a thread that wasn't chosen has gone to spam. A moment out of date does no
  harm.
- **Kept on the message** and in its [stored envelope](DATA-MODEL.md#backup-restore-and-export): module, version,
  arguments, with only a hash of a message's or thread's parts, questions and answers, and values.
  `ingest` saves a plugin's there before the commit. So if it dies, the next delivery finds it, and a paid module is
  seldom paid for twice.
- **A reference is kept as "the answer to that question",** not as a thread's ID. So it still means the right thing
  after a merge, or when a message is [replayed after a restore](DATA-MODEL.md#backup-restore-and-export).
- **A new version of a module changes nothing already kept.** New mail uses it. When applying a rule to mail already
  here, you can ask for it.
- They go when the message does, and an export leaves them out.

**So far** (5.8) this is so for modules that only [read parts of the message](#the-manifest), which is `github`:

- **It runs in the function that stores the message,** when a rule first asks. If the commit starts over, it doesn't run again.
- **Kept on the message's row, in `modules`:** the module, its version and its values. A result may have 4 KB. The most that
  `github` can give is under 3 KB, and one of real emails is about 0.5 KB.
- **When [a move runs the rules again](ORGANISING.md#moving-a-thread-that-has-just-changed), they get what is kept,** and
  nothing is read or run. If it isn't there, or is of another version, the module gives nothing.
- **A failure is logged and not kept.** Such a move then finds nothing, which is the same.
- **Left for later:** the arguments with their hash, as the only one is the message itself, whose parts don't change; questions
  and answers; and keeping it in the stored envelope, as [core's own modules run again](DATA-MODEL.md#modules-and-tags-after-a-restore)
  after a restore.

**For mail already here,** a job runs what is missing, outside the 2 seconds. [The preview](RULES.md#making-one) gives
how many runs, and the cost. The job starts when the call comes, and core doesn't check that anybody has seen the
cost.

## Plugins from other repos

**Later. The handler and the built-in modules come first.**

- **The owner decides on each one, by deploying its stack.** That matters most for one that calls AI or another
  service, as it costs money and sees mail. [Prefer Australia](../CONCEPT.md#region), for the plugin and for any model
  it uses.
- **A plugin is the owner's own code, or chosen by them, so a rule may send it anything** (the owner, 2026-12-29), of
  any message, private ones included. Somebody who doesn't want one just doesn't use it in a rule.
- **Core calls its Lambda by the address in its manifest,** IAM-signed, and only one named `<repo>-<env>-module`. The
  plugin's stack allows core's `ingest`, `jobs` and `api` to call that one function. **It has no permission in core at
  all.** Only the function that registers it has one. That keeps [the storage rule](README.md#invariants).
- **You wait for one only when you press Send,** if a rule [before a message goes](RULES.md#before-a-message-goes)
  runs it, and for 2 seconds at most. That is the one exception to [invariant 3](README.md#invariants) (proposed). The
  rest run while mail comes in, or in the background.
- It must not log or keep any of the message. `typekit` has the helper, the fake core and the tests, as for a type.

### Turning a plugin off

**On or off is for the whole of jmail, and not a user's setting** (the owner, 2026-12-29). A plugin is on once it has
registered. To turn it off, the operator adds its name to `MODULES_OFF`, a [plain
setting](../RDK-REQUIREMENTS.md#goal-1-the-base-works-and-is-fast-enough) of core's functions in each environment, and
merges that (proposed). It isn't in SSM, which [holds only addresses](README.md#environments-and-releases).

- **It counts as soon as core is deployed,** in minutes, and changes no rule. A `run` of it gives nothing, as when it
  fails.
- **Rules that use it keep their `enabled`,** and the API shows [`moduleOff`](RULES.md#turning-a-rule-off). They can
  be edited, moved, turned on or off and deleted as usual, as core still has the manifest to check them against.
- **If it is removed altogether,** its rules can still be turned off, moved, deleted, or edited to take out that `run`.
- **`GET /v1/rule-parts` [lists them all](RULES.md#what-a-rule-can-be-made-of),** with their values and arguments (6.27). It is to say
  which are off once one can be. It **supersedes** `GET /modules`, which covered only modules and was never built.

## Later: patterns of your own

**A module made from an example message,** by marking the parts that change: "Run failed: {workflow} on {branch}". Its
name starts `my-`, so nothing installed later can take it. Core runs it, with no regular expressions and a limit on
the work.

A value could then fill in text, as in "Fix the build of {my-build.branch}" (the owner's idea, 2026-12-27). **Text
that is filled in is partly a stranger's.** So it stays plain, is cut to the usual length, and the API marks which
parts came from the message.
