# jmail-email

Everything that is true only of email. Move this page to the `jmail-email` repo when that exists.
It relies on the [contract](TYPE-CONTRACT.md) and nothing else of core's.

**In 0.1 it has no database.** It is a queue and one Lambda, because `ses-mail` holds the raw email and
the queue holds the delivery until core has both. A table arrives in 0.3, to track what is being sent.

## Receiving

`ses-mail`'s bus → a rule → the `jmail-email-receive-<env>` queue (standard, kept 14 days) →
`receive`. The queue belongs to `jmail-email`.

1. **Find the accounts.** For each recipient, ask core for the exact address, then the one with its
   `+tag` removed, then `*@domain`. Group recipients by account. A recipient nobody owns goes to an
   `unrouted` queue with an alarm, and doesn't hold up the others.
2. **Fetch the raw email.** Ask `ses-mail`'s endpoint for a short-lived link, then download to temporary
   disk. This repo has no permission on `ses-mail`'s bucket. Read headers from the email, not from the
   event, which can cut them short.
3. **Parse** (below), once, whatever the number of accounts.
4. **For each account:** `prepare`, upload to the links it returns, `commit`.
5. Acknowledge only when every account has succeeded. Report failures by `messageId`: the old
   deliverer used `receiptHandle`, which only worked because it took one message at a time.

An email that can't be parsed is still stored: the raw file, whatever headers can be read, and the
`lossy` hint. Losing mail is worse than showing it badly.

## What email supplies

| Contract field | Rule |
| --- | --- |
| `dedupeKey` | `Message-ID` plus a hash of the body. Without a `Message-ID`, a hash of the whole raw email. The body is included so that someone reusing a known ID can't hide a real email |
| `deliveryId` | The SES message ID |
| `sortAt` | When SES received it |
| `threading.own` | This `Message-ID` |
| `threading.joins` | `In-Reply-To`, then `References` from last to first. At most 10: the first and the last 9 |
| `threading.weak` | The subject without `Re:` and similar, on every email. `search` is set only for a reply that has neither header. 30 days, with a shared participant |
| Address value | Lowercased, with an internationalised domain in its ASCII form. The `+tag` is kept |
| `hints.bulk` | `List-Unsubscribe`, `List-Id` or `Precedence: bulk` |
| `suggestLabels` | `inbox` |
| `detail` (`email/1`) | Selected headers, MIME structure, authentication results, `Reply-To`, mailing list and unsubscribe links, calendar parts |

**Files:** `raw` (the original, `message/rfc822`), each attachment and inline image, any body too
long for `content.json`, and `content.json` itself.

## Parsing

- MIME tree, every charset with a fallback, encoded headers, address lists and dates. The old
  parser, `charset` and `headers` packages are the starting point.
- **HTML for display:** an allowlist sanitiser removes scripts, forms, frames and event handlers.
  Remote images are disarmed, so the client can load them on request, which stops tracking. Inline
  images point to file IDs. The original stays in `raw`.
- **Text for search and summaries:** two versions, with and without quoted replies and signatures.
  Text a person can't see is removed from both. The rules are in `spikes/summary/`, which is a
  record to learn from, not code to import.
- **A better parser later:** run the raw files through it again and replace the content with
  `PUT …/content`. Core then re-indexes and re-summarises.

## What `ses-mail` has to change

None of this is done, and `ses-mail` is a separate project.

1. **A `deliver-to-jmail` action** in the router, listing recipient addresses with no account or
   mailbox. **Deploy that before writing any rule that uses it:** today an unknown action raises an
   error that is swallowed, and the message goes to no handler at all.
2. **A rule** that sends a small event to the jmail queue: version, SES message ID, recipients, time
   received, canary ID. Not the bucket or key, which are `ses-mail`'s business. No subject or headers,
   so no queue holds mail content.
3. **An endpoint for the raw email,** owned by `ses-mail`: given an SES message ID, it returns a link
   that lasts about 10 minutes. A small Lambda with an IAM-protected function URL is enough. The link
   can't travel in the event, as it would expire while the event waits in a queue. Its EventBridge
   role also needs permission to send to jmail's queue.
4. **Retry for 24 hours**, not one, with a dead-letter queue and an alarm.
5. **Stop swallowing errors.** The router reports success even when a record fails or an event
   isn't published, so a message can vanish before jmail hears of it. **This is the one known gap in
   "never lose a message".** The fix belongs in `ses-mail`, as does any check of its bucket against what
   it handed over.
6. **SSM parameters** for the addresses of its bus and that endpoint. `ses-mail` keeps raw mail for 90
   days, which bounds how far back a replay can go.
7. **The canary** calls `messages:lookup` to confirm the email arrived with the `inbox` label, and
   needs its own status field beside Gmail's.

**Everything the two share is an entry point:** `ses-mail`'s endpoint, bus and (in 0.3) outcome topics,
and `jmail-email`'s queue. Neither reads the other's stored data.

Gmail and jmail can both receive the same address already, as a rule may hold several actions.

## Importing from Gmail (a later version)

Reading a Takeout archive will belong to this repo, storing it to core.
[Not to be planned now](DATA-MODEL.md#import-a-later-version).

## Sending (0.3)

Drafts, replies, the undo window and thread placement are core's. On `action.requested` with `send`:

1. Load the draft and its files from core's endpoint, and check the sender address belongs to the
   account.
2. Build the MIME, with `In-Reply-To` and `References` from the message replied to, and upload it as
   `raw`.
3. Record the attempt in the `jmail-email` table, then send through SES with `ses-mail`'s
   configuration set.
4. Report `done`, with the SES message ID and this message's thread key, so replies find the thread.
5. `outcomes` subscribes to `ses-mail`'s bounce and complaint topics and reports them against the
   sent message.

Whether this calls SES itself or asks `ses-mail` to send can wait for 0.3. Both fit the contract.
