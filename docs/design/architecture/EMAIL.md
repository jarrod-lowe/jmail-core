# jmail-email

Everything that is true only of email. Move this page to the `jmail-email` repo when that exists.
It relies on the [contract](TYPE-CONTRACT.md) and nothing else of core's.

**In 0.1 it has no database.** It is a queue and one Lambda. A table arrives in 0.3, to track what
is being sent.

## Receiving

`ses-mail`'s bus → a rule → the `jmail-email-receive-<env>` queue (standard, kept 14 days) →
`receive`. The queue belongs to `jmail-email`.

1. **Find the accounts.** For each recipient, ask core for the exact address, then the one with its
   `+tag` removed, then `*@domain`. Group recipients by account. A recipient nobody owns goes to an
   `unrouted` queue with an alarm, and doesn't hold up the others.
2. **Fetch the raw email** from `ses-mail`'s bucket to temporary disk. Read headers from it, not from
   the event, which can cut them short.
3. **Parse** (below), once, whatever the number of accounts.
4. **For each account:** `prepare`, upload, `commit`.
5. Acknowledge only when every account has succeeded. Report failures by `messageId`: the old
   deliverer used `receiptHandle`, which only worked because it took one message at a time.

An email that can't be parsed is still stored: the raw file, whatever headers can be read, and the
`lossy` hint. Losing mail is worse than showing it badly.

## What email supplies

| Contract field | Rule |
| --- | --- |
| `dedupeKey` | `Message-ID` plus a hash of the body. Without a `Message-ID`, a hash of the whole raw email. The body is included so that someone reusing a known ID can't hide a real email |
| `deliveryId` | The SES message ID |
| `sortAt` | When SES received it. For imports, the date in the newest `Received` header, then `Date` |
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
2. **A rule** that sends a small event to the jmail queue: version, SES message ID, bucket, key,
   recipients, time received, canary ID. No subject or headers, so no queue holds mail content.
3. **Permissions:** its EventBridge role may send to the queue, and `receive` may read
   `emails/*`. The bucket uses S3's own encryption, so no key access is needed.
4. **Retry for 24 hours**, not one, with a dead-letter queue and an alarm.
5. **Stop swallowing errors.** The router reports success even when a record fails or an event
   isn't published, so a message can vanish before jmail hears of it. **This is the one known gap in
   "never lose a message".** Until it is fixed, a daily check in `jmail-email` can compare the raw
   bucket's routing tags with what core has stored.
6. **SSM parameters** for its bucket and bus. Mail is kept there 90 days, which bounds how far back a
   replay can go.
7. **The canary** calls `messages:lookup` to confirm the email arrived with the `inbox` label, and
   needs its own status field beside Gmail's.

Gmail and jmail can both receive the same address already, as a rule may hold several actions.

## Importing from Gmail

A Step Functions job in this repo, over a Takeout archive uploaded to this repo's own bucket.

1. Index the archive: where each message starts, its IDs, date, labels and size.
2. Group everything into threads from the headers alone.
3. Parse and upload in parallel, then [send whole threads](DATA-MODEL.md#import) from one writer for each account.

Gmail labels become jmail labels. `X-GM-THRID` gives Gmail's own grouping, used when headers don't
settle it. An email that also arrived through SES has the same `Message-ID` and usually the same
body, so it is stored once. If Gmail altered the body it is stored twice in one thread, which is
acceptable.

## Sending (0.3)

Drafts, replies, the undo window and thread placement are core's. On `action.requested` with `send`:

1. Load the draft from core, and check the sender address belongs to the account.
2. Build the MIME, with `In-Reply-To` and `References` from the message replied to, and upload it as
   `raw`.
3. Record the attempt in the `jmail-email` table, then send through SES with `ses-mail`'s
   configuration set.
4. Report `done`, with the SES message ID and this message's thread key, so replies find the thread.
5. `outcomes` subscribes to `ses-mail`'s bounce and complaint topics and reports them against the
   sent message.

Whether this calls SES itself or asks `ses-mail` to send can wait for 0.3. Both fit the contract.
