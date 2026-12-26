# Changes needed in ses-mail

**jmail can't receive any mail until `ses-mail` changes.** It is a separate project with its own
releases, so this page is the checklist to keep the two in step. Any plan for 0.1 must include it. Move
each item to an issue in `ses-mail` when work starts, and link it here.

Checked against `ses-mail`'s `main` branch of 2026-12-22.

| | Change | Needed | Status |
| --- | --- | --- | --- |
| [1](#1-a-deliver-to-jmail-action) | A `deliver-to-jmail` action | Before the first email | Not started |
| [2](#2-a-rule-to-jmails-queue) | A rule to jmail's queue | Before the first email | Not started |
| [3](#3-an-endpoint-for-the-raw-email) | An endpoint for the raw email | Before the first email | Not started |
| [4](#4-published-addresses) | Published addresses | Before the first email | Not started |
| [5](#5-retry-for-24-hours) | Retry for 24 hours, with a dead-letter queue and alarm | Before anyone relies on jmail | Not started |
| [6](#6-stop-hiding-errors) | Stop hiding errors | Before anyone relies on jmail | **Being worked on** (the owner, 2026-12-26) |
| [7](#7-the-canary-checks-jmail) | The canary checks jmail | Before anyone relies on jmail | Not started |
| [8](#8-remove-the-old-jmap-route) | Remove the old JMAP route | Any time | Not started |

**0.1 isn't finished until 1 to 7 are done.** "Relies on" means that jmail is the only place an address
is delivered to. Until then, keep Gmail delivery on the same address: one rule can hold both actions.

**Order:** 6 can go at any time. `jmail-email`'s queue comes first, then 1 to 5 in one release, then the
routing rule for a test address, then 7, then real addresses.

## 1. A `deliver-to-jmail` action

- **Why:** the router only knows a fixed list of actions. An unknown one raises an error, and the
  message then goes to no handler at all.
- **Scope:** the router accepts the action, and lists the recipient addresses it applies to. The routing
  rule holds no account or mailbox, as core knows who owns an address.
- **Take care:** deploy this before writing any routing rule that uses it.
- **Done when:** a rule with both `forward-to-gmail` and `deliver-to-jmail` triggers both.

## 2. A rule to jmail's queue

- **Why:** this is the handover.
- **Scope:** an EventBridge rule and target for the `jmail-email-receive-<env>` queue, with permission
  for `ses-mail`'s EventBridge role to send there. `jmail-email` owns the queue and its policy, and
  publishes its address.
- **The event:** version, SES message ID, recipients, time received, and the canary ID if there is one.
  No bucket or key, which are `ses-mail`'s business. No subject or headers, so no queue holds mail
  content. The router's own event carries both, so the target must pass on only these fields.
- **Done when:** an email to a test address puts exactly those fields on the queue.

## 3. An endpoint for the raw email

- **Why:** no repo uses another's storage ([invariant 2](README.md#invariants)). The link can't travel in
  the event, because it would expire while the event waits in a queue.
- **Scope:** a small Lambda with an IAM-protected URL. It takes an SES message ID and returns a
  read-only link to that one email, lasting about 10 minutes. Only `jmail-email`'s `receive` role may
  call it. It answers "not found" separately from "try again", so that a missing email is set aside
  with an alarm and not retried for days.
- **Not in scope:** listing, searching or deleting. `ses-mail` still keeps raw mail for 90 days, which is
  how far back a replay can go.
- **Done when:** `receive` can fetch an email with no permission on the bucket, and any other role is
  refused.

## 4. Published addresses

- **Why:** so that neither repo builds the other's names.
- **Scope:** the endpoint's URL, in SSM Parameter Store. An address only, never data. In 0.3, also the
  topics that carry bounces and complaints.
- **Done when:** `jmail-email` deploys with no `ses-mail` name typed into it.

## 5. Retry for 24 hours

- **Why:** the existing targets give up after 2 retries or 1 hour. If jmail's queue refused events for
  longer than that, through a wrong policy say, mail would miss jmail.
- **Scope:** on the new jmail target only: events kept for 24 hours and up to 185 attempts, which are
  EventBridge's own limits. A dead-letter queue that `ses-mail` owns, kept 14 days. An alarm on any message in
  it, and a written way to send them on again. Sending one twice is harmless, as core recognises it.
- **To check:** what EventBridge puts in a dead-letter queue. If it is the router's full event, that
  queue holds subjects and addresses, and needs matching care.
- **Optional:** the Gmail and bounce targets have the same short limit.
- **Done when:** with permission to the queue removed and then restored, the email still arrives, and a
  message in the dead-letter queue raises the alarm.

## 6. Stop hiding errors

- **Why:** this is the one known gap in "never lose a message". The router reports success even when a
  record fails or EventBridge refuses an event, so nothing retries and nobody is told. The raw email
  stays in the bucket, but jmail never hears of it.
- **Status:** the owner is having this fixed in `ses-mail`.
- **What jmail needs from it:** a failed record, a refused event and an unknown action each make the
  router fail, so that the message is retried and ends in a dead-letter queue with an alarm. Repeats
  are harmless to jmail.
- **Done when:** each of those three, forced in test, is delivered later or raises an alarm.

## 7. The canary checks jmail

- **Why:** the canary proves the whole route works, but today it only knows about Gmail. jmail could stop
  receiving and nothing would say so.
- **Scope in `ses-mail`:**
  - The canary address's routing rule has both actions.
  - After its wait (90 seconds now), the canary's state machine asks core's
    [`messages:lookup`](TYPE-CONTRACT.md#2-intake-calls) for the canary ID, and expects to find it
    with the `inbox` label. Its role may make that one call and no other.
  - jmail's result is separate from Gmail's: its own status, metric and alarm. Gmail's forwarder writes
    today's only status, so sharing it would let one success hide the other's failure.
- **Scope here:** `jmail-email` passes the canary ID on in the envelope, and core answers the lookup. An
  account in jmail owns the canary address, and its old canaries need clearing out now and then.
- **Not in scope:** search and summaries, which take minutes and have their own alarms.
- **Done when:** stopping `receive` fails jmail's check and leaves Gmail's passing.

## 8. Remove the old JMAP route

- **Why:** `ses-mail` still has code for the previous attempt: a `deliver-to-jmap` action, a queue and a
  Lambda, off unless `jmap_deployment` is set. It writes a row straight into the old core's table, which
  is what the storage rule forbids, so **it mustn't be copied for jmail**.
- **Scope:** delete `jmap.tf`, its Lambda, the action and the setting, after checking that no routing
  rule uses the action.
- **Done when:** nothing in `ses-mail` mentions JMAP.

## What doesn't change

`ses-mail` still receives and sends the mail, decides routing, and drops or bounces mail that fails its
spam, virus and sender checks, which never reaches jmail. Sending (0.3) may add to this list.
