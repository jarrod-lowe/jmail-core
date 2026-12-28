# A worked example of rules

A realistic set of rules, written in [the grammar](ORGANISING.md#rules), and what happens to some mail. **All of it is
invented.** It is here to test the design: if a rule is awkward to write, or mail ends up somewhere surprising, the
design is wrong.

Nothing is built. `my-build`, `order`, `bill` and `spam` are [later parsers](ORGANISING.md#later-more-parsers), and so
is filling in text.

## The rules

One step a line. What is really stored is JSON, [as shown here](ORGANISING.md#what-a-rule-can-match).

### First, built in

```text
Suspect mail
  run message
  if message.suspect is yes
  moveTo spam
  stop

Spam check
  run message
  run sender
  if message.type is email, and sender.known is not yes
  run spam
  if spam.score is at least 90
  moveTo spam
  stop

Replies to you
  run findThread
  if findThread.youWrote is yes
  joinThread findThread.thread
```

### Yours

```text
Clinic
  run message
  if message.from ends with @clinic.example
  summary none
  addLabels Health
  stop

Family
  run message
  if message.from is sister@family.example or dad@family.example
  addLabels Family
  senderKind person
  moveTo now
  stop

Backup failed
  run message
  if message.from is backup@nas.example, and message.subject contains "failed"
  joinThread "Backups"
  moveTo now
  addMessage next step "Fix the backup"
  summary "A backup failed"
  stop

Backup fine
  run message
  if message.from is backup@nas.example
  joinThread "Backups"
  finish Backup failed
  moveTo archive, wholeThread
  markRead
  summary "Backups are fine"
  stop

Build failed
  run message
  if message.from is builds@ci.example
  run my-build
  if my-build.result is failed
  joinThread my-build.thread
  addLabels Builds
  moveTo now
  addMessage next step "Fix the build of {my-build.branch}"
  summary "Build failed"
  stop

Build passed
  run message
  if message.from is builds@ci.example
  run my-build
  if my-build.result is passed
  joinThread my-build.thread
  addLabels Builds
  finish Build failed
  moveTo archive, wholeThread
  markRead
  summary "Build passed"
  stop

Orders
  run message
  if message.from is orders@shop.example or track@courier.example
  addLabels Shopping
  run order
  joinThread order.thread
  stop

Power bill
  run message
  if message.from is bills@power.example, and message.subject contains "your bill"
  addMessage next step "Pay the power bill"
  summary "A power bill"
  run bill
  moveTo day, on bill.due, 3 days before, within 60 days
  stop

Login codes
  run message
  if message.from is login@bank.example or login@shop.example, and message.subject contains "your code"
  summary none
  moveLater archive, after 1 hour
  stop

Newsletters
  run message
  run email
  if email.list exists, and message.automatic is not yes
  addLabels Reading
  moveTo archive
  notify false
```

"Backups" is a thread the user picked. `my-build` marks `branch` as its thread key, and `order` marks the order number.

### Last, built in

"Join", "Answers", "Back again", "New mail", "Summarise" and "Notify", [as shipped](ORGANISING.md#the-built-in-rules).

## Why they are in this order

- **"Clinic" is first,** so that no other rule can choose its summary or stop before it.
- **"Backup failed" is above "Backup fine",** which matches every backup report and so must come second.
- **In "Orders", the label is above `run` order.** If the parser fails, the rule ends there, and the label has already
  been asked for. In "Power bill", the next step is above `run` bill for the same reason. But then the `stop` isn't
  reached either, so a rule below could still act.
- **Nearly every rule ends with `stop`.** Without it, a shop that sends through a mailing list would have its order
  confirmations archived by "Newsletters", as "Orders" chooses no place.
- **"Newsletters" is last,** as the widest.

## What happens

### A build fails, then passes

| Mail | What the rules do | Result |
| --- | --- | --- |
| `main` fails | "Build failed": `my-build.thread` is empty, so a thread is started, and `main` is remembered | New thread in `now`, labelled Builds, with "Fix the build of main". The phone says so |
| `main` fails again | "Build failed" finds the thread | Joins it. The next step is still open, so no second one |
| `main` passes | "Build passed" finds the same thread, as both rules use `my-build` | The next step is done. The thread is all from one verified sender, not touched by hand, with nothing open, so it is archived |
| `main` fails next week | "Build failed" | Back to `now`, with a new next step |

If the user had moved the thread or added a note, the pass would finish the next step and leave the thread where it is.
The user's own next steps would stay open.

### A backup fails, and the next one is fine

The same, in the "Backups" thread. If "Backup fine" had left out `finish`, the open next step would keep the thread in
`now`. So forgetting to clear up shows too much, not too little.

A home server's mail often isn't verified. Then it can't join "Backups" at all, and each report gets a thread of its
own. The preview says so before the rule is saved.

### A shop, then a courier

| Mail | Result |
| --- | --- |
| The shop confirms order 1001 | `order.thread` is empty: a new thread, in `inbox`, labelled Shopping |
| The user archives it | – |
| The courier says order 1001 is on its way | Joins the same thread. No rule of the user's chose a place, so "Back again" brings it to `inbox` |
| The user asks the shop a question in that thread, and the shop answers | "Replies to you" joins it first, to the same thread |
| The courier writes with no order number | There is nothing to look up. The label is still put on, and "Join" starts a thread |

### A bill with a silly date

| `bill.due` | Result |
| --- | --- |
| In 20 days | In `day`, and back in `now` in 17, with "Pay the power bill" on the card |
| 2099, last year, or none | Not a choice, so "New mail" puts it in `inbox`. The next step is there |
| In 2 days | 3 days before is already past, so the same: `inbox`, today, which is right |

### The user's sister scores 92

The user has written to her, and her mail is verified. So `sender.known` is yes, and the spam parser isn't even run.
"Family" puts it in `now`.

If the user has never written to her, it goes to spam, and "Family" never sees it. Taking it out makes her known, so it
happens once. Mail forged in her name is stopped by "Suspect mail" if her provider asks for that. If not, she isn't
verified, so not known, and it is scored like a stranger's.

### A login code, seen and unseen

| | Result |
| --- | --- |
| It arrives | In `inbox`, and the phone says so. Its text never goes to the summary model |
| Read at once, and left | Archived by the first hourly job after an hour |
| Never seen | The same. It is still unread, and says which rule archived it |
| Moved to `now` within the hour | The delay is cancelled, and it stays |
| "New sign-in to your account" from the same bank | The subject doesn't match, so it stays in `inbox` until the user deals with it |

## What this found

| Broke | Now |
| --- | --- |
| Keys were to belong to one rule, so "Build failed" and "Build passed" could never share a thread | [Keys belong to the parser](ORGANISING.md#keeping-messages-together) |
| "Backup fine" could archive last night's failure with its next step still open | [`wholeThread`](ORGANISING.md#the-whole-thread) leaves a thread with an open next step |
| If the clinic's email failed its sender checks, "Clinic" wouldn't match, and its text would go to the model | [`summary` none](ORGANISING.md#what-a-rule-can-match) works on the address alone |
| No way to say "has a mailing list" | [`exists`](ORGANISING.md#what-a-rule-can-match) |
| A first email from family that scores badly was spam every time | [Taking it out](ORGANISING.md#spam-as-the-example) makes the sender known |

[Counting, quiet hours and nested rules](ORGANISING.md#considered-and-left-out) were wanted on the way, and left out.
