# The contract between core and a message type

A type repo and core meet in four places, and nowhere else. Shapes here are the design. The
`contract` module's JSON Schemas become the source of truth once they exist.

| | Direction | Through |
| --- | --- | --- |
| 1. Manifest | type → core | SSM parameter `/jmail/<env>/types/<type>` |
| 2. Intake calls | type → core | HTTPS `/sys/v1/types/<type>/…`, IAM-signed |
| 3. Events | core → type | EventBridge bus, to a queue the type owns |
| 4. Reports | type → core | HTTPS, same path as 2 |

## 1. Manifest

Written by the type's Terraform. Core re-reads all manifests every 5 minutes, because the old
registry was read only at a cold start and went stale.

```json
{
  "type": "email",
  "contractVersion": 1,
  "displayName": "Email",
  "addressKinds": ["email"],
  "detailSchema": "email/1",
  "compose": { "subject": true, "html": true, "roles": ["to", "cc", "bcc"], "maxBytes": 40000000 },
  "actions": ["send"],
  "settings": false,
  "summarise": true
}
```

- `compose` is absent until the type can send, so clients offer no reply.
- Core passes the manifest's public parts to clients at startup. A client must cope with a type it
  has never seen, using the generic display fields.
- A manifest may be at most 4 KB. An invalid one raises an alarm and leaves the last good one in use.

## 2. Intake calls

All repeatable. A type keeps its source item until `commit` succeeds.

