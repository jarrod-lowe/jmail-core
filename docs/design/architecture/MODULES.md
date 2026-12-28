# Modules

What a [rule's](RULES.md) `run` calls. A module is given a message, may ask core a few questions, and gives back named
values.

**Modules are plugins that can be added** (the owner, 2026-12-28). Core has some built in, each message type brings
one, and later other repos can too. The rule handler can't tell them apart. The details here are proposed, and [a
spike](../../../spikes/rules/README.md) has run them, in memory only.

| | Whose | Runs in | Examples |
| --- | --- | --- | --- |
| **Built in** | Core's | Core | `message`, `contacts`, `findThread`, `currentThread` |
| **A type's own** | The type's repo | The type, before it calls core. [Its values come with the message](#a-message-types-own) | `email` |
| **A plugin** | Its own repo, later | Its own Lambda, called by core | `order`, `build`, `bill`, `spam` |

**No module is ever code that a user uploads.**

## Built-in modules

| Module | Takes | Gives |
| --- | --- | --- |
| `message` | – | What every message has: `type`, `subject`, `text`, `hasFile`, `arrived` (a date), [`suspect` and `automatic`](TYPE-CONTRACT.md#variables), and `canSummarise`, which [its type says](TYPE-CONTRACT.md#1-registration). **`from` and `domain` only if the sender is verified.** `claimedFrom` and `claimedDomain` always. [`to` and `toCount`](#who-a-message-is-to). `thread`, the ID of the thread it has been joined to, missing until a rule has. `joinThread` changes it. [Before a message goes](RULES.md#before-a-message-goes), it has no sender or thread, `text` is only what you wrote, and there are `sendAnyway` and `held` |
| `contacts` | `email`, an address of any kind, or a list of them | `id`, `count`, and `labels`, those on the [contact](ORGANISING.md#contacts) it belongs to. [With a list](#who-a-message-is-to), for all of them together |
| `findThread` | – | The best thread for the message: `thread`, where [the message's keys](TYPE-CONTRACT.md#how-core-finds-the-thread) lead, or a new one. `youWrote`, if that thread holds a message you sent |
| `currentThread` | – | The thread the message is in, or the event is about, as things stand now: `isNew`; `place`, missing until a new thread is given one, and there as soon as a rule chooses it, even before the message has a thread; `daysInPlace`, how many whole days it has been there; and `next`, where a rule said it goes [after a delay](RULES.md#days-and-delays) |
| `dates` | `from`, and `daysBefore`, `daysAfter` or `within` | `day`: the date moved by that many days, if it [can be used](RULES.md#days-and-delays) |
| `taggedThread`, later | `key`, a [tag of your own](RULES.md#tags), and `value` | `thread` |

- **They work as a plugin does,** with the same manifest, questions and checks. Only the call is different.
- **`message` and `currentThread` always give things as they are now,** with what earlier rules decided. "No thread yet"
  needs to know whether a rule has joined the message, and "Notify" where the thread will be. So their results aren't
  kept past a rule that changes them. [Everything else a module gives is kept](#keeping-results). `findThread` doesn't
  look again once a rule has chosen a thread.
  In one rule, a value stays as its `run` found it. To see what a step below changed, `run` it again.
- **That can't pass a thread around,** as only the first rule to choose counts.

### Who a message is to

**`message.to` is a list of every address the message goes to, in To, Cc and Bcc, each once. `message.toCount` is how
many** (proposed). They mean the same for every trigger, as in `if message.to contains "everyone@club.example"` or
`if message.toCount atLeast 10`. `contains` matches whole addresses.

- **For mail that arrives, they are what its headers say.** A stranger can write anything there. Your own address is
  missing if you got it by Bcc or through a mailing list, so they can't say whether mail was sent to you.
- **`run contacts email=message.to` looks them all up,** as `email` takes one address or a list. So a rule can find
  that you are about to [write to somebody you blocked](RULES.md#before-a-message-goes).

**With several addresses, `contacts` answers for all of them together:**

| | Gives |
| --- | --- |
| `count` | How many people were found. `contacts.count is 0` means none of them is known |
| `labels` | Every label that any of them has. So `contains lb_family` means at least one is Family, and `containsNot lb_family` that none is |
| `id` | There only when exactly one person was found |

**For 100 people** that is 100 small reads for the addresses, 100 for the people, and one for each of their domains
and those above. DynamoDB does 100 in one call, so it is a few calls, and far less than a cent. Not timed yet. The
limit is the envelope's own [1,000 addresses](TYPE-CONTRACT.md#the-envelope). In the kept result a list is only a
hash, so that it fits (proposed).

## The manifest

```json
{
  "module": "order",
  "contractVersion": 1,
  "version": 3,
  "reads": ["type", "subject", "text"],
  "args": [{ "key": "issuer", "kind": "text" }],
  "variables": [
    { "key": "isOrder", "kind": "yesNo" },
    { "key": "number", "kind": "text" },
    { "key": "status", "kind": "choice", "values": ["placed", "dispatched", "delivered"] },
    { "key": "thread", "kind": "thread" }
  ],
  "questions": ["thread by order.number", "thread by order.tracking"],
  "call": "arn:aws:lambda:ap-southeast-2:…:function:jmail-order-prod-module",
  "sendsTo": [],
  "words": { "en": { "name": "Orders", "about": "Finds order and tracking numbers", "variable.status.placed": "Placed" } }
}
```

| Field | Says |
| --- | --- |
| `module` | Its name, which goes in front of its values. **Modules and types share one list of names,** and one already taken is refused. So are `my`, and any that starts `my-` |
| `version` | Goes up when its answers might change |
| `reads` | The parts of the message it needs, which core then sends. Any value that [`message`](#built-in-modules) gives, `to` and `toCount` included. A file is too big for a call |
| `args` | What a `run` may pass it. A date, say, or a contact's ID. A rule may pass any value that is of the right kind. One with `"needed": true` must be in the rule, or it can't be saved. Its value may still be missing when the rule runs, and the module must cope |
| `variables` | What it gives, at most 20. The same entries as [a type's](TYPE-CONTRACT.md#variables). Kinds are in [RULES.md](RULES.md#values) |
| `questions` | Every kind of question it may ask |
| `call` | How core reaches it. Not for a type |
| `sendsTo` | Anyone else that sees any of the message, and where: an AI model, or another service |
| `words` | As for [a type](TYPE-CONTRACT.md#words-and-languages) |

**There is one way to register anything.** A type's manifest shares these fields and has more, is sent by the same
`typekit` command, checked by the same code, and kept [in the same rows](DATA-MODEL.md#directory-rows). A type sends
it to `/sys/v1/types/<name>/manifest`, and a plugin to `/sys/v1/modules/<name>/manifest`, IAM-signed, as the last step
of a deploy. A bad one fails the deploy and leaves the last good one in use.

## A message type's own

**`run` email gives what the type found when it read the message.** It has read it anyway, so core doesn't call it
again:

- **Its values come in the [envelope](TYPE-CONTRACT.md#the-envelope),** and are listed under `variables` in its
  manifest.
- **It asks no questions,** has no `call` and takes no arguments. It gives no `thread`. The keys it supplies are for
  `findThread`.
- **On a message of another type it gives nothing.**
- A rule can [tag](RULES.md#tags) with one, but only a module that may ask for that key can look it up. So a type that
  wants more than this adds a plugin beside itself.

## A call and its reply

Core calls the module with all it will ever get. **The reply is either questions or a result.** With questions, core
answers them and calls again, with every answer so far. The module keeps nothing in between.

```json
{ "contractVersion": 1, "call": "c_81",
  "message": { "type": { "id": "email" }, "subject": "Order 1001 is on its way",
               "text": "Tracking TRK-A1." },
  "args": { "issuer": "ct_shop" }, "answers": [] }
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

- **A value that isn't there is left out.** It is not empty text.
- **Core checks the whole result:** each value is in the manifest and of its kind. If anything is wrong, none of it is
  used.
- **A value should say who it belongs to, if it isn't unique.** Two shops both have an order 1001. So `order` puts the
  contact's ID, passed as `issuer`, in the value. Only the module can know that a number isn't unique.
- Unknown fields are ignored, and core accepts versions N and N−1 of the contract, as for [a
  type](TYPE-CONTRACT.md#compatibility).

### Questions

**Each asks for an exact match, and every kind a module may ask is in its manifest.** Any other is refused, and the
module counts as failed. There is no search and no list, so a module can't look around.

| Question | Answer | Who may ask |
| --- | --- | --- |
| `thread by <module>.<value>` | The thread with that [tag](RULES.md#tags) and whether it is new. **There always is one:** if none has the tag, a reference to a new one | A plugin, only under its own name |
| `tags by <module>.<value>` | The values a thread has for that key. Only of a thread it was just given, and only one thread for each message. **Being tried** | The same |
| `contact by address`, or by a list | `id`, `count`, `labels` | `contacts` |
| `thread by key` | As the first, by [a thread key](TYPE-CONTRACT.md#how-core-finds-the-thread) | `findThread` |
| `youWrote by thread` | Yes or no | `findThread` |
| `decided by message` | What the rules so far come to | `message`, for its thread, and `currentThread` |
| `thread by my.*` | As the first, for tags of your own | `taggedThread`, later |

**Tags can then be a module's memory.** Rules tag the thread with each tracking number, and with each one delivered.
By asking for both, `order` can tell that the last of two parcels has come, and nothing has to count.

**A plugin doesn't ask about people.** The rule passes it what `contacts` gave.

### References

**A thread, place, label or message type in a result must be one the module was given,** in the message, its arguments
or an answer. Any other refuses the whole result. So a module can choose between threads that core found, and can never name one.

All are written `{ "id": … }`, as [a constant in a rule](RULES.md#the-stored-form) is. The manifest says which kind each
is. **Core checks every one against that kind, and against what the module was given of that kind,** as a label and a
place could share an ID. **Text from a message is never an ID:** where a reference belongs, text is
refused.

In a call to a plugin a reference is only a stand-in, such as `r1`, good for that call. Real thread IDs stay in core. A
message type is the exception, sent by its own ID, as that says nothing about you.

### Limits

- **Two rounds of questions,** so three calls at most. A message's [4 tags](RULES.md#checks-when-saving) count what is
  asked about by every module.
- **2 seconds in all for one message,** for every plugin and every round, runs again included. After that each counts as
  failed.
- 1 MB a call, 4 KB a result, and 10 different modules a message. `text` is cut to 200 KB.

## When a module fails

A crash, a time-out, a result that doesn't fit, a question it may not ask, a plugin that isn't there or was turned
off: all are the same. **It gives no values, the rule goes on, and the message is stored and shown.**
[RULES.md](RULES.md#when-something-fails) says what the rules make of that.

- **It isn't tried again for that message,** even if an answer it was given has changed since. The failure is kept with
  the results.
- **An alarm goes off for a plugin that keeps failing,** and core stops calling it for 10 minutes, so that it doesn't
  cost every message 2 seconds.

## Keeping results

**A module runs once for a message, and what it gave is kept** (the owner, 2026-12-27). A later `run` with the same
arguments, in any rule, uses that. **`message` and `currentThread` are the exceptions.** They [always give things as
they are now](#built-in-modules), so one runs again if a rule has changed what it gave.

- **What it was asked and told is kept with the result.** If the rules run again, as when a commit has to start over,
  core works out the answers again. **If they are all the same, the result stands. If not, the module runs again.** So
  with two emails at once, only the modules whose answers changed run twice. [A failure](#when-a-module-fails) stands
  either way.
- **The commit checks the answers that matter:** each tag asked about, the thread joined, the one `findThread` found
  and the one whose tags were read. [How](DATA-MODEL.md#commits).
- **Two kinds aren't checked,** as an answer a moment out of date does no harm: a contact, and whether a thread that
  wasn't chosen has gone to spam. It is as though the message came a moment sooner.
- **Kept on the message** and in its [stored envelope](DATA-MODEL.md#backup-restore-and-export): module, version,
  arguments, which version of the message's content, questions and answers, and values. `ingest` saves a plugin's
  there before the commit. So if it dies, the next delivery finds it, and a paid module is seldom paid for twice.
- **A reference is kept as "the answer to that question",** not as a thread's ID. So it still means the right thing
  after a merge, or when a message is [replayed after a restore](DATA-MODEL.md#backup-restore-and-export).
- **A new version of a module changes nothing already kept.** New mail uses it. When applying a rule to mail already
  here, you can ask for it.
- They go when the message does, and an export leaves them out.

**For mail already here,** a job runs what is missing, outside the 2 seconds. The client first says [how many runs,
and the cost](RULES.md#making-one), and starts only when you agree.

## Plugins from other repos

**Later. The handler and the built-in modules come first.**

- **Core calls the plugin's Lambda by the address in its manifest,** IAM-signed. The plugin's stack allows core's
  `ingest`, `jobs` and `api` to call that one function, and nothing else in it. **The plugin has no permission in core
  at all.** Only its deploy has one, to register. Everything it learns is in the call, which keeps [the storage
  rule](README.md#invariants).
- **Core may call only functions named `<repo>-<env>-module`.** So a manifest can't point core at anything else.
- **A plugin is the owner's own code, or chosen by them, so a rule may send it anything** (the owner, 2026-12-29), of
  any message, private ones included. What it can do is limited, and not what it is told.
- **You wait for one only when you press Send,** if a rule [before a message goes](RULES.md#before-a-message-goes)
  runs it, and for 2 seconds at most. That is the one exception to [invariant 3](README.md#invariants) (proposed). The
  rest run while mail comes in, or in the background.
- **It isn't sent** the account's ID or the message's, as it has nothing to use them for.
- It must not log or keep any of the message. `typekit` has the helper, the fake core and the tests, as for a type.

### Approving a plugin

Two people agree, and either can change their mind:

1. **The operator installs it,** by deploying its stack. **Each one that calls AI or another service is the owner's
   own decision,** with its cost, as it sees mail. [Prefer Australia](../CONCEPT.md#region), for the plugin and for
   any model it uses.
2. **Each user turns it on for their account.** The client shows, from the manifest, what it reads, what it may ask,
   what it gives and who else sees it.

**A new manifest that reads more, asks more or sends to somebody new isn't approved.** Reading or asking more is
refused until the user agrees, and the rest goes on. Sending to somebody new stops all calls until then. Turning a
plugin off keeps the rules that use it, which then find nothing, and
the API gives each a [`problem`](RULES.md#turning-a-rule-off) for the client to show.

## Later: patterns of your own

**A module made from an example message,** by marking the parts that change: "Run failed: {workflow} on {branch}". Its
name starts `my-`, so nothing installed later can take it. Core runs it, with no regular expressions and a limit on
the work.

A value could then fill in text, as in "Fix the build of {my-build.branch}" (the owner's idea, 2026-12-27). **Text
that is filled in is partly a stranger's.** So it stays plain, is cut to the usual length, and a client makes no links
from it and shows which parts came from the message.
