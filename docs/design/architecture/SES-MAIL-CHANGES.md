# Changes needed in ses-mail

**jmail can't receive any mail until `ses-mail` changes.** It is a separate project with its own
releases, so this page is the checklist to keep the two in step. Any plan for 0.1 must include it. Move
each item to an issue in `ses-mail` when work starts, and link it here.

Checked against `ses-mail`'s `main` branch of 2026-12-22.

| | Change | Needed | Status |
| --- | --- | --- | --- |
| [1](#1-a-deliver-to-jmail-action) | A `deliver-to-jmail` action | Before the first email | **Live** in test and prod since 2026-12-30 ([ses-mail PR 8](https://github.com/jarrod-lowe/ses-mail/pull/8)), turned on in test only |
| [2](#2-a-rule-to-jmails-queue) | A rule to jmail's queue | Before the first email | **Live** in test since 2026-12-30 ([ses-mail PR 9](https://github.com/jarrod-lowe/ses-mail/pull/9)). Prod gets its rule in step 3.22 |
| [3](#3-an-endpoint-for-the-raw-email) | An endpoint for the raw email | Before the first email | **Live** in test since 2026-12-30 ([ses-mail PR 11](https://github.com/jarrod-lowe/ses-mail/pull/11)). Prod gets it in step 3.22 |
| [4](#4-published-addresses) | Published addresses | Before the first email | **Live** in test since 2026-12-30 ([ses-mail PR 11](https://github.com/jarrod-lowe/ses-mail/pull/11)), and still to be read by `jmail-email`. Prod gets them in step 3.22 |
| [5](#5-retry-for-24-hours) | Retry for 24 hours, with a dead-letter queue and alarm | Before anyone relies on jmail | **Live** in test since 2026-12-30 ([ses-mail PR 10](https://github.com/jarrod-lowe/ses-mail/pull/10)). Prod gets it with its rule, in step 3.22 |
| [6](#6-stop-hiding-errors) | Stop hiding errors | Before anyone relies on jmail | **Live** in test and prod since 2026-12-27 ([ses-mail PR 5](https://github.com/jarrod-lowe/ses-mail/pull/5)), and tried in test on 2026-12-30 |
| [7](#7-the-canary-checks-jmail) | The canary checks jmail | Before anyone relies on jmail | Not started |
| [8](#8-send-stored-events-again) | Keep each event for 90 days, and send them again on request | Before the first email, as only email from then on can be sent again | **First half live** in test and prod since 2026-12-30 ([ses-mail PR 7](https://github.com/jarrod-lowe/ses-mail/pull/7)). **The command works** in test since 2026-12-30 ([ses-mail PR 12](https://github.com/jarrod-lowe/ses-mail/pull/12)). Prod can use it once it has its rule, in step 3.22 |

**0.1 isn't finished until all eight are done.** "Relies on" means that jmail is the only place an address
is delivered to. Until then, keep Gmail delivery on the same address: one rule can hold both actions.

**Order:** 8 is best done first, and 6 can go at any time. `jmail-email`'s queue comes before 1 to 4, then the
routing rule for a test address, then your own address beside Gmail. 5 and 7 come before anyone relies on
jmail. The [implementation plan](../IMPLEMENTATION-PLAN.md) has the steps.

## 1. A `deliver-to-jmail` action

- **Why:** the router only knows a fixed list of actions. An unknown one raises an error, and the
  message then goes to no handler at all.
- **Scope:** the router accepts the action, and lists the recipient addresses it applies to. The routing
  rule holds no account or mailbox, as core knows who owns an address.
- **Take care:** deploy this before writing any routing rule that uses it.
- **Done when:** a rule with both `forward-to-gmail` and `deliver-to-jmail` triggers both.
- **Status:** done, and tried in test with real emails. Three things were settled with the owner (2026-12-30):
  - When a rule asks for jmail, the router adds a `jmail` block to its event, holding only the fields that
    [change 2](#2-a-rule-to-jmails-queue) lists.
  - The `ses-mail` setting `jmail_deployment` names the environment's jmail, and is off by default. While it is off, the
    action is skipped, and a rule with nothing else fails into the router's dead-letter queue.
  - A field that is missing is sent as `null`, so that jmail never holds up Gmail. `receive` must refuse such an
    event, so that it is set aside with an alarm.
- **A test address is ready:** `jmail-test`, in test's own mail domain, has both actions.

## 2. A rule to jmail's queue

- **Why:** this is the handover.
- **Scope:** an EventBridge rule and target for the `jmail-email-<env>-received` queue. `jmail-email` owns the
  queue and its policy, and publishes its address at `/published/<env>/jmail-email/received/arn`.
- **The rule's name is agreed:** in test, the queue lets in only the rule `ses-mail-route-to-jmail-test` on the bus
  `ses-mail-email-routing-test`. The rule doesn't have to exist first. Prod's is added with prod, in step 3.22.
- **The event:** the `jmail` block of the router's event, and nothing else. It holds the version, SES message ID,
  recipients (only the addresses whose rule asks for jmail), time received, SES's own results for
  SPF, DKIM, DMARC, spam and virus, the DMARC policy, and the canary ID if there is one. jmail can't get
  those results safely from the email itself, as a sender can forge the header.
  No bucket or key, which are `ses-mail`'s business. No subject or headers, so no queue holds mail
  content. The rest of the router's event carries both, so the target must pass on only the block.
- **Done when:** an email to a test address puts exactly those fields on the queue.
- **Status:** done in test, and tried with real emails. One to an address with both actions reached Gmail and the
  queue, with exactly those fields. One to an address that only goes to Gmail reached only Gmail.
  - The rule exists only where `jmail_deployment` is set, so nothing changed in prod.
  - The target has no role, so `jmail-email`'s queue policy alone decides what gets in.
  - `ses-mail` reads the queue's address when it deploys. If that jmail environment is removed, `ses-mail`'s
    deploys fail until the setting is turned off.
  - What happens to an event that can't be delivered is [change 5](#5-retry-for-24-hours).

## 3. An endpoint for the raw email

- **Why:** no repo uses another's storage ([invariant 2](README.md#invariants)). The link can't travel in
  the event, because it would expire while the event waits in a queue.
- **Scope:** a small Lambda behind an HTTP API that needs a signed request. It takes an SES message ID and returns a
  read-only link to that one email, lasting about 10 minutes. Only `jmail-email`'s `receive` role may
  call it. It answers "not found" separately from "try again", so that a missing email is set aside
  with an alarm and not retried for days.
- **Not in scope:** listing, searching or deleting. `ses-mail` still keeps raw mail for 90 days, which is
  how far back a replay can go.
- **Done when:** `receive` can fetch an email with no permission on the bucket, and any other role is
  refused.
- **Status:** done in test, and tried with real emails. `receive` itself has fetched them with it since step 3.18. Before that, a
  temporary role stood in for it. Its link opened that one email and no other. An administrator, an unsigned request and the
  temporary role after the setting was put back were all refused. Three things were settled with the owner (2026-12-30):
  - **`ses-mail` works out the role's name,** `jmail-email-<env>-receive`, from its `jmail_deployment` setting. rdk
    doesn't publish a function's role, on purpose, and needn't. If the function is renamed, `ses-mail` has to change too.
  - **It is an HTTP API, and not a Lambda's own URL,** because rdk lets a function call only HTTP APIs.
  - AWS checks the signature and the permission. Then the Lambda checks the role's name, so that even an
    administrator is refused.
- **For `receive`:** the call is `GET /v1/emails/{id}/link`, in `ses-mail`'s
  [OpenAPI document](https://github.com/jarrod-lowe/ses-mail/blob/main/docs/openapi/raw-email.yaml).
  - Take an email as missing only if the answer's `error.code` is `notFound`. AWS answers 404 by itself for a wrong path.
  - A link can end early, with the credentials that made it. If one is refused, ask for another.
- **What rdk's `external-api` needs,** which is how `receive` gets its permission and the URL. Keep to this if the
  endpoint changes. The rules are from rdk's code on 2026-12-30:
  - **The API:** an HTTP API on the `$default` stage, in jmail's account and Region. rdk allows calls on no other stage.
  - **The addresses:** both the URL and the ARN, as [change 4](#4-published-addresses) says. If either is missing or wrong,
    `jmail-email`'s plan fails.
  - **The document:** OpenAPI, at an `https` address that `rdk fetch` can read. The file in `ses-mail`'s repo will do, as
    the API needn't serve it. If the call that `receive` uses changes there, `jmail-email`'s pull requests fail until it
    takes the new document.
  - **The call, in the document:** it has an `operationId`, which `receive`'s connection names. Its `security` is one scheme,
    with `type: http` and `scheme: aws4-hmac-sha256`. rdk refuses the connection for a call that is open, or that shows
    its login only in an `x-amazon-*` key.
- **Not settled: which goes first in prod** (step 3.22). `jmail-email`'s plan for prod fails until `ses-mail` publishes the
  endpoint there. But `ses-mail` turns on the endpoint and [the rule](#2-a-rule-to-jmails-queue) with one setting, and with
  it on, its deploy fails until `jmail-email`'s queue is there. One way out is for `ses-mail` to turn on the endpoint
  before the rule, with a setting for each. Test doesn't have the problem, as its queue came first.

## 4. Published addresses

- **Why:** so that neither repo builds the other's names.
- **Scope:** the endpoint's URL and ARN, in SSM Parameter Store. An address only, never data. In 0.3, also the
  topics that carry bounces and complaints.
- **Where:** `/published/<env>/ses-mail/raw-email/url` and `/arn`, as plain `String`s. That is where rdk's
  `external-api` looks for them, and it needs both. `<env>` is the name of the jmail environment that reads it.
- **Their form,** which rdk checks: the URL is `https://` and the host in small letters, with nothing after it, not even a
  slash. The ARN is `arn:aws:execute-api:<region>:<account>:<api-id>`, with no stage or path. It isn't the API's own
  `apigateway` ARN. Both must be of the same API.
- **Done when:** `jmail-email` deploys with no name of `ses-mail`'s resources typed into it, only the
  project `ses-mail` and the address `raw-email`.

## 5. Retry for 24 hours

- **Why:** the existing targets give up after 2 retries or 1 hour. If jmail's queue refused events for
  longer than that, through a wrong policy say, mail would miss jmail.
- **Scope:** on the new jmail target only: events kept for 24 hours and up to 185 attempts, which are
  EventBridge's own limits. A dead-letter queue that `ses-mail` owns, kept 14 days. An alarm on any message in
  it, and a written way to send them on again. Sending one twice is harmless, as core recognises it.
- **Status:** done in test, and tried with real emails. With the permission to jmail's queue removed, an email still
  reached Gmail, its event went to the dead-letter queue, and a temporary copy of the first alarm fired. With the
  permission restored, `ses-mail`'s script resent the event and it arrived unchanged.
  - **A refusal isn't retried.** EventBridge puts an event straight in the dead-letter queue when permission is refused or
    the queue is missing. The 24 hours is only for passing faults. So email missed that way arrives only once
    someone resends it.
  - **Resending is by hand,** with a script, within 14 days, as `ses-mail`'s
    [operations page](https://github.com/jarrod-lowe/ses-mail/blob/main/docs/OPERATIONS.md#resending-events-to-jmail)
    says. It sends straight to jmail's queue, so Gmail and the kept events aren't touched.
  - **No subjects are held.** EventBridge puts only the `jmail` block in the dead-letter queue. It does hold recipient
    addresses. AWS doesn't document this; it was seen in test.
  - **Three alarms,** which only prod will have, as monitoring is off in test: any message, a message there for 7 days, and
    EventBridge failing to write to the queue. The last two haven't been tried.
- **Optional:** the bounce target still gives up after 2 retries or 1 hour, and its dead-letter queue doesn't let
  EventBridge write to it. The owner left that out of this change (2026-12-30). The Gmail target already
  retries for 24 hours.
- **Done when:** with permission to the queue removed and then restored, the email still arrives, and a
  message in the dead-letter queue raises the alarm.

## 6. Stop hiding errors

- **Why:** this was the one known gap in "never lose a message". The router reported success even when a
  record failed or EventBridge refused an event, so nothing retried and nobody was told. The raw email
  stayed in the bucket, but jmail would never have heard of it.
- **Status:** done. On 2026-12-30 each of the three failures was forced in test with a real email. The router
  tried each email three times, over about 3 minutes, and then put it in its dead-letter queue. An alarm copied
  from prod's fired. With the causes fixed, a replay delivered all three to Gmail.
- **How the refusal was forced:** by taking away the router's permission to send events, which refuses the whole
  call. EventBridge refusing only some events in a call is covered by `ses-mail`'s unit tests.
- **Alarms are in prod only.** Test has the dead-letter queue but no alarm on it, as monitoring is off there.
- **Replaying is by hand**, within 14 days, as `ses-mail`'s
  [operations page](https://github.com/jarrod-lowe/ses-mail/blob/main/docs/OPERATIONS.md#replaying-the-router-dlq)
  says.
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

## 8. Send stored events again

- **Why:** while jmail is being built its data may be wiped. The stored email alone isn't enough to refill it,
  as it doesn't record SES's results or the full list of recipients.
- **Scope:** keep the fields of [the event](#2-a-rule-to-jmails-queue), but with every recipient, for each email,
  for 90 days, as long as the raw email. A command sends the last N days of them to jmail again, only for email whose rule has
  `deliver-to-jmail` now, and only for the recipients whose rule does.
- **Status:** events are kept for every email handled from about 10:39 on 2026-12-30 (NZDT). They are JSON objects
  in `ses-mail`'s own bucket, in the shape its
  [architecture page](https://github.com/jarrod-lowe/ses-mail/blob/main/docs/ARCHITECTURE.md#event-keeper-lambda)
  gives. The command is step 4.6 of the plan.
- **The command works in test.** It is a script in `ses-mail`, run by hand, as its
  [operations page](https://github.com/jarrod-lowe/ses-mail/blob/main/docs/OPERATIONS.md#refilling-jmail) says.
  After core in test was emptied, it sent all 10 emails that its rules give jmail, and core stored each one. The second run
  changed no message, thread, list or file. None of test's email was spam or a virus, so only unit tests show that such
  mail is left out. Settled with the owner (2026-12-30):
  - It only counts, unless told to send.
  - It leaves out the canary's emails. They come every hour, and old ones prove nothing.
  - It sends at full speed. In a large refill, new email waits its turn, and the alarm for messages that wait 15
    minutes may go off.
- **Take care:** what is kept holds recipient addresses, so it needs the same care as the email.
- **Done when:** run twice, it leaves one copy of each email in jmail, and nothing dropped as spam or a virus
  is sent.

## What doesn't change

**The old JMAP route gets no work** (the owner, 2026-12-26): jmail replaces JMAP. Don't fix its
`deliver-to-jmap` action, queue or Lambda, and don't copy them, as they write straight into the old
core's table.

`ses-mail` still receives and sends the mail, decides routing, and drops or bounces mail that fails its
spam and virus checks, or SPF or DKIM, which never reaches jmail. A DMARC failure is
dropped only if the sender's policy is `reject`. With any other policy it arrives, and jmail marks the
sender as not verified. Sending (0.3) may add to this list.
