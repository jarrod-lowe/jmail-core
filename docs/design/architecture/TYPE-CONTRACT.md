# The contract between core and a message type

A type repo and core meet in three places, and nowhere else.

**For the manifest, the envelope and `content.json`, the source of truth is the JSON Schemas in the [`contract`
module](../../../contract/README.md).** This page explains them. The other shapes here are still only the design, until
`contract` has them too. So are some [fields of the manifest](#fields-that-come-later).

| | Direction | Through |
| --- | --- | --- |
| 1. Registration | type → core | HTTPS `/sys/v1/types/<type>/manifest`, IAM-signed, when a function of the type's starts |
| 2. Calls | type → core | HTTPS `/sys/v1/types/<type>/…`, IAM-signed |
| 3. Events | core → type | EventBridge bus, to a queue the type owns |

**Neither side touches the other's storage.** That covers tables, buckets, vector indexes, queues'
contents and stored parameters. Everything goes through an entry point the owner provides, so the
owner can change how it stores things without telling anyone.

- **A short-lived link from an owner's endpoint is allowed.** The caller treats it as opaque: a
  method, a URL and headers, to use as given. It must not parse it, build one, or assume S3.
- **SSM holds addresses only:** an owner publishes where its own entry points are (API URL, bus ARN).
  Never data or configuration for another repo to read.
- **How it is enforced:** a type's role has no permission on any core store, and a CI check on
  each repo's Terraform fails if it names another repo's bucket, table or index.

## 1. Registration

**One of the type's own functions sends its manifest to core, and not its deploy** (the owner, 2026-12-30). rdk's
pipeline can't call an API that asks for an IAM signature. The manifest is built into the function, and `typekit`
sends it.

- **A type whose function commits its messages registers when a new copy of that function starts,** before it handles
  anything. For email that is `receive`. A deploy starts new copies, so core has the new manifest before the first
  message that needs it. If core answers that it doesn't know the type, as after a wipe, the function registers and tries
  again.
- **A type with no such function,** such as a note, has a small one that only registers, on a schedule, each hour.
- **CI checks the manifest first,** with `contract`, so a pull request with a bad one fails. Core checks it again, as
  only core can see that `audience` has changed.
- **If core refuses it, the last good one stays in use.** The function logs that and carries on.
  **There is no alarm for it** (the owner, 2026-12-30), as rdk has none for a line in a log. If there has never been a good
  one, core refuses the type's messages. They are tried again, and then set aside, which does set off an alarm.
- **Sending the same one again changes nothing.**
- **If a stored one can't be read,** clients get the other types without it, and core logs an error with the type's name.

**Core keeps no copy of a manifest in memory.** `ingest` reads the type's from the table for each `prepare` and `commit`,
and `api` reads them all for `startup`, `words`, `rule-parts` and a rule that is saved. Both get the latest (2026-12-30). So
a new manifest counts from the next call on. (**This supersedes** re-reading them all every 5 minutes, with an extra read
before core drops a [variable](#variables) that it doesn't know.)

```json
{
  "type": "email",
  "contractVersion": 1,
  "icon": "envelope",
  "tone": "plain",
  "audience": "participants",
  "addressKinds": ["email"],
  "detailSchema": "email/1",
  "summarise": true,
  "variables": [
    { "key": "scan", "kind": "choice", "values": ["clean", "spam", "virus", "unsure", "unchecked"] },
    { "key": "list", "kind": "text" }
  ],
  "words": {
    "en": {
      "name": "Email",
      "count": "{count, plural, one {# email} other {# emails}}",
      "about": "Gives what only an email has: its mailing list, and what the checks for spam and viruses found.",
      "variable.scan": "scan",
      "about.variable.scan": "What the checks for spam and viruses found. It is unsure if they couldn't tell, and unchecked if one didn't work.",
      "variable.scan.clean": "clean",
      "variable.scan.spam": "spam",
      "variable.scan.virus": "virus",
      "variable.scan.unsure": "unsure",
      "variable.scan.unchecked": "unchecked",
      "variable.list": "list",
      "about.variable.list": "The ID of the mailing list that it says it is from, such as club.example.com. Missing if it isn't from one."
    }
  }
}
```

**That is all that a manifest can have now.** Only `addressKinds`, `detailSchema`, [`variables`](#variables) and
[`compose`](#a-form-to-create-one), which the example hasn't got, may be left out: `addressKinds` for a type with no addresses. **Unknown fields are refused, at every level,** and so are unknown phrases, or a misspelt one
would pass. So core must know a new field before any type sends it.

**The request is the manifest, and the answer is 204 with no body.** If core refuses it, the answer names the place:

| Status, `kind` | When | `fields` |
| --- | --- | --- |
| 400 `invalidRequest` | It breaks the contract. Or its `type` isn't the one in the path, so that a type can't register as another. Or that is [the name of a module of core's](MODULES.md#the-manifest), or one that is kept for rules | The place in the manifest, such as `/words/en/count` or `/type` |
| 409 `conflict` | The type is registered with another `audience` | `/audience` in the body |

### Fields that come later

These are still only the design. Each is added to `contract` with the step that needs it, so a manifest that has one
now is refused. For email they are as below. `sends` and `untilDone`, in the table after it, are for other types.
**[`compose`](#a-form-to-create-one) is here now** (11.8). It supersedes the one that was in this example, with `subject`, `html`,
`roles` and `maxBytes`.

```json
{
  "actions": ["send"],
  "settings": false,
  "words": {
    "en": {
      "replyTo": "Reply by email to {name}",
      "replyAll": "{count, plural, one {Reply by email to # person} other {Reply by email to # people}}"
    }
  }
}
```

### What the fields say

Core passes the public parts to clients at startup: everything above except `contractVersion`, `detailSchema`,
`summarise`, `variables`, which [an editor of rules](RULES.md#what-a-rule-can-be-made-of) gets, and `words`, which has [its own
call](PROTOCOL.md#languages). **A client names no type either.** The
manifest says enough to handle any type, so a new one needs no client release. A client may do more with a `detail` it
knows.

| Field | Says | A value that a client doesn't know means |
| --- | --- | --- |
| `icon` | The name of a picture, from a list in `contract`: `envelope`, `message` or `pen` for now | Nothing |
| `tone` | What the message means, from a list in `contract`: `plain` or `private` for now | `plain` |
| `audience` | Who can ever see it: `participants`, or `account` for [private types](#private-types) | `account` |
| `compose` | That a user can create one, and [what the form has](#a-form-to-create-one). Absent for a type that can't, such as RSS, and for email until 0.3 | – |
| `compose.finish` | `send`: the type carries out a `send` action. `save`: [core stores it](#types-that-only-save) | That client can't create one |
| `sends` (later) | `true` if saving one leads to something being sent. A [rule can't add one](RULES.md#later-sending). Absent means `true`, unless the type is private and saves | – |
| `untilDone` (later) | `true` if a message is [on its thread's row until it is done](ORGANISING.md#messages-to-be-done). Only for a private type that saves | An ordinary message |

- **`summarise`** says whether the type's messages have text worth summarising. Core's [starting rule
  "Summarise"](RULES.md#the-starting-rules) reads it, as core names no type, and [other rules](RULES.md#summaries) can
  leave messages out. With it off, nothing of that type is summarised, whatever a rule says.
- **A type says what it means, never how it looks.** No colours, CSS classes or drawings. So a new look needs no
  type's deploy, and a client that isn't a web page can use the same manifest.
- **Core refuses a value it doesn't know,** as a bad manifest. The last column is for an old client
  meeting a newer list.
- **What an account can do** is separate, as it differs between accounts: one with no email address
  can't send email. Startup gives that [for each account](PROTOCOL.md#message-types).
- At most 256 KB, nearly all of it for `words`.

### A form to create one

Settled with the owner on 2027-01-02, and built in 11.8. **A type with `compose` can be created by a user, and a client makes
the form from that and the words alone.** For email it would be:

```json
{
  "compose": {
    "finish": "send",
    "attachments": true,
    "fields": [
      { "field": "to", "kind": "addresses", "required": true, "maxItems": 50, "addressKinds": ["email"] },
      { "field": "cc", "kind": "addresses", "maxItems": 50, "addressKinds": ["email"] },
      { "field": "bcc", "kind": "addresses", "maxItems": 50, "addressKinds": ["email"] },
      { "field": "subject", "kind": "line", "maxLength": 1000 },
      { "field": "text", "kind": "text", "formats": ["text/plain", "text/html"] }
    ],
    "addressFormats": { "email": "email" }
  }
}
```

- **`field` is what it means to core, and `kind` is what a client shows.** So a client can show a field that it has never heard
  of. Each field has one kind that fits:

| `kind` | Is | Fields | Its own settings |
| --- | --- | --- | --- |
| `line` | One line | `subject` | `maxLength` |
| `text` | A longer text | `text` | `maxLength`, `formats` |
| `addresses` | A list of addresses. With a `maxItems` of 1, it is one | `to`, `cc`, `bcc` | `maxItems`, `addressKinds` |

- **It is a short list of fields that core knows, and not a JSON Schema for each type.** Core stores what is saved without the type's
  code, so it has to know which field is the subject. A schema says only what is valid. The limits have JSON Schema's names.
- **`text` is always there,** and always takes `text/plain`, so that the simplest client can write any type. `formats` are
  media types, the one that the type likes best first. So far there is only `text/html` besides.
- **A type that saves can't take `text/html` yet.** HTML has to be made safe before it is stored, and core can't do that.
- **`addressFormats` says what each kind of address looks like:** a [format of JSON
  Schema](https://json-schema.org/draft/2020-12/json-schema-validation#section-7.3), such as `email`, `idn-email` or `uri`. A client
  that doesn't know one takes any text, and the type has the last word when it sends. Every kind in the fields has one.
- **A client sends addresses, and never a contact.** A contact can have several, or a whole domain. So a later change to a
  contact never changes who a draft goes to.
- **A limit that is left out is core's:** 1,000 characters for a line, 50,000 for a text, and 1,000 addresses. So much text
  always fits in `content.json`, which has it up to three times. In HTML, it is the source that is counted.
- **`attachments` is a yes or no,** and left out means no. Uploading comes in 12.3, and so does a limit on their size.

**Registration fails** if the type is [private](#private-types) and sends, if it sends and has no `to`, if it saves and has
`to`, `cc` or `bcc`, or if a field or a format is there twice.

**Its phrases have no placeholders.** `en` needs the first three, and a type with no `compose` can't have any:

| Phrase | Is |
| --- | --- |
| `create` | What starts one, such as "Write an email" |
| `finish` | What saves or sends it, such as "Send email" |
| `addressKind.<kind>` | The name of each kind of address in the fields, such as "Email address" |
| `field.<field>` | The type's own name for a field, such as "What needs doing?" for the text of a next step. If there is none, a client uses [core's](PROTOCOL.md#languages) |

### Variables

Details of a message that a [rule](RULES.md) can match. Core never reads `detail`,
so a type hands these over separately. **They make the type a [module](MODULES.md#a-message-types-own) like any
other,** registered in the same way. The difference is that it has read the message already, so core never calls it.

**A type's own** are read in a rule with `run` and the type's name, as in `run` email, which gives `email.scan`. Built in 6.13:

- **The manifest lists them, at most 20:** a `key`, a `kind`, and for a `choice` all its `values`, at most 50. A kind is `text`,
  `choice`, `yesNo` or `number`. `address` and `date`, a day such as `2027-02-14`, come when something needs them. A key and a
  value are a small letter and then up to 39 letters and digits.
- **Its `words` name each one,** with a sentence on it for [an editor of rules](RULES.md#what-a-rule-can-be-made-of):

| Phrase | Is |
| --- | --- |
| `about` | A sentence on all of them together |
| `variable.<key>` | The name of one |
| `about.variable.<key>` | A sentence on it |
| `variable.<key>.<value>` | The name of a value of a choice |

- **`en` needs all of these,** and a type with no variables can't have any. Core hands them on as they are, so they are plain text
  with no placeholder, `{`, `}` or `''`. The same goes for the `name` of a type that has variables, as it is the module's.
- **Each message carries its own** in the envelope: `"variables": { "scan": "clean" }`. At most 20, of 500 characters each.
- **Core leaves out one that isn't as the manifest says, and stores the message.** That is one that isn't listed, is of another
  kind, or is a value that the choice doesn't have. It logs an error with the names, and no value, as a stranger could have
  written that. That a choice could have a value without a name is **superseded**.
- **One that is added to a manifest later exists only on messages that arrive after that** (the owner, 2027-01-01). Nothing fills in
  the older ones.

**Two are common to every type,** and read with `run` message, as `message.suspect` and `message.automatic`. Core names
and words them, so no manifest lists them or uses their names. One that is left out is `false`:

| | `true` when | [Starting rule](RULES.md#the-starting-rules) that uses it |
| --- | --- | --- |
| `suspect` | The type thinks the message is forged or spam | "Suspect mail": it starts a thread of its own, in spam |
| `automatic` | It is an out-of-office reply or similar | "Answers": it doesn't bring a waiting thread back |

**A stranger can write what most variables are taken from.** So [little can be done with one](RULES.md#values): it may
make a rule match, be stored as a tag, or be a date within a limit. `suspect` is the type's own judgement, never the
message's word.

### Words and languages

Everything a person reads must be translatable, though only English is written for now. **Each service
keeps its own words, in every language it has** (the owner, 2026-12-27): a type in its manifest, core in
its own repo. `jmail-web` holds only the words of its own screens. So a new phrase or language ships
with the service it belongs to, and no two repos have to change together.

- **A client asks for one language** and gets [every service's words in it](PROTOCOL.md#languages). It
  never receives the whole set.
- **`words` is keyed by language tag** (BCP 47, such as `en`, `mi` or `pt-BR`): a language, and maybe a script and a
  region. Only the canonical form is taken, so `en-us` is refused, as `en-US` would be the same language twice.
- **`en` is required and must be complete,** or registration fails. Any other language may leave phrases out. A type's
  phrases are `name`, `count`, and those of [its variables](#variables) and [its form](#a-form-to-create-one). The fields that come later add more.
- **Core fills the gaps, phrase by phrase:** the language asked for, then the same without its region, then
  `en`. So `zh-Hant-TW` falls back to `zh-Hant`, but not to `zh`, which may be another script. Services will gain languages
  at different times, so a screen may be mixed for a while.
- **Whole phrases, never pieces.** "Reply by email to {name}" is one phrase. It can't be built from "Reply by" and a
  type's name, as word order, gender and plurals differ between languages.
- **Placeholders and plurals use ICU MessageFormat,** as libraries exist for every platform we might use.
  `contract` lists each phrase's placeholders. Registration fails if a phrase, in any language, adds or drops one. Only
  `{name}` and `{name, plural, …}` are used, so that every client can fill in every phrase.
- **A plural uses only the options that its language has,** and always `other`. A number such as `=1` can be used in any
  language. CLDR, where the library's rules come from, has none for some languages, Māori among them. There only
  `other` and numbers are allowed: `{count, plural, =1 {…} other {…}}`.
- **Phrases are plain text.** A client never treats them, or what fills them, as HTML.

### Private types

A type with `"audience": "account"`, such as a note, is seen only inside the account. **Core enforces
this, and doesn't rely on the client:**

- The audience is stored on each message when it is committed. A later manifest can't make old ones
  public, and core refuses a manifest that changes a registered type's `audience`.
- Registration fails if a private type has a `finish` of `send`. Once there are `actions`, it can't have those either.
- Core refuses a draft that replies to, quotes or forwards a private message, or that takes a file from
  one. The draft must name its sources.
- No event about a private message goes to another type.

**The limit:** core can't recognise private words that a person pastes into an email, or that a faulty client copies
in without naming the source. So it can't promise that private words never go out, and only a client can make that
mistake less likely. `audience` and `tone` tell it which messages are private.

### Types that only save

With `"finish": "save"`, creating a message involves nobody outside, so core does it alone. The
client calls [`POST /messages`](PROTOCOL.md#calls), which may ask for a thread, and core commits it through
the usual path, with the `Idempotency-Key` as its `dedupeKey`. No type code runs, which keeps
[invariant 3](README.md#invariants).

**Nothing is handed to the type, not even to do nothing** (the owner, 2027-01-02). Otherwise a note's repo would need a
queue and a function, which could only fail.

**So a note's repo is little more than its manifest.** It still has one, as core names no type. The same repo,
`jmail-note`, registers a second type for [next steps](ORGANISING.md#messages-to-be-done), with `untilDone`. They are
two types and not one with a choice, so that each has its own icon, words and count, and a client needs to know about
neither. Next steps have `summarise` off, as the thread's row has the newest anyway.

**A [rule](RULES.md#adding-a-message) can add a message of such a type too,** if it is private.

## 2. Intake calls

All repeatable. A type keeps its source item until `commit` succeeds. A type in Go makes the first three with
[`typekit`](../../../typekit/README.md).

| Call | Does |
| --- | --- |
| `POST …/addresses:resolve` | Takes 1 to 10 candidate addresses in order (exact, normalised, `*@domain`), returns the first match's account or none. [Its shapes](#looking-up-an-address) |
| `POST …/accounts/{acct}/messages:prepare` | Takes the dedupe key and a list of files. Returns the message ID, whether it already exists, and a short-lived upload link for each. [Its shapes](#preparing-a-message) |
| `POST …/accounts/{acct}/messages:commit` | Takes the envelope. Returns message ID and thread ID. [Its shapes](#committing-a-message) |
| `PUT …/accounts/{acct}/messages/{id}/content` | Replaces `content.json` with a new version, for a better parser or sanitiser |
| `GET …/accounts/{acct}/messages/{id}`, `…/settings` | Reads a message or draft of this type (its files as short-lived links), or its settings |
| `POST …/accounts/{acct}/actions/{id}:report` | [Reports](#4-actions-and-reports) how an action went |
| `POST …/messages:lookup` | Finds a message by address and canary ID, among the newest at that address, with its labels. For [`ses-mail`'s canary](SES-MAIL-CHANGES.md#7-the-canary-checks-jmail), which needs no knowledge of email's thread keys |

**Errors:** `invalidRequest` (don't retry: set it aside), `notFound`, `conflict` (start again from `prepare`) and
`serverFail` (retry). **For a type that isn't [registered](#1-registration),** `prepare` and `commit` answer `conflict`
with `"fields": [{ "in": "path", "name": "type" }]`: register, then start again. No other `conflict` of theirs has
`fields`. `addresses:resolve` answers any type. An account over quota still accepts incoming messages, and raises an
alarm.

### Looking up an address

```json
{ "addresses": [{ "kind": "email", "value": "me+shop@example.com" }, { "kind": "email", "value": "me@example.com" }] }
```

The answer is `{ "account": "…" }`, or `{}` if nobody owns any of them.

- **The first one that anybody owns decides,** even if others that come later have other owners.
- **Core compares them exactly,** and knows nothing of tags, domains or capital letters. So an address has to be claimed
  in the form that its type looks up, such as [in small letters for email](EMAIL.md#what-email-supplies).
- **An address over [DynamoDB's limit](DATA-MODEL.md#directory-rows) belongs to nobody,** as it can't be claimed. That is
  not an error.

### Preparing a message

```json
{ "dedupeKey": "…", "files": [{ "id": "raw", "role": "raw", "size": 5120, "sha256": "…", "mediaType": "message/rfc822" }] }
```

The answer for a message that core doesn't have yet:

```json
{ "messageId": "…", "exists": false, "expiresAt": "2026-12-30T00:15:00Z",
  "uploads": [{ "id": "raw", "url": "https://…", "headers": [{ "name": "If-None-Match", "value": "*" }] }] }
```

- **List every file,** `content.json` among them, whose role is `content`. The other roles and the IDs are the
  envelope's. A file's name comes only with the envelope. At most 1,001 files, of up to 5 GB each, which is all that S3
  takes in one upload.
- **Core keeps the list** in the [`PREP` row](DATA-MODEL.md#account-rows-settings-log-and-jobs), and `commit` takes each
  file's size, hash, media type and charset from there. So what core records is what S3 checked.
- **Give a text's `charset` if you know it,** such as `windows-1252`. S3 stores the file with it, so that whoever opens
  the file can read it. A media type has no other parameters.
- **To upload a file, `PUT` it with every header given.** S3 refuses anything but the size and hash that were promised,
  and answers 412 if the file is there already, which is a success. It never replaces one.
- **The links work until `expiresAt`:** 15 minutes, or less if the credentials that signed them end sooner. Call
  `prepare` again for new ones. It gives the same message ID.
- **For a message that core has stored,** the answer has only its ID and `"exists": true`. Go straight to `commit`,
  which records the second delivery.
- **An account that doesn't exist is `notFound`,** and nothing is saved.

### Committing a message

The request is [the envelope](#the-envelope). The answer, once core has the message for good, is
`{ "messageId": "…", "threadId": "…" }`.

- **Upload every file first.** Core stores the message only if the envelope has exactly the files that `prepare` was
  last promised, with the same roles, and all of them are there. Otherwise the answer is 409 `conflict`: call `prepare`
  again, and upload what it gives links for.
- **`content.json` is checked too.** If it isn't gzipped, or isn't as `contract` says, the answer is 400
  `invalidRequest`, with `/content` as the place. Trying again won't help.
- **So is what core can't store:** a `sortAt` before 1970, or a number in `variables` that isn't 0 and is under 1e-130 or
  over 1e125 in size.
- **An account that doesn't exist is `notFound`.**
- **It is safe to repeat at any time,** as after a lost answer. A repeat gets the same answer.
- **For now core doesn't check that the message was purged.** That comes in step 9.3 of the
  [plan](../IMPLEMENTATION-PLAN.md).

### Message ID and duplicates

`messageId = base32(SHA-256(account, type, dedupeKey))`, cut to 26 characters, in lowercase. Each
part is hashed as its length in bytes, a colon, and itself, such as `7:madeup1`, so no two messages are hashed alike.
Clients treat it as opaque. Because it is fixed by the content, file names and rows are the same on every retry.

`commit` on a message that exists:

- **`deliveryId` must hold nothing private,** such as an address, a name or a subject. It is the
  [`correlationId`](README.md#running-it), so it goes in logs and events as it is. Core can't check that, as it is up to 256
  characters of any text. A random ID that the source gave is best.
- **A `deliveryId` seen before** (the last 20 are kept): a retry. Nothing changes, and the stored result
  is returned.
- **New `deliveryId`:** a second real delivery. Core adds the delivered address. **No [rule](RULES.md) runs, whether
  the first one arrived or you sent it** (proposed). So mail to yourself stays in the thread that your own rules chose,
  and nobody can do anything to your mail by sending you a copy of it.
- **A copy the type marks `suspect` needs its own `dedupeKey`,** so it is a separate message. Otherwise a
  forged copy could move the real one into spam or, arriving first, take its place there.
- **Purged, or being purged:** refused for 90 days by a tombstone, so a replayed queue can't bring back
  deleted mail. The type treats this as success.

### The envelope

```json
{
  "contractVersion": 1,
  "dedupeKey": "…",
  "deliveryId": "…",
  "direction": "in",
  "sortAt": "2026-12-26T08:20:00Z",
  "senderVerified": "yes",
  "title": "…",
  "preview": "…",
  "participants": [
    { "role": "from", "address": { "kind": "email", "value": "a@example.com" }, "name": "A",
      "domains": ["example.com"] },
    { "role": "to", "address": { "kind": "email", "value": "me@example.com" } }
  ],
  "deliveredTo": ["me@example.com"],
  "threading": {
    "own": "mid:…",
    "joins": ["mid:…", "mid:…"],
    "weak": { "key": "subj:…", "search": false, "withinDays": 30, "sharedParticipant": true }
  },
  "senderKind": "notification",
  "about": { "key": "…", "name": "…", "state": "bad", "says": "Failed", "link": "https://…" },
  "variables": { "suspect": false, "automatic": false, "list": "…" },
  "hints": { "lossy": false, "truncated": false, "canary": "…" },
  "files": [{ "id": "raw", "role": "raw" }, { "id": "p1", "role": "attachment", "name": "x.pdf" }],
  "content": { "file": "content", "sha256": "…" }
}
```

- `sortAt` is when the item reached us, not a date the sender wrote.
- `domains`, on the `from` address, is its domain and each one above it that has the same owner, nearest first. A
  rule gets it as [`message.domains`](MODULES.md#the-senders-domains). `contract` works it out, for kinds of address that have
  domains. That contacts go by it, or by `contract`'s list of shared domains, is **superseded** (the owner, 2027-01-02): [core works
  out the domains above an address itself](ORGANISING.md#a-contacts-addresses).
- `senderVerified` is `yes`, `no` or `unknown`: whether the type can vouch for the `from` address. Only `yes` lets a
  rule see [`message.from`](RULES.md#conditions). Every message gives it to clients, as it is. **Core can't make one
  show it,** so it protects by what [a rule](RULES.md#conditions) and [joining](RULES.md#joining-a-thread) may do.
- `variables` holds [what the type found](#variables), `suspect` and `automatic` among it. **A type names no
  place:** [rules](RULES.md#the-starting-rules) decide where a message goes.
- `senderKind` and `about` say [who sent it and what it's about](ORGANISING.md#who-sent-it-and-what-its-about). Both are
  optional. A type needn't know any service's own messages, as [a rule](RULES.md#setting-a-field-of-the-message) with a
  module for that service can say both. What a rule sets replaces the type's.
- `content.sha256` is of the file as it is stored, so gzipped, in lowercase hex.
- Limits: 1 MB (1,000,000 bytes) an envelope, 1,000 participants (core indexes them all, some in the background),
  12 thread keys, 1,000 files. Each text has one too, such as 1,000 characters for `title` and 500 for `preview`, in
  [the schema](../../../contract/schemas/v1/envelope.json). A type must trim to these and set `truncated`, not have the
  message refused.
- `ingest` reads `content.json` before committing, and checks its shape. S3 has checked its hash. It also counts
  its chunks, with the same code that `enrich` uses. That count is what search windows rely on.
- An upload refused because the file exists is a success. [`typekit`](../../../typekit/README.md) handles that, and any
  retry.

### `content.json`

One stored object for each message version, gzipped. It never changes, so clients may cache it
forever. At most 1 MB (1,000,000 bytes) unzipped; longer bodies are cut, `truncated` is set, and the full part
stays a file.

| Part | Read by | Holds |
| --- | --- | --- |
| `contractVersion` | Core | Its own, as it can be [replaced](#2-intake-calls) without the envelope |
| `display` | Any client | `text`, and optionally sanitised `html`, with its [pictures marked](#pictures-in-html) |
| `detail`, `detailSchema` | A client that knows the type | An object that is opaque to core, and which version of the type's schema it follows, such as `email/1`. Both or neither. It is the version when this was written, which the manifest may have moved on from |
| `text` | Core's search and summaries | `subject`; `body` without quotes or signatures; `full` with them. All with text a person can't see removed |

**Not settled: `codesFrom`,** which this page used to list without saying what it holds. It isn't in the schema. If
search needs it, it can be added as an optional field.

#### Pictures in `html`

The same for every type (the owner, 2026-12-30). **Drawing `html` as it is loads nothing from anywhere,** as no `img`
has a `src` that points outside it. A client shows a picture by giving the `img` a `src` itself:

| On the `img` | Holds | A client |
| --- | --- | --- |
| `data-remote-src` | The `http` or `https` address of a remote picture | Loads it only when the user asks, as it tells the sender that the message was read |
| `data-file` | The ID of one of the message's files | Gets a link from [`POST /files:link`](PROTOCOL.md) |
| `src` | The picture itself, as a `data:` address: PNG, JPEG, GIF or WebP | Does nothing |

An `img` with none of these is a picture that couldn't be found or isn't allowed. The type removes these two attributes
from what a sender wrote, so they are always its own.

#### Style sheets in `html`

`html` may hold `<style>` elements (the owner, 2026-12-31). The type makes sure that they load nothing, and that their
rules reach nothing but their own message, with `@scope`. What a client should know:

- **`@media` goes by the window or frame that the message is in,** not by how wide the message is shown. In a narrow part
  of a wide window, it takes a frame to get the phone layout.
- **Dark mode goes by the device's setting,** and many messages have none. One that has may count on the client for the
  default colours of text and background.
- **Some messages were written for an older kind of page,** and can have gaps of a few pixels under pictures.
- A client with a content security policy has to allow styles in the page, as it does for those on elements.

**Core never interprets `detail`.** If core needs something from it, that becomes an envelope field for every
type.

### How core finds the thread

This is what [`run` findThread](MODULES.md#built-in-modules) does, the same for every type. The
[rules](RULES.md#the-starting-rules) then decide whether to join what it finds. Keys are opaque, and separate for each
type.

**A `suspect` message joins nothing this finds.** "Suspect mail" [stops](RULES.md#order-and-stop) the list first, and
puts it in a thread for itself alone, in spam. Without that rule, core still refuses the join, and it starts its own.

1. Look up `own`. **It exists if a reply arrived first** and reserved it.
2. Look up `joins` in order. The first that exists wins.
3. If `weak.search` is set, look up its key. **A weak key holds up to 10 threads**, those whose last message with it is
   the newest, as unrelated threads often share a subject. The newest that is recent enough wins, and that shares a
   participant if asked. Both go by that last message: its `sortAt` is at most `withinDays` before or after this one's,
   whatever the date is now, so mail sent to core again joins as it did (2026-12-31). Every message *registers* its
   weak key, but only some *search* by it.
4. Otherwise it gives a [reference to a new thread](RULES.md#joining-a-thread), and a rule that joins it starts one.

A message of yours needs none of this, as it [asks for a
thread](CLIENT-NEEDS.md#which-thread-a-message-of-yours-goes-in). It is never looked up by its keys or its subject, so
`findThread` gives it a new thread.

**Once the message is in a thread, whichever rule put it there or if it started one,** core points `own` and every
`joins` key at that thread, **including keys of messages not yet seen**. One of these already used by another live
thread is left alone, unless that thread is in spam, when the key moves to this one. **But a message takes its `own` key
from a thread that only reserved it** (the owner, 2026-12-31). So a stranger who names a message before it arrives can't
keep the replies to it. The weak key instead **adds** this thread to its list, or moves it to the front.

**A message that starts a thread in `spam`, or is `suspect` wherever it goes, points no keys at it.** So it can't
catch a real message that arrives later, by reusing its ID. If the user moves the thread by hand to a place that isn't
spam or trash, core then registers those of its keys that nothing else uses. It does so for the newest 100 messages of the
thread, just before the move, as they can be too many for one [commit](DATA-MODEL.md#commits). If that fails, the thread
hasn't moved, and doing both again does no harm.

**A stranger can write any key**, so two rules limit what that does. A key reserved for a message not yet seen counts
only if it and the message that reserved it share a participant besides the account's own addresses, which are those it
holds and those that either was delivered to. The price is that two people who each answer only the account, about
something core never saw, are in two threads (the owner, 2026-12-31). Of the stored message, only the participants [in
its row](DATA-MODEL.md#commits) count: the first 100, its senders first. And a thread in spam is never the `thread` that
this finds.

A key that leads to a thread being purged or in spam counts as absent, and the next key is tried. In a weak key, only that
thread's entry does. **If no key leads to a thread that counts, `findThread` also gives the first one in spam, as `inSpam`**
(the owner, 2026-12-31). [A rule](DATA-MODEL.md#trash-spam-and-new-mail) decides whether to join that.

If the keys lead to two threads, the first wins and core records a merge candidate, unless a rule of the user's chose
the thread. It is `alsoIn`, in the row of the message. Acting on it is the later merge feature. **Until then two threads
that are both there stay apart** (the owner, 2026-12-31). So if each message names only the one before it, three of them
can make two threads. If each names all of them, as replies to email mostly do, they make one in any order.

**Built so far** (5.4), in `internal/kernel/threading`: all of this but `wantedThread`.

## 3. Events from core

On bus `jmail-core-<env>-events`. A type is to have a queue in its own stack that takes the events it names. **rdk can't do
that yet for another repo's queue,** so only core's own queues get events so far.

**One event for each thing that happened, by name** (the owner, 2027-01-01). On the bus a name has dashes, as in
`message-stored`. A consumer asks for the names it wants. This **supersedes** one bus event for each commit, whatever was in it.

**So far there are `message-stored`** (6.1) **and `message-changed`** (11.2), which have the same body. The others below are added
when something needs them:

```json
{ "account": "…", "commit": "…", "correlationId": "…",
  "events": [{ "name": "message.stored", "type": "email", "messageId": "…", "threadId": "…" }] }
```

- **IDs only.** `commit` is the ID of the [log row](DATA-MODEL.md#keys), and `correlationId` is the
  [`deliveryId`](#message-id-and-duplicates) of the delivery that the commit came from.
- **`events` is all that the commit did.** The consumer skips entries that aren't for it, by their `name`.
- **An event can come twice, and in any order.** A repeated delivery gives none, as it stores no message.

| Entry | Typical consumer |
| --- | --- |
| `account.created`, `account.deleted` | A type that keeps account data |
| `type.settingsChanged` | RSS, to update its schedules |
| `message.stored`, `message.changed` | Core's indexing. `message.stored` is sent once a message is in a thread, and `message.changed` when a person [changed what it says](CLIENT-NEEDS.md#changing-and-deleting-a-note). That one was to be `message.contentChanged`, which is **superseded** |
| `thread.contentChanged` | Core's summaries. Sent whenever [`contentRev`](DATA-MODEL.md#commits) changes. **Not** sent for labels, read state or a new summary |
| `action.requested` | The type that owns the action, such as `send`. The message is in its thread by then |
| `thread.purging` | Core's `jobs` |
| `message.purged` | A type that keeps data about messages |

A type installed after accounts exist gets `account.created` again for each through
`make announce-accounts TYPE=<type>`. The old system had no such backfill.

## 4. Actions and reports

An action is something a user starts and a type carries out.

1. The client calls core: `POST /v1/…/messages/{id}/actions/{name}`, with an idempotency key.
2. Core checks it against the manifest and commits it as `requested`.
3. The event reaches the type, which does the work.
4. The type reports `POST …/actions/{id}:report` with `done`, `failed` or `unknown`, and any new
   thread keys.
5. Core commits the outcome, and clients see it through sync.

**Core doesn't ask a type about a message before it goes** (the owner, 2027-01-02). It checks what the manifest and its own
rows can tell it, and a type that can't send a message reports `failed`, with why.

An action with no report after 15 minutes raises an alarm. **Sending is an action**. It is asked for only once [no
rule holds the message](RULES.md#before-a-message-goes), and after a short undo window. SES can't recognise a repeated
send, so `jmail-email` records an attempt before it calls. If it dies in between, it reports `unknown` for the user to
judge, rather than risk sending twice.

**If a type ever needs an instant answer,** its stack can attach its own Lambda at
`/v1/accounts/{acct}/x/<type>/…` on core's HTTP API. That breaks invariant 3, so it needs its own
decision.

## Settings

A type with `"settings": true` gets one JSON document for each account, at most 100 KB, at
`/v1/…/types/<type>/settings`. Core stores it without reading it, and emits
`type.settingsChanged`. The type reads it back at `GET …/accounts/{acct}/settings`.

## Compatibility

- Within `contractVersion` 1, only optional fields are added. Unknown fields are ignored, in the envelope and in
  `content.json`. In every other request, a manifest too, they [get a 400](PROTOCOL.md#errors).
- Core accepts versions N and N−1.
- [`typekit`](../../../typekit/README.md#tests) holds a fake core server that enforces the schemas, so a type's tests run
  on a laptop.
- CI compares Go signatures **and** the JSON Schemas with the last tag. The old check covered
  signatures only, so changes in a payload passed.

## Proof: what RSS would need

A `jmail-rss` repo, with no change to core:

| Piece | RSS's answer |
| --- | --- |
| Trigger | A schedule that finds feeds due for a check, to a queue |
| **Its own storage** | One `jmail-rss` table. For each feed: which accounts follow it, when it was last checked, its `ETag` and `Last-Modified`, the next check, recent failures, and the entries already delivered to each account |
| Settings | The list of feeds, edited through core's API. On `type.settingsChanged` it reads the list from core's endpoint and updates its table |
| Address | Kind `feed`, the feed's URL. The account is known from its table |
| Dedupe key | Feed and entry ID |
| **What it stores in core** | The same as email, through `prepare`, the upload links and `commit`: the raw entry, images it keeps, `content.json`, and the message |
| Thread | Joins `entry:<id>`, so each article is a thread, or `feed:<id>` for a thread for each feed |
| Display | Sanitised article HTML |
| Variables | Feed, author, category |
| Compose, actions | None |

Its table, in [single-table design](README.md#repositories):

| PK | SK | |
| --- | --- | --- |
| `FEED#<hash of URL>` | `META` | URL, last check, `ETag`, `Last-Modified`, failures |
| `FEED#<hash of URL>` | `ACCT#<acct>` | An account that follows it |
| `ACCT#<acct>` | `FEED#<hash of URL>` | The same, the other way round, to compare with a changed list |
| `DONE#<acct>#<hash of URL>` | `<entry hash>` | An entry already delivered. Kept while the feed still lists it |
| `DUE#<yyyy-mm-ddThh>` | `<minute>#<hash of URL>` | When to check next. The schedule reads this hour and the ones before it |

It marks an entry delivered only after core says it is stored. If it stops in between, it sends the
entry again, and core recognises it.