| Call | Does |
| --- | --- |
| `POST …/addresses:resolve` | Takes candidate addresses in order (exact, normalised, `*@domain`), returns the first match's account or none |
| `POST …/accounts/{acct}/messages:prepare` | Takes the dedupe key and a list of files (name, size, SHA-256, media type, role). Returns the message ID, whether it already exists, and presigned PUTs |
| `POST …/accounts/{acct}/messages:commit` | Takes the envelope. Returns message ID, thread ID and sequence number |
| `POST …/accounts/{acct}/threads:import` | Bulk history: whole threads of envelopes. [How](DATA-MODEL.md#import) |
| `PUT …/accounts/{acct}/messages/{id}/content` | Replaces `content.json` with a new version, for a better parser or sanitiser |
| `GET …/accounts/{acct}/messages/{id}`, `…/settings` | Reads a message or draft of this type, or its settings, to carry out an action |
| `POST …/actions/{id}:report` | [Reports](#4-actions-and-reports) how an action went |
| `POST …/messages:lookup` | Finds a message by address and thread key, with its labels. For the canary |

**Errors:** `invalidRequest` (don't retry: set it aside), `notFound`, `conflict` and `serverFail`
(retry). An account over quota still accepts incoming messages, and raises an alarm.

### Message ID and duplicates

`messageId = base32(SHA-256(account, type, dedupeKey))`, cut to 26 characters. Clients treat it as
opaque. Because it is fixed by the content, file names and rows are the same on every retry.

`commit` on a message that exists:

- **A `deliveryId` seen before** (the last 20 are kept): a retry. Nothing changes, and the stored result is returned.
- **New `deliveryId`:** a second real delivery, such as mail to yourself. Core adds the delivered
  address and any suggested label the thread lacks, unless the thread is in archive, trash or spam.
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
  "title": "…",
  "preview": "…",
  "participants": [
    { "role": "from", "address": { "kind": "email", "value": "a@example.com" }, "name": "A" },
    { "role": "to", "address": { "kind": "email", "value": "me@example.com" } }
  ],
  "deliveredTo": ["me@example.com"],
  "threading": {
    "own": "mid:…",
    "joins": ["mid:…", "mid:…"],
    "weak": { "key": "subj:…", "search": false, "withinDays": 30, "sharedParticipant": true }
  },
  "suggestLabels": ["inbox"],
  "hints": { "bulk": false, "lossy": false, "truncated": false, "canary": false },
  "files": [{ "id": "raw", "role": "raw" }, { "id": "p1", "role": "attachment", "name": "x.pdf" }],
  "content": { "file": "content", "sha256": "…" }
}
```

- `sortAt` is when the item reached us, not a date the sender wrote. Imports use the original
  arrival time.
- Limits: 1 MB an envelope, 1,000 participants (core indexes them all, some in the background),
  12 thread keys, 1,000 files.
- `ingest` reads `content.json` before committing, checks its shape and hash, and counts its chunks
  with the same code `enrich` uses. That count is what search windows rely on.
- A PUT refused because the object exists is a success: the name includes the hash.

### `content.json`

One stored object for each message version, gzipped. It never changes, so clients may cache it
forever. At most 1 MB unzipped; longer bodies are cut, `truncated` is set, and the full part
stays a file.

| Part | Read by | Holds |
| --- | --- | --- |
| `display` | Any client | `text`, and optionally sanitised `html`. Inline images are named by file ID |
| `detail` | A client that knows the type | Opaque to core, versioned by `detailSchema` |
| `text` | Core's search and summaries | `subject`; `body` without quotes or signatures; `full` with them; `codesFrom`. All with text a person can't see removed |

**Core never interprets `detail`.** If core needs a fact, it becomes an envelope field for every
type.

### How core finds the thread

Core's rules, the same for every type. Keys are opaque, and separate for each type.

1. If the message is a reply sent from here, its thread is already known.
2. Look up `own`. **It exists if a reply arrived first** and reserved it.
3. Look up `joins` in order. The first that exists wins.
4. If `weak.search` is set, look up its key: recent enough, and a participant shared with the thread
   if asked. Every message *registers* its weak key, but only some *search* by it.
5. Otherwise start a thread.
6. Point `own`, every `joins` key and the weak key at that thread, **including keys of messages not
   yet seen**. A `joins` key already used by another live thread is left alone.

A key that leads to a thread being purged counts as absent.

If the keys lead to two threads, the first wins and core records a merge candidate. Acting on it
is the later merge feature.

## 3. Events from core

On bus `jmail-<env>`, source `jmail.core`. A type adds a rule and a queue in its own stack.

**One bus event for each commit**, holding a list, because one stream row becomes one event:

```json
{ "account": "…", "seq": 44, "correlationId": "…",
  "events": [{ "name": "message.stored", "type": "email", "messageId": "…", "threadId": "…" }] }
```

A rule matches on `detail.events.name`. The consumer then skips entries that aren't for it. IDs only.

| Event | Typical consumer |
| --- | --- |
| `account.created`, `account.deleted` | A type that keeps account data |
| `type.settingsChanged` | RSS, to update its schedules |
| `message.stored`, `message.contentChanged` | Core's indexing |
| `thread.contentChanged` | Core's summaries. **Not** sent for labels, read state or a new summary |
| `action.requested` | The type that owns the action, such as `send` |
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

An action with no report after 15 minutes raises an alarm. **Sending is an action**, held for a
short undo window first. SES can't recognise a repeated send, so `jmail-email` records an attempt
before it calls. If it dies in between, it reports `unknown` for the user to judge, rather than
risk sending twice.

**If a type ever needs an instant answer,** its stack can attach its own Lambda at
`/v1/accounts/{acct}/x/<type>/…` on core's HTTP API. That breaks invariant 3, so it needs its own
decision.

## Settings

A type with `"settings": true` gets one JSON document for each account, at most 100 KB, at
`/v1/…/types/<type>/settings`. Core stores it without reading it, and emits
`type.settingsChanged`. The type reads it back at `GET …/accounts/{acct}/settings`.

## Compatibility

- Within `contractVersion` 1, only optional fields are added. Unknown fields are ignored.
- Core accepts versions N and N−1.
- `typekit` holds a fake core server that enforces the schemas, so a type's tests run on a laptop.
- CI compares Go signatures **and** the JSON Schemas with the last tag. The old check covered
  signatures only, so changes in a payload passed.

## Proof: what RSS would need

A `jmail-rss` repo, with no change to core:

| Piece | RSS's answer |
| --- | --- |
| Trigger | One schedule for each feed, to a queue |
| Settings | The list of feeds |
| Address | Kind `feed`, the feed's URL. The account is known from the settings |
| Dedupe key | Feed and entry ID |
| Thread | Joins `entry:<id>`, so each article is a thread, or `feed:<id>` for a thread for each feed |
| Display | Sanitised article HTML |
| Compose, actions | None |
