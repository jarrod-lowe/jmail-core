# Places, labels and rules

How a thread is kept track of. This came from trying the [`jmail-web`](https://github.com/jarrod-lowe/jmail-web)
mock-up on real people (2026-12-27). It replaces the earlier idea that Inbox, Archive, Trash and Spam
are labels.

| | Place | Label |
| --- | --- | --- |
| Answers | What am I doing with this? | What is it about? |
| How many | Exactly one | Any number, up to 9 |
| Changes | When you move the thread | Only when you or a rule changes it. Moving or archiving doesn't |
| Named by | jmail, and [translated](PROTOCOL.md#languages) | You, and never translated |
| Mainly for | Getting through mail | Narrowing a search |

If places were labels, a thread could be in Desk and Archive at once, and every client would have to
decide what that means.

## Places

| Place | Shown as | Holds |
| --- | --- | --- |
| `inbox` | Sweep | New, and not looked at yet |
| `now` | Now | Kept, to deal with |
| `listen`, `desk`, `think` | Waiting | Needs headphones, a desk, or some thought |
| `day` | Waiting | Comes back on a day, or sooner if something arrives |
| `archive`, `trash`, `spam` | – | [As before](DATA-MODEL.md#trash-spam-and-new-mail) |

A thread also records:

- **`placeSince`**, so a client can ask "Still want this?" of something left for weeks.
- **`returnOn`**, the day, for a thread in `day`.
- **`cameBack`**: why it returned (`day` or `message`), from which place, and when. A client always shows
  this. It is cleared when the thread is next moved.
- **`nextStep`**: a line the user wrote about what to do. Private, like [a note](TYPE-CONTRACT.md#private-types).

**A thread you start yourself** begins in `now`, unless you choose a place as you create it.

**Moving a thread takes effect at once**, on every screen. Testers took a move that waited for a second button
to be finished already.

### What brings a thread back

| Thread is in | A new incoming message |
| --- | --- |
| `inbox`, `now` | Leaves it there |
| `listen`, `desk`, `think`, `day` | Moves it to `now`, with `cameBack` |
| `archive`, `trash`, `spam` | [As before](DATA-MODEL.md#trash-spam-and-new-mail): to `inbox`, with care over spam |

- **An automatic reply doesn't count.** The type sets `hints.automatic` for an out-of-office message. It is
  stored and shown, and the day stands.
- **What you add yourself, email or note, moves nothing.**
- **Days are in the account's `timeZone`,** a new account setting. Once an hour `jobs` returns the threads whose day
  has begun there. Each due thread has a `BACK#<day>` row, removed in the same commit as any move.
- **"No answer yet" isn't stored.** A client sees it from the messages: you wrote last. So "wait
  for a reply" is just `day`, and every wait ends.

## Labels

- **A label has an ID, and its name is separate,** so renaming changes one row. Names are unique, ignoring
  case. They are plain text.
- `sent` and `drafts` are kept by core from the messages. They aren't places, as a thread can be in one and
  in Now.
- **Each label on a thread says who put it there:** `you`, or a rule and which one.
- **By hand always wins.** Taking off a label that a rule added is remembered on the thread, and no
  rule puts it back. Putting it on by hand clears that.
- Deleting a label takes it off every thread, as a [job](DATA-MODEL.md#deleting-for-good), and stops the rules that
  add it. It never deletes mail.

### Labels are in the search index

Narrowing a search is what labels are for, so **the search must apply them, not drop results
afterwards**. Checking them later could lose the right message before its label was looked at.

- Each vector holds its thread's label IDs. This changes
  [SEARCH-DESIGN.md](../SEARCH-DESIGN.md#filter-metadata), which left them out. The spike's filter searches did
  use them.
- Labels were left out because changing one rewrites every vector of the thread. Most are put on by a rule
  before the message is indexed, so that is rare.
- **Cost, worked out from the spike's prices and not measured:** a label on 10,000 old messages rewrites about
  0.19 GB of vectors, or about US$0.04.
- `enrich` does the rewriting, minutes later at most. Core still checks labels against DynamoDB before
  replying, so a label taken off never shows. One just added may be missed until then, and the reply
  says `incomplete` while a rewrite is waiting.
- **Place, read and flagged stay out,** as they change all the time. A search with one of those is still
  checked afterwards.

## Rules

A rule puts a label on messages like the ones it describes. **Labelling is all it can do for now.** Archiving by
rule can hide mail, so it needs its own decision.

"Same sender" or "same subject" isn't enough. GitHub sends everything from one address, so a rule for
pipeline failures has to look at why the email was sent:

```json
{
  "label": "lb_7f2",
  "match": [
    { "field": "from", "op": "is", "values": ["notifications@github.com"] },
    { "field": "email.reason", "op": "is", "values": ["ci_activity"] },
    { "field": "subject", "op": "contains", "values": ["run failed"] }
  ],
  "except": [{ "field": "email.list", "op": "contains", "values": ["sandbox"] }]
}
```

- **Every `match` must hold, and no `except`.** Any one of a condition's `values` is enough. Nothing nests.
- **Ways to match:** `is`, `contains`, `startsWith`, `endsWith`. Case is ignored. **No regular
  expressions**, as they are hard to read and a bad one can stall intake.
- **Fields every type has:** `type`, `from`, `to`, `subject`, `text`, `hasFile`.
- **Fields of one type** are [declared in its manifest](TYPE-CONTRACT.md#facts) and named `<type>.<key>`. Core compares
  them without knowing what they mean.
- **Rules look at messages. The label goes on the thread.**
- **A `from` condition fails if `senderVerified` is `no`,** so a forged email doesn't pick up a trusted label.
- Private messages never match.
- At most 200 rules an account, 10 conditions a rule and 20 values a condition.

**When they run:** `ingest` checks them just before it commits, so a new message arrives labelled and is indexed
once. A rule that fails to run is logged, and never stops a message being stored.

### Making one

The client starts from a message, shows the details it really has, and the user picks which matter and
how each must match. Nothing is picked for them.

`POST /rules:preview` takes an unsaved rule, and returns:

- **the threads it matches**, and
- **near misses:** messages that fail exactly one condition, and which. They show whether a rule is too
  narrow.

It reads one address's messages if the rule has a `from` that `is` something, and otherwise the newest.
It examines at most 2,000, and says how far back it got.

Saving a rule affects new mail. **Including mail already here is a separate choice**, done as a job that can be
undone: the labels it added carry the job's ID.

## Undecided

- **Places of your own,** such as "At the shops". The rows allow it, but a list of fixed places keeps the
  buttons the same everywhere.
- **Whether a rule may do more than label.**
