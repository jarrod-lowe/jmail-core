# Detailed architecture

The detailed design for **candidate B** (own HTTP protocol on Go Lambdas and DynamoDB), which
the owner chose on 2026-12-26, with one added requirement: **the code stays split by
repository**. `jmail-core` is everything common to all messages, `jmail-email` is email only, and
each later type (`jmail-rss`, `jmail-sms`) gets its own.

This says what the system is, not the order to build it in. Nothing is built.

| Read | When you are planning |
| --- | --- |
| This page | Anything. It holds the shape, the invariants and the decisions |
| [TYPE-CONTRACT.md](TYPE-CONTRACT.md) | Anything that crosses between core and a type |
| [DATA-MODEL.md](DATA-MODEL.md) | Storage, commits, sync, import, purge |
| [CLIENT-NEEDS.md](CLIENT-NEEDS.md) | A client, or whether core is ready for one. What a client may want, and the call that supports it |
| [ORGANISING.md](ORGANISING.md) | Labels (places are labels too), messages to be done, contacts, and threads that come back |
| [RULES.md](RULES.md) | Rules: how they are stored, what they can do, and the ones you start with |
| [MODULES.md](MODULES.md) | What rules know, and plugins that add to it |
| [RULES-EXAMPLE.md](RULES-EXAMPLE.md) | Where a realistic set of rules is, and really runs |
| [PROTOCOL.md](PROTOCOL.md) | The client API, login, files, search calls, live updates |
| [EMAIL.md](EMAIL.md) | `jmail-email` |
| [SECURITY.md](SECURITY.md) | Anything. Threat model, sessions, roles, delivery, decisions |
| [**SES-MAIL-CHANGES.md**](SES-MAIL-CHANGES.md) | 0.1, or anything to do with receiving mail. **`ses-mail` must change before jmail works** |

Requirements are in [CONCEPT.md](../CONCEPT.md), and search internals in
[SEARCH-DESIGN.md](../SEARCH-DESIGN.md). Where these pages differ from
[ARCHITECTURE-CANDIDATES.md](../ARCHITECTURE-CANDIDATES.md), these win:
[what changed](#what-changed-from-candidate-b).

Marks: **Decided** is the owner's. **Proposed** is this design's, and stands unless the owner
objects. **To check** hasn't been proven and has a test in [Checks](#checks-to-build-in).

## The shape

```mermaid
flowchart LR
  subgraph outside[Outside]
    SES[ses-mail]
    FEED[RSS sites, later]
  end
  subgraph types[Type repos: one stack each]
    EM[jmail-email<br/>λ receive]
    RS[jmail-rss<br/>λ fetch, later]
  end
  subgraph core[jmail-core]
    ING[λ ingest<br/>/sys/v1]
    API[λ api<br/>/v1]
    CLI[λ clients<br/>/v1/clients]
    DDB[(DynamoDB)]
    S3[(S3 files)]
    BUS[EventBridge bus<br/>events]
    ENR[λ enrich<br/>search, summaries]
    CLK[λ clock<br/>hourly]
    JOB[λ jobs<br/>timers, purge, export]
    VEC[(S3 Vectors)]
  end
  CL[Clients]
  SES -->|recipients, message ID| EM
  EM -->|asks for a link to the raw email| SES
  FEED --> RS
  EM -->|normalised message| ING
  RS -->|normalised message| ING
  RS --- RDB[(its own table:<br/>feeds, last checked)]
  EM -->|upload, by a link core issued| S3
  ING -->|commit| DDB
  API -->|read, commit| DDB
  API --> VEC
  CL -->|HTTPS| API
  CL -->|HTTPS, no login| CLI
  CL -->|presigned GET| S3
  DDB -->|stream, rdk's relay| BUS
  BUS --> ENR --> VEC
  BUS --> JOB
  CLK -->|a job for each account| JOB
  BUS -.->|action.requested, message.purged| EM
  API -.->|nudge: changed IDs| CL
```

**A type turns something from outside into a normalised message. Core does everything after
that:** threads, labels, people, storage, sync, search, summaries, deletion and the client API.

The previous attempt split the same way by name but not by content. Its core held only the
protocol, files and accounts, so threads, labels, change tracking, search and summaries all sat
in the email repo, and RSS would have had to copy them.

## Invariants

Every plan must keep these. Each has a test.

1. **Core names no type.** Core code contains no "email" logic and imports no type repo. Core's own
   tests use an invented type, `sample`, which exists only there.
2. **No repo uses another's storage** (the owner's rule, 2026-12-26). Stored data is reached only
   through an entry point its owner provides, so nobody depends on how it is kept. A short-lived link
   handed out by the owner's endpoint is fine. This covers `ses-mail` too. What `jmail-email` may use
   of core is [the contract](TYPE-CONTRACT.md) and nothing else.
3. **No type code runs while a user waits.** Clients talk only to core. Type work that a user starts, such as sending,
   is recorded by core, done in the background and reported through sync. **Proposed:** a
   [plugin](MODULES.md#plugins-from-other-repos) that a rule runs may take up to 2 seconds when the user presses Send,
   and at no other time.
4. **One commit path.** Every change a client can see goes through core's commit helper, which
   checks that nothing it relied on has changed.
5. **Nothing is acknowledged before it is committed.** A source keeps its item until core says
   the message is stored.
6. **Intake is repeatable.** The same item delivered twice gives the same message ID, so a retry
   changes nothing.
7. **One account at a time.** Access to an account's data uses credentials limited to that account.
8. **Mail content stays out of logs, events, queues and metrics.** They carry IDs and counts.
9. **Derived data can be rebuilt** from S3 and DynamoDB without the type's code: search vectors,
   summaries and counts.

**Core serves any client, and designs none** (the owner, 2026-12-29). Anybody may write a client that works quite
differently. So core's documents say what it stores, what each call takes and gives, what it guarantees, and what a
client can know or do. They ask of a client only what makes the protocol right, such as sending a `rev` or handling
`conflict`. Wording, layout, and when to show, ask or warn are each client's own. **A guarantee never rests on a
client's warning:** core holds it, or [says plainly that it doesn't](RULES.md#what-core-doesnt-stop). [What a client
may want](CLIENT-NEEDS.md) is a list to check core against, and nothing in it is required.

## What goes where

| Concern | Core | A type repo |
| --- | --- | --- |
| Getting items from outside | – | All of it: queue, fetching, parsing |
| Duplicates | Enforces | Supplies the key that identifies an item |
| Accounts and addresses | Owns the address map | Supplies the addresses to look up, in order of preference |
| Threads | Owns, and resolves the keys | Supplies the keys to join on |
| Labels, places among them, and read state | All of it | Says when a message is [`suspect`](TYPE-CONTRACT.md#variables) |
| Rules | All of it, but what [plugins](MODULES.md) find | Supplies [variables](TYPE-CONTRACT.md#variables) to match on |
| People | Owns | Supplies addresses, names and roles |
| Files | Owns storage, access and deletion | Uploads through links core gives it |
| Showing a message | Generic text, HTML, files | Produces the safe HTML, and an opaque `detail` |
| How a type appears | Passes it on, and enforces who may see it | [Its manifest](TYPE-CONTRACT.md#1-registration): words in each language, icon name, tone, audience |
| Search | Chunks, embeds, indexes, queries | Supplies cleaned text |
| Summaries | Prompt, model, spending alarm | Supplies text with hidden parts removed |
| Client API and sync | All of it | – |
| Sending | Drafts, state, undo window, and the thread, by rule | Builds and hands over the message, reports the result |
| Export | Raw files and JSON | Stores the raw original as a file |

**The test for a disputed piece:** would RSS or SMS need it too? If so it is core's.

## Repositories

```text
jmail-core/
  contract/     Go module, tagged contract/vX.Y.Z: types, JSON Schemas. Its only dependencies check phrases
  typekit/      Go module, tagged typekit/vX.Y.Z: /sys/v1 client and a fake core server. Conformance
                tests later, once there is a type to run them
  internal/
    kernel/     protocol, auth, commit, files, events, type registry
    features/   threads, labels, rules, people, search, summaries, uploads, accounts, actions
  handlers/     api, clients, ingest, enrich, clock, jobs
  rdk/          rdk's definitions. rdk makes the Terraform and pipeline, in rdk-managed/
jmail-email/
  internal/     parse, charset, sanitise, clean, threadkeys (later: build, send)
  handlers/     receive (later: send, outcomes)
  rdk/          the same
```

- **A repo that needs DynamoDB has one table, in single-table design** (the owner, 2026-12-26): generic
  `PK` and `SK` keys, a prefix for each kind of row, and one expiry attribute. This holds **even while
  it has only one kind of row**, so a second kind never needs a new table or new keys.
- **There is no `jmail-libs` repo (proposed).** The shared code is the contract and its helpers,
  and both belong to core. They are separate Go modules, so a type pulls in neither core's code
  nor its dependencies. `jmap-service-libs` had one version number for everything, and core and
  email drifted 118 releases apart without anything noticing.
- **Features inside core stay apart** through Go `internal/` packages and an import linter. A
  feature exposes one `api` package. The kernel imports no feature.
- **`typekit` has no queue worker, logging or tracing** (the owner, 2026-12-30), as rdk supplies all three.
- **Carried over from the old code:** `textproc` to core;
  `charset`, `headers` and the MIME parser to `jmail-email`. Each has some JMAP shape to remove.
- **The web client (0.2) has its own home,** [`jmail-web`](https://github.com/jarrod-lowe/jmail-web), because it
  versions and deploys apart from both. See [decision 7](#decisions-for-the-owner). Everything on the UI's side
  of `/v1` is decided there, such as the toolkit and which systems it runs on. The API stays here.

## Compute

All Go on `provided.al2023`, arm64, no VPC.

| Repo | Lambda | Trigger | Notes |
| --- | --- | --- | --- |
| core | `api` | HTTP API `/v1/*`, JWT | The only one a user waits for. It also [searches](../SEARCH-DESIGN.md#in-production) (6.6), for which it asks the model for a vector of what is looked for |
| core | `clients` | HTTP API `/v1/clients/*`, open to anyone | Says [how a client connects](PROTOCOL.md#how-a-client-connects). Apart from `api`, as rdk gives a function one kind of caller. It can reach no table and no file |
| core | `may-listen` | AppSync Events, when somebody starts to listen | Decides [who hears of an account's changes](PROTOCOL.md#live-updates). It reads who has which account, and nothing else |
| core | `ingest` | HTTP API `/sys/v1/*`, IAM | Apart from `api` so a bad `api` release can't stop mail |
| core | `enrich` | SQS `index`, SQS `summarise` | Embeds, writes vectors, writes summaries. So far (6.4) it has only `index`, and [fills the account's search index](../SEARCH-DESIGN.md#what-enrich-does) |
| core | `clock` | Scheduler, hourly | Puts a job for each account on `work` (6.25). It can read the accounts' IDs, and nothing else |
| core | `jobs` | SQS `work`, Step Functions | [Timers](RULES.md#when-its-time-comes) so far (6.25). Later purge, export, the rules for a message that you send, and the daily sweep |
| email | `receive` | SQS `received` | Parses, uploads, calls `ingest` |

**`jobs` does each job with credentials for only the account that its message names.** That is why `clock` is apart from it (6.25):
with rdk, a function that has such limits has no others to send to a queue with. That the Scheduler starts `jobs` is
**superseded**, and so is the queue's name, `jobs`, as in rdk no two things have the same one.

Eight: the five of the candidate, `clients`, `may-listen` and `clock`. **0.3 adds `send` and `outcomes` to `jmail-email`.** RSS would bring one
`fetch`. Every queue has a dead-letter queue, five attempts, alarms on depth and age, and a
`make redrive`.

## How a new email flows

```mermaid
sequenceDiagram
  participant S as ses-mail
  participant Q as email queue
  participant R as λ receive
  participant I as core λ ingest
  participant F as core S3
  participant D as core DynamoDB
  participant A as core λ api
  participant C as open client
  S->>Q: recipients, message ID
  Q->>R: deliver
  R->>I: which account owns this address?
  R->>S: link to the raw email, please
  S-->>R: short-lived link
  R->>R: download, parse, sanitise, clean text
  R->>I: prepare (dedupe key, file list)
  I-->>R: message ID, upload links
  R->>F: upload raw, parts, content.json by those links
  R->>I: commit (envelope)
  I->>D: one transaction
  I-->>C: nudge (thread ID only)
  I-->>R: stored
  R->>Q: acknowledge
  C->>A: fetch that thread
  A-->>C: the new thread
  Note over D: stream → bus → search index and summary, minutes later
```

Expected: visible in about 2 to 6 seconds (the candidate's estimate). Any failure before
"stored" leaves the item in the email queue, and the whole sequence is safe to repeat.

## Background work

One stream reader serves everyone: DynamoDB Streams → rdk's relay, a small function that passes on only new `LOG` rows
and only the fields we name, so message content never gets further → the `jmail-core-<env>-events` bus → a queue
for each consumer. The commit itself feeds the stream, so an event can't be forgotten, as the old
system could forget `account.created`. Streams allow only two readers, so **types subscribe to the
bus, never to the stream**. That the link is an EventBridge Pipe is **superseded**: rdk made its own (2027-01-01).

**There is one named event for each thing that happened, and not one for each commit** (the owner, 2027-01-01). So far
there is only `message-stored`, in [rdk/main.yaml](../../../rdk/main.yaml). Others are added when something needs them. Read marks, moves,
labels and rules send none. Deleting rows, as `make reset` does, sends none either.

If the bus takes no events, the relay keeps them and tries for a day. Then they wait in a queue for 14 days, with an alarm.
**A stream keeps records for 24 hours,** so if the relay itself is broken for longer, what came before that is lost. An
alarm goes off after 15 minutes, and a daily sweep (6.5) covers what is lost: it walks the last
three days of the commit log and re-sends any message not indexed or with rules still to run, thread not summarised or
purge not finished.

Delivery is at least once and unordered. Consumers re-read current state and are repeatable, so
neither matters. Events are listed in [TYPE-CONTRACT.md](TYPE-CONTRACT.md#3-events-from-core).

- **Indexing** follows [SEARCH-DESIGN.md](../SEARCH-DESIGN.md), from the `text` part of
  `content.json`.
- **Summaries** are one for each thread, on Nemotron Nano 3 30B with Nova Lite as the backup
  (decided). The queue is delayed 2 minutes. The worker skips the job if the thread's
  [`contentRev`](DATA-MODEL.md#commits) has moved on, because that change queued its own. It reads the
  thread, less what a rule leaves out, cut to 20,000 tokens, and writes through the commit helper. Over about 30 words or cut
  off: ask once more, then use the backup (proposed). Bulk mail is summarised like any other,
  unless [a rule leaves it out](RULES.md#summaries). Spam isn't.
- **Summaries are in [the account's language](PROTOCOL.md#the-language-of-summaries)** (the owner, 2026-12-27), once
  that language has been tested. English until then.
- **The rules that make Nano's weakness acceptable** are part of the design: a summary is plain
  text, is marked as AI-written, contains no links, and nothing acts on it.
- **Spending has an alarm and no limit** (the owner, 2026-12-26). Core records tokens and cost for
  each account and alarms on the daily and monthly totals, and on messages an hour. Nothing
  pauses by itself, so there is no token ledger and no AWS Budgets action. The operator can pause
  summaries by switching off that queue's trigger to `enrich`. The work waits in the queue for up to 14
  days, and search indexing carries on.

## Isolation and trust

- **Per-account credentials, for `api`.** For each request, rdk's code reads the caller's memberships with the function's
  role. It then calls STS `GetScopedCredentials` (Sydney's endpoint) for credentials limited to one of those accounts: its DynamoDB
  keys, or [its folder of files](DATA-MODEL.md#names-in-files), which it can only read, or its vector index, which it can only
  search. Rows, files and the index take credentials of their own, so a call that needs no file can't reach one. Adding a file,
  for what somebody writes, takes others again (11.1), which can read and replace none. All of `api`'s credentials,
  those below too, may also ask the embedding model and the reranker in Oregon, which are no account's. They are cached until a minute before
  they expire. **Core's own code never has the role's credentials,** so a mistake in it can't reach an account that the
  caller isn't in. It guards against bugs, not against a compromised Lambda. Other credentials, the same for every caller,
  read what each type registered, for `startup` and `words`, and reach nothing else. A third kind can only read the rows of
  the caller's own login, with which `startup` says who they are. `limits` in
  [rdk/api.yaml](../../../rdk/api.yaml) says what each may reach.
- **`ingest` gets the same, for the account in the call's path.** Its caller is a type, which may act on any account, so
  there is no membership to read. Its code has only the credentials for that account (some to change rows and read files, and
  others to add files, as one policy has no room for both), or those for
  reading who owns which address and what each type registered. Only the call that registers a type has credentials to
  write what types registered, and those reach nothing else. `limits` in [rdk/ingest.yaml](../../../rdk/ingest.yaml)
  says so. (**This supersedes the exception of 2026-12-30**, when its code had its role's own credentials, which reach
  every account's rows and files.)
- **`enrich` gets the same, for the account that the message names,** in two sets, as one policy has no room for both: its
  settings to read, and its vector index to make and fill; and its messages and files. It reads those, and writes only the
  row that says that a message is indexed. **AWS can't hold it to that row,** as all of a message's rows have one partition
  key, so its code has to. Only core's own table sends those messages, through the bus. **No check after a deploy tries its
  limits,** as it takes only messages from a queue. A unit test shows that it asks for the message's own account and no other,
  and writes no other row.
- **Sending live updates is the exception.** Every credential of those two functions may send to any account's channel, as
  rdk can't limit that. A message has only the IDs of threads.
- **Two checks prove it after each deploy.** `GET /sys/v1/checks/limits` has `api` use one account's credentials to try
  another account's rows, files and vector index, directory rows and a scan. `PUT /sys/v1/checks/accounts/{acct}/limits` has `ingest` try another
  account's rows and files, and directory rows. AWS has to refuse each. The second also puts the file there that both try to
  read. The first tries to add one too, which `api` can only do for the caller's accounts (11.1). The accounts are made up, and `made-up-rows`, a
  function that can write nothing else, writes them. The tests don't use them in prod.
- **The first of those checks takes a login, as `api`'s other calls do.** rdk gives a function one kind of caller, and it
  is `api`'s own credentials that it has to try. Anyone logged in may call it, and it says only how each try ended.
  `made-up-rows` takes a login too, and makes only that login the made-up user's. It refuses people: only a
  [test login](../RDK-REQUIREMENTS.md#the-test-login), which prod has none of, may call it. A second call of its own does the
  same for the browser tests' account, and AWS lets neither call change the other's user or accounts.
- **A type's identity is its IAM role.** Each of its functions has a role allowed
  only [the calls it makes](SECURITY.md#a-role-for-each-function) under `/sys/v1/types/email/`, so AWS
  stops email from posing as RSS.
  Core keeps no caller list. A type may act on any account, as intake must.
- **Directory rows** (logins, users, memberships, invites, addresses, account list) span accounts.
  They share core's one table but not its `A#<acct>#` keys, so per-account credentials can't read
  them. So far rdk's code reads them, for the caller's memberships, and so do `ingest`, which can read who owns an address
  and what each type registered, and `api`, which can read only what each type registered and the caller's own login. The
  key condition must also require that a key is present, as AWS treats a missing one as a match.
- **Untrusted HTML** is sanitised by the type, which [mustn't rely on the client](EMAIL.md). Files come from
  the S3 host, never the app's own origin.

## Environments and releases

- **Same AWS account and Region as `ses-mail` (assumed).** A separate account also works, with
  permission granted on the endpoint and the queue.
- **Test and prod share that account for now** (the owner, 2026-12-26). Names are the ones rdk makes,
  `<repo>-<env>-<name>` (the owner, 2026-12-27), so nothing clashes and a policy can match one environment:
  `jmail-core-<env>-api`, `jmail-email-<env>-received`, `/jmail-core/<env>/…`. This covers queues, buckets,
  roles, functions and user pools too. **They move to separate accounts before really going live,** so no code
  or Terraform may assume that both are in one.
- **Finding each other:** an owner publishes the addresses of its own entry points in SSM Parameter
  Store, with rdk's kind `published-addresses`. They are at `/published/<env>/<repo>/<address>/<value>`,
  such as `/published/<env>/jmail-core/api/url`. A reader uses rdk's `external-addresses`, or `external-api` to call an API. It always gets
  those of the environment with its own name, and picks up a change at its own next deployment. For now,
  both must be in one account and Region. No data goes there. A type registers through core's API.
  Core publishes `api` (`url` and `arn`) and `login` (`issuer`, `login-url`, `cli-client-id` and `web-client-id`), in
  [addresses.yaml](../../../rdk/addresses.yaml). They are addresses only: finding one lets nobody call it.
- **Order:** core, then types, then [the `ses-mail` changes](SES-MAIL-CHANGES.md). After that each
  deploys alone.
- **Contract changes are additive within a version.** Core accepts the current contract version and
  the one before, so core always goes first. A new version needs both sides' CI green before the
  old one is dropped.
- **CI in every repo from the first commit:** format, lint, unit tests, vulnerability and
  secret checks, which rdk supplies. Merging deploys test and runs the end-to-end tests there, then deploys prod
  if they pass, with no separate approval (the owner, 2026-12-27).
- **Contract tests both ways.** A type runs `typekit`'s conformance tests. Core's CI replays the
  sample envelopes attached to each type's latest release.
- **Live data changes:** items carry a shape version, readers accept old and new, and writers
  write new.

## Running it

Carried over from [the candidates](../ARCHITECTURE-CANDIDATES.md#shared-elements)
(elements 10, 14 and 15): dead-letter queues with a redrive runbook, structured logs, tracing
(OpenTelemetry, as rdk sets it up), about 12 alarms, up to 3 dashboards, Terraform with a Makefile, `make
reset` with a dry run, a generated test user and `make get-token`, and automatic dependency
updates. Each repo has its own alarms.

**The `correlationId` is the envelope's `deliveryId`** (the owner, 2027-01-01), which for email is SES's message ID. So it
starts at the type's queue, and needs nothing new in the API or in `typekit`. It is in the log row of a commit made from a
delivery, and in the event. In log lines it is `correlation_id`, beside the message's ID in `message`: `ingest` logs both once,
when it has stored a message, and so does each function that handles the event. **No line has the account's ID, an address or
anything of the content.**

**Retention rules by type** (call recordings, say) are a setting in core that deletes in the usual way. Not built
until a type needs it.

## Cost

**The events cost about $1.50 a month for each environment** (an estimate, 2027-01-01), however little mail there is. Nearly
all of it is for alarms. That there is no new standing charge is **superseded**. **Looking for timers each hour adds about
$0.60** (an estimate, 2027-01-01), for six alarms.

The candidate's estimate still holds as an order of size: about
**$21–25 a month before AI for ten full accounts** (5 million messages), nearly all of it stored
data. AI adds about $1 an account each month.

| Change from the candidate | Effect on the ten-account month (estimate) |
| --- | --- |
| Index rows written in the transaction, instead of database indexes: about 45 write units a message, not 25 (a stored envelope adds about $0.50 more) | +$1.80 |
| Events, under 500,000 of them: the bus and the relay | +$0.50 or less, and the $1.50 above |
| Label rows rewritten when a thread changes, for sync by comparison | about +$0.50 |
| Files straight from S3: the first 100 GB a month out of AWS is free | about $0 |

## What changed from candidate B

| Candidate B | Now | Why |
| --- | --- | --- |
| One Go module, with message types as packages in it | A repo and stack for each type | The owner's requirement |
| ses-mail feeds core's queue | ses-mail feeds `jmail-email`, which calls core | Core shouldn't know ses-mail's format |
| FIFO intake queue grouped by account | Standard queue in the type, and a retry loop in core's commit | In a FIFO queue one bad message blocks its account until it is set aside. Commit conflicts are rare at hundreds a day |
| Trusted callers listed in a table | IAM policy on a path for each type | AWS enforces it, with nothing to register |
| Streams → Pipe → queues | Streams → rdk's relay → bus → queues | Types can subscribe without changing core. The relay is what rdk has, and passes on only the fields we name |
| Database indexes (GSIs) for labels and thread members | Ordinary rows written in the same transaction | Always current, and removes the unproven IAM behaviour on indexes |
| CloudFront signed cookies for files | S3 presigned links, about 10 minutes | IAM limits them to one account, a purged file stops at once, no signing key to rotate, and no copies held at edges outside Australia |
| Content-addressed files | Files owned by one message | Deleting one message can't break another's attachment |
| One change number for each account | Comparing fingerprints | It repairs itself, and works after any absence. [Compared](DATA-MODEL.md#why-not-one-version-number-for-each-account) |
| Several DynamoDB tables | One for each repo, in single-table design | The owner, 2026-12-26 |
| `receive` reads ses-mail's bucket | It asks ses-mail for a link | The storage rule |
| Import designed in | A later version | The owner, 2026-12-26 |
| CloudFront in front of the API | Clients call it directly | [Decided 2026-12-30](PROTOCOL.md#the-web-apps-edge-02). `jmail-web` has its own CloudFront, for its files only |

## Open points now settled

From ["Open for detailed design"](../ARCHITECTURE-CANDIDATES.md#open-for-detailed-design). All
proposed, except where they appear under [Decisions](#decisions-for-the-owner).

| Point | Answer |
| --- | --- |
| Broad filters | Decision 1 |
| Label, unseen and flag filters with a search by meaning | **Built (6.8).** Up to 500 matching messages: name them in the filter, 50 a query. More: name those of the sender, if there is one (6.9). Still more: search as usual, then drop what doesn't match, and say the results may be incomplete. [How](../SEARCH-DESIGN.md#by-place-label-unseen-and-flagged) |
| Sender and person filters | **Built for senders (6.8).** Exact counts come from that address's own rows, which carry each message's vector count |
| Changeable fields in the vector index | None, `threadId` included. Core looks it up afterwards |
| Where vector counts live | One row a day for each account, written in the intake commit |
| Beyond the 50 reranked | **Built (6.11).** Results 51 to 100 follow in merged order. Date sort means the newest among the top 100 |
| Rerank timeout | **Built (6.11).** 1 second, then the merged order |
| Splitting words at dots and apostrophes | A text field for the parts of such words. It was to be the tenth, and [is the sixth](../SEARCH-DESIGN.md#full-text-fields) (2027-01-01) |
| Summary length | Retry, then the backup |
| Object sizes for storage classes | Still needs a sample of real mail. A setting, not a design choice |

## Decisions for the owner

All answered on 2026-12-26. Five more, from the security
review, are in [SECURITY.md](SECURITY.md#decisions).

| | Decided |
| --- | --- |
| 1. How far back a broad search by meaning goes | The newest 3,000 vectors (about 1,400 emails), the most tested. **Matching words are still found across the whole period**, since that half is never split. The reply says how far back it went, and a client can ask to go further. **Built (6.8),** with one query for all that is older, which may miss some. To go further, a client searches again with an earlier end |
| 2. Cold start | Measure it first, before building the rest. It is B's main risk, and the pass mark was startup under 1 second cold. **[Measured](../COLD-START.md), and now 3 seconds** (2026-12-30) |
| 3. Imported history | Summarise it up front, at about $37 an account. **Importing itself waits for a later version** |
| 4. Summaries | One for each conversation, not each email |
| 5. AI spending | An alarm only. Nothing pauses by itself |
| 6. Reranking in Oregon | On for every account |
| 7. The web client | In its own [`jmail-web`](https://github.com/jarrod-lowe/jmail-web) repo, created 2026-12-27. Needed only at 0.2 |
| 8. New mail in a thread that is in the trash | The whole thread returns to the inbox. Otherwise an unseen reply could be deleted on the old thread's date |
| 9. Message types describe themselves | Each type's repo registers settings that clients can see: whether it is private, can be created, and how to show it (2026-12-27). [Shape](TYPE-CONTRACT.md#1-registration) |
| 10. Languages | Each service keeps its own words in every language it has, and a client asks for one. Summaries are in the account's language (2026-12-27). [How](PROTOCOL.md#languages) |
| 11. Places and labels | Two separate things. Labels are for narrowing searches, mostly put on by rules, and by hand when needed (2026-12-27). **Superseded inside core by 15.** People still see two things |
| 12. Rules | The user picks which details to match and what each looks like (2026-12-27). [How](RULES.md#conditions). Extended by 16 and 17 |
| 13. App settings | A separate store for each app, known from its login (2026-12-27). [How](PROTOCOL.md#settings-for-each-app) |
| 14. Phone notifications | What they say is each user's choice, for each device (2026-12-27). **That they come by push is superseded:** they come only while the app is open, which shows them itself (2026-12-31). [How](CLIENT-NEEDS.md#phone-notifications) |
| 15. Places are labels | One concept in core. A place is a label that a thread has exactly one of, which core enforces (2026-12-27). [How](ORGANISING.md) |
| 16. Default rules | What places, trash and spam do is in rules, not in special code. The safeguards stay in core (2026-12-27). [Which](RULES.md#the-starting-rules). **That they are special, and can't be removed, is superseded by 43** |
| 17. What your own rules may do | Add labels, archive, and move to any other place, [trash and spam](RULES.md#trash-and-spam) included (2026-12-27). [How](RULES.md#when-your-rule-moves-a-thread). That they can't delete for good is **superseded by 53**, and that trash and spam are only for new threads by **55** |
| 18. Summaries by rule | A rule can leave messages out of the AI summary, or set a summary of your own (2026-12-27). [How](RULES.md#summaries) |
| 19. More for rules to do | Mark seen, notify or not, and correct the kind of sender (2026-12-27). [All the actions](RULES.md#actions). Extended by 29 to 31, and by 39 |
| 20. Rules and search | No rule keeps a message out of search by meaning (2026-12-27) |
| 21. Next steps | A private message, like a note, and not a field of the thread (2026-12-27). Nothing in core is special to it: it is one type with `untilDone`, and the action is `finishMessages` (2026-12-28). [How](ORGANISING.md#messages-to-be-done) |
| 22. Rules that add a message | A rule can add a note or next step to the thread (2026-12-27). Never anything that is sent. [How](RULES.md#adding-a-message) |
| 23. Parsers | They give variables that rules use. A type's own come first, and others, perhaps for spam, later (2026-12-27). **Extended by 33:** they are modules, and may ask core questions |
| 24. Rules are steps | A list read from top to bottom, of three kinds: `run`, `if` and an action (2026-12-27). [Steps](RULES.md). That `stop` in your rule skips only yours is **superseded by 45** |
| 25. What a parser found | Stored on the message, so it runs once (2026-12-27). [How](MODULES.md#keeping-results), as proposed |
| 26. Sweep and Inbox | One place, `inbox`. Core suggests the name Sweep (2026-12-31) |
| 27. No magic names | `run` is the only way a rule gets a value, and its name goes in front (2026-12-27). [How](RULES.md#values). What a trigger gives is the exception, by **49**. That your rules can't read the thread is **superseded by 33** |
| 28. A thread you picked | A rule can put messages in one (2026-12-27). [How](RULES.md#joining-a-thread), as proposed: an answer to you stays with its conversation. That the sender must be verified is **superseded by 55**. If the thread is gone, the rules below decide, and nothing marks the rule (2026-12-31) |
| 29. Keeping messages together | Joining a thread that isn't there yet starts it (2026-12-28). How the thread is found is **superseded by 34** |
| 30. Clearing up by rule | A rule can finish open messages a rule added, and archive a whole thread (2026-12-28). [Finishing](RULES.md#finishing-messages). That a rule must ask for the whole thread is **superseded by 55** |
| 31. Time in rules | A date from the message may set the day a thread comes back, and archiving can be delayed (2026-12-28). **Proposed:** at most 60 days ahead unless the rule says otherwise. How a rule says so is **superseded by 58** |
| 32. Spam check | Skips verified senders you have written to (2026-12-28). [How](RULES.md#spam-check). That those are [contacts](ORGANISING.md#contacts), and so is anybody whose mail you took out of spam, is **superseded** (2027-01-02) |
| 33. Modules | What `run` calls are plugins that can be added, and they may ask core questions. The handler stays very simple (2026-12-28). [How](MODULES.md), as proposed: exact questions listed in a manifest that you approve, and only threads core gave can be handed back. The approval, and questions that differ for each, are **superseded by 49** |
| 34. Tags | An action can store a key and a value on a thread, for later mail to find it by (2026-12-28). [How](RULES.md#tags) |
| 35. Labels on contacts | A group of contacts is just a label on a contact. Rules go by it, and not by lists of addresses (2026-12-28). [How](ORGANISING.md#contacts) |
| 36. Descriptions | Every rule can have one (2026-12-28). [Where](RULES.md#the-stored-form) |
| 37. After everything | Two rules always run last, and give every message a thread and a place (2026-12-28). [What](RULES.md#after-everything). **Proposed:** a third, so that new mail isn't left in trash unless a rule chose that |
| 38. How arguments are written | Every one is named for what it holds, as in `label=lb_shopping`, and there are three ways to write a value (2026-12-28). [Which](RULES.md#the-stored-form) |
| 39. Fields and summarisers | One action, `setMessage`, sets any field of a message, and a rule names the summariser (2026-12-28). [Fields](RULES.md#setting-a-field-of-the-message). [Summarisers](RULES.md#summaries) |
| 40. Rules that send | Not now, and the design leaves room (2026-12-28). [What it needs](RULES.md#later-sending) |
| 41. When a day starts | A thread comes back at 7 am in the account's time zone, and the hour is an account setting (2026-12-28). Whoever sets a timer works that out, as core stores only the moment (2027-01-02). [How](ORGANISING.md#when-a-day-starts) |
| 42. Exceptions in rules | Each is one more `if`, and `containsNot` is added for text and lists (2026-12-28). [How](RULES.md#conditions) |
| 43. Starting rules | Defaults are just the rules you start with. After that each is ordinary, to edit, move, turn off or delete. Only what must happen to keep the system from breaking is fixed: after everything (2026-12-29). [Which](RULES.md#the-starting-rules). **Proposed:** limits go by [what an action does](RULES.md#actions), and never by whose rule it is |
| 44. On or off | A setting on every rule, `enabled` (2026-12-29). A rule that jmail stopped, as when its label is deleted, keeps the setting. [How](RULES.md#turning-a-rule-off) |
| 45. One list for each trigger | Each rule has exactly one trigger, and `stop` ends that run of the list (2026-12-29). Hardly any rule would act on more than one, and those that would, summary and notification, are separate choices anyway. What you see in a list is exactly what runs. [How](RULES.md#order-and-stop) |
| 46. When starting rules change | Nothing changes by itself (2026-12-29). Core lists them as they are now, with versions, and a client compares and decides (2026-12-31). That supersedes core saying what is new, and taking an answer for each. [How](RULES.md#when-starting-rules-change) |
| 47. Blocking a sender | A label on a person, "Blocked", and a starting rule that looks for it (2026-12-29). [How](RULES.md#trash-and-spam) |
| 48. Before a message goes | Rules can hold a message when you press Send, and each checks `message.sendAnyway` if it lets you send it anyway. `allowSendAnyway` on a hold only tells the client whether that may help. They can also do what a rule for new mail can, such as label or choose the thread, and it is done when the message goes. Sending itself is a fixed rule of core's (2026-12-29). [How](RULES.md#before-a-message-goes). **Proposed:** [what the client and core say to each other](CLIENT-NEEDS.md#when-a-message-is-held) |
| 49. Plugins | They receive data from a rule, any data. Like every module they get only their arguments, so a rule passes them a message or a thread, if it has one. Each trigger gives a few values to start from. They ask core the same few questions, with no approval, and reply with data. On or off is for the whole of jmail, and not a user's setting (2026-12-29). [How](MODULES.md#plugins-from-other-repos). **Proposed:** [which two questions](MODULES.md#questions), and [how one is turned off](MODULES.md#turning-a-plugin-off) |
| 50. Clients | Core supports what a client may want, and never says how it does it (2026-12-29). [How](#invariants) |
| 51. `startsWith` and `endsWith` | Two more ways to compare text in an `if` (2026-12-29). [How](RULES.md#conditions) |
| 52. The thread of a message of yours | Rules decide it, like everything else. The call that creates it asks for a thread, `wantedThread`, and a starting rule, "Where you wrote it", accepts that (2026-12-29). [How](RULES.md#after-you-save-or-send). A note gets it in the call that saves it (the owner, 2027-01-02). That it gets it a moment later is superseded. **Proposed:** a message you send gets it just before it goes |
| 53. Deleting by rule | `deleteForGood` works in every list, like any other action (2026-12-29). [How](RULES.md#deleting-for-good). **Proposed:** it deletes the message or the thread, whichever the rule ran for, which is erased 7 days later |
| 54. One trigger for time | `time.comes` runs for a thread when its timer's time has come, whatever that is for: a day, a delay, or a number of days in a place. Going into spam sets that time (2026-12-29). [How](RULES.md#when-its-time-comes). That the number is an account setting is **superseded by 59** |
| 55. Moving and joining | `moveThread` moves a thread from any place to any other, and `joinThread` needs no check of the sender. A careful rule looks first (2026-12-29). [Moving](RULES.md#when-your-rule-moves-a-thread). [Joining](RULES.md#joining-a-thread). [What can go wrong](RULES.md#what-core-doesnt-stop) |
| 56. A rule is JSON | The text that documents use is only for showing one to a person. Nothing reads it, and it has no grammar (2026-12-29). [How](RULES.md#how-rules-are-shown-here) |
| 57. Actions say what they act on | Every action takes a `message` or a `thread` as an argument, and `joinThread` gives the thread it joined. Nothing is worked out behind the rule's back (2026-12-29). [How](RULES.md#order-and-stop) |
| 58. One timer | A thread has at most one. That it has a place to go to then is **superseded by 66**. `setTimer` sets it, and `moveThreadLater` is gone. Moving a thread cancels it, unless the same run sets one: the one surprise, accepted because it prevents a common mistake (2026-12-29). [How](RULES.md#timers). [The surprise](RULES.md#moving-a-thread-cancels-its-timer) |
| 59. After a thread moves | `thread.moved` runs once, after the move, whoever made it. How long mail stays in trash and spam is a starting rule there, "Keep for 30 days" (2026-12-29). So is that archiving marks as seen, "Archived is seen" (2027-01-01). [How](RULES.md#after-a-thread-moves). **Proposed:** [applying such a rule](RULES.md#making-one) to threads already there |
| 60. How a client finds core | Clients call the API directly, and `GET /v1/clients/{name}` tells each one how to connect, with no login (2026-12-30). [How](PROTOCOL.md#how-a-client-connects) |
| 61. How a type registers | One of its own functions sends the manifest when it starts, or on a schedule if the type has no other function. It was the last step of the deploy (2026-12-30). [How](TYPE-CONTRACT.md#1-registration) |
| 62. Mail for a thread in spam | The rules decide what joins one, and not a check in core. The starting rule "More spam" lets in only more from the one verified sender (2026-12-31). [How](DATA-MODEL.md#trash-spam-and-new-mail) |
| 63. What a client knows of | Messages that come in to a thread have numbers, and a client gives back the last one that it had, not a time (2026-12-31). [How](ORGANISING.md#moving-a-thread-that-has-just-changed) |
| 64. Unseen | A thread is unseen if any message that came in to it is. Whatever comes in is, even with an earlier time than what was seen, as a rule says so, "New mail is unseen" (2026-12-31). It is "seen" and "unseen", and not "read" and "unread", as "we don't know if the user actually _read_ anything" (2027-01-02). [How](DATA-MODEL.md#read-state) |
| 65. Deleting locked files | No function does it. What you delete is gone after a known time, and a lock is an exception to that (2026-12-31). [How](DATA-MODEL.md#a-locked-file-goes-later). That `jobs` may bypass Object Lock is superseded |
| 66. What a timer has | A moment, and up to 10 values under names that the rule or the client chose, which the rules read when it comes. None of them, `next` too, means anything to core. Days, hours and time zones are only for the module `times`, and the account's zone and hour come from the module `account` (2027-01-02). [How](RULES.md#timers) |
| Storage | [Invariant 2](#invariants) |

## Checks to build in

Each check has [the starting rules](RULES.md#the-starting-rules) unchanged, unless it says otherwise.

| Check | Passes when |
| --- | --- |
| Cold start | Startup under [3 s cold](../COLD-START.md), five requests at once, measured in Sydney. If it fails: the [A+B hybrid](../ARCHITECTURE-CANDIDATES.md#two-hybrids-are-worth-keeping-in-view), or SnapStart, which for Go needs a container image and hand-written hooks |
| No missed changes | A random client, dropping nudges at will, against bursts of intake and edits, ends equal to the server |
| Fingerprints | Recalculated from the rows after a random run of every kind of edit, and equal |
| No shared storage | CI fails if a repo's Terraform names another's bucket, table or index |
| Same delivery repeated, and killed at every step | One message, no stray label changes |
| Wrong account | Scoped credentials are refused on any scan, on directory rows, and on another account's rows, files and vector index. Kept for good |
| `GetScopedCredentials` | Works in Sydney from the pinned Go SDK. First call timed |
| Full-text index | Created with all [six fields](../SEARCH-DESIGN.md#full-text-fields) and confirmed as `ENHANCED`. Terraform has no setting for it, so `enrich` creates it from Go, and checks it with each message. It was ten fields, and account setup, until 2027-01-01 |
| Upload link into the locked bucket | Accepted with a signed SHA-256 checksum and `If-None-Match: *` |
| Purge | Only tombstones left in DynamoDB, no vectors, and no files in S3 but old versions that [the bucket will remove](DATA-MODEL.md#a-locked-file-goes-later), with replies arriving and indexing under way throughout. No reply lost, and an old delivery sent again stays deleted |
| Direct delete | Survives the event, the daily job and retries for 7 days, and an undo brings it back. The same for closing an account, with mail that came meanwhile |
| Reply before original | One thread, whichever arrives first |
| Mail for a thread in spam | More from its one verified sender joins it. Mail from anybody else, or that may be forged, is in a thread of its own in `inbox`, and so are the answers to it. The same if the thread has ever had mail from two addresses, or any that wasn't verified. With "More spam" off, all of it is in `inbox` |
| Trash, restore, trash again | The 30 days count from the second time. Moving a thread to `trash` that is there already changes nothing |
| New mail in trash | With "Back again" off, or a `stop` above it, new mail in a thread in trash brings it to `inbox`, with no notification. If a rule chose trash for that mail, the thread stays, and so does its timer. The same if the mail and the deletion race, or the mail starts a thread of its own |
| Handover from `ses-mail` | Every "done when" in [SES-MAIL-CHANGES.md](SES-MAIL-CHANGES.md) |
| Security | A type role is refused every call it doesn't need. A person whose login row is removed is refused within a minute. A reset login reaches the same mail, and the old one doesn't. A second kind of login works with no code change. A quarantined email reusing a real email's `Message-ID`, or an exact copy of it, leaves the real one where it was, whichever arrives first. An ID token is refused. A crafted email past every parsing limit is still stored, and holds up no other |
| Restore | To a moment in the middle of a burst of commits. Mail accepted after the restore point is back, purged mail isn't, labels, places and rules set before it are kept, and an old client ends up right. An account created since then can log in, a closed one stays closed, a moved address stays moved, and an invite claimed twice at once still has one owner. Private messages written since then are back as last changed, finished or deleted, those a rule added included, even if that rule was made or edited after the restore point. None appears that was never committed. An open message you edited, then mail whose rule would finish it, both after the restore point: your words are kept, and it is still open |
| Core names no type | CI passes with only `sample` installed, and fails if core imports a type |
| A move that crosses a reply | Archive a thread from a client that missed its newest message: the thread is in `inbox`, unseen. The same when the reply came while the thread was in `inbox`. An automatic reply leaves a thread moved to `desk` there, and brings an archived one back. Several missed messages, one of them archived by a rule, one with a day and one with a timer to archive, end as they would have if they had come after the move. Moving to trash or spam is refused. The same with a message that has the time of one that the client knew of, or an earlier one |
| Settings for each app | Two apps with the same login use the same setting name, and neither sees the other's |
| One place | After random moves, arrivals, rules and returns racing each other, every thread is in exactly one place |
| Core names no ordinary place | CI passes with a data file that has an extra waiting place, and fails if core's code names one other than `inbox`, `trash` or `spam` |
| A rule that archives | One that checks the place first leaves a thread in `inbox` there, and one that doesn't takes all of it. A reply it doesn't match brings an archived thread back. The same when an offline move crosses either |
| A rule that trashes | It takes the thread from any place.  A blocked sender who writes in a conversation gets a thread of their own in spam, and the conversation stays. The next answer joins it, though it names their message first. Mail that only claims to be from somebody with the label "Blocked" still goes to spam |
| Rules that disagree | Two of your rules with different moves give the first one's place, and both their labels, whatever the timing. Changing the order while mail arrives gives one or the other, never a mixture |
| Stop | Nothing below it runs but after everything. With the lists shuffled and some of them missing, suspect mail joins nothing, every thread has a place, and no text goes to the model that a rule below a `stop` said to keep out. A rule changed while its message is being committed gives the old result or the new one, never a mixture |
| Names in rules | A rule with a value and no `run` for it above is refused, and so are a type and a plugin with the same name. The starting rules pass the same check as any other |
| Joining a thread you picked | With a rule that checks the sender, reports from a verified one join it, and one from a forged sender doesn't. With one that doesn't check, both do. An answer to mail you sent, and `suspect` mail, never do. With the thread deleted, being deleted, or merged while the message is being committed, it is in exactly one thread, and visible. With the thread in spam, it is there |
| Keeping messages together | A shop, then a courier who knows only the tracking number: one thread, whichever comes first, and the same if both arrive at once. No number: not joined, and stored. The known thread deleted: a new one. A sender who isn't a contact with the label, or isn't verified, never gets in and sets no tag |
| The worked example | The [spike's](RULES-EXAMPLE.md) rules and walk-throughs run on the real code, with the same results |
| A bad module | One that crashes, is slow, names a thread it wasn't given, asks what it may not, or gives something that isn't in its manifest: none of its values are used, and the message is stored and visible. One turned off gives nothing from the next deploy, its rules show `moduleOff` with their `enabled` as it was, and can be edited and saved. With it removed, they can still be turned off, moved, deleted, and saved without that `run`. A rule can't be saved if it gives a module a value that its trigger doesn't have. One whose needed argument is missing isn't called, and no alarm counts it |
| A rule turned off | One that is off: it does nothing, keeps its place, and saving it with a mistake is refused. A timer it had set still comes. With its label deleted and restored, a rule that was on runs again and one that was off stays off. Those that run after everything aren't in the list, and can't be changed |
| Starting rules gone | Each one off or deleted alone, every pair, and all of them. Every message is stored, in one thread and one place, and suspect mail joins nothing. Without "Join", a new message still notifies, in a thread of its own. Without "Summarise", no request goes to a summary model, not from the sweep, and not for a note. Without "Spam check", its plugin isn't called |
| Deleting by rule | One email deleted as it arrives, in a thread with others: the next step it finished is done, and nothing else of it shows, in search or on a phone. One in no thread makes none. Delivered again, neither returns. No rule for a message deletes a thread. One you send goes, and then your copy does.  An exact copy of mail you sent arrives: no rule runs, and nothing changes but the delivered address. With `if order.number missing` above the delete and `order` down, nothing is deleted.  An undo within 7 days brings each back |
| Starting rules that change | A new `rev` changes no account's rules. Renaming, moving or turning off a copy doesn't mark it edited, and changing a step does. With the new steps and `rev` in `from`, it is an unedited copy of the new version, in its old place. With only the `rev`, its steps stay. An old `rev` is refused. One that was deleted can be put back. Steps that change without a new `rev` fail a test |
| Rules for what you save | The answer to saving a note has its thread. A note that asks for a thread is in it, in the place that it was in, and one in trash comes back. A note that asks for none, or for one that is gone, ends in a new one, in `now`. Killed at any step, called again with the same key, or sent twice at once, there is one message in one thread. With a rule that breaks, the rest still run |
| After everything | With the handler made to fail on every message, or no rules at all, each is in a thread and a place |
| Contacts | `@shop.example` covers `mail.shop.example`, and not `evil-shop.example`. The closest match wins alone. Two contacts never have one address, also if both ask at once. That `@co.nz` and a shared host are refused is **superseded** |
| Labels that come with starting rules | The first message of a new account brings the label "Blocked" with the rules, in one commit. An account from before gets it with the rule, in one call. Another label of that name makes it "Blocked 2". Once it is renamed or deleted, nothing makes it again. With no room for it the rule is refused, and mail still arrives |
| Clearing up by rule | A build fails, then passes: its next step is done and the thread archived. An order from two senders: the same. With another open message in it, it stays |
| Timers | A rule sets one for 7 am in a week, with values of its own, and when it comes another rule reads them and moves the thread where they say. One more than 400 days ahead, or with a value missing, isn't set. A move by hand cancels a timer, one to the same place doesn't, and one that sets a timer keeps that one. An undo puts back both, with the values. However they race, a thread has one due row |
| A time from a message | With the first module that reads one: a bill due in 2099, last year, on no date, or tomorrow with 3 days taken off is in `inbox` |
| When its time comes | A thread in trash with a `next` is moved there, and not deleted. The list runs once for each thread, also when no rule moves it, when killed at every step, and after two days with no hourly job. If core fails once it is tried again, and the rules notify once. A thread that "Its time" moves to trash stays there for its 30 days. After a restore, nothing in trash is deleted until timers are turned on again |
| Archiving marks as seen | Archive an unseen thread: it is seen, in the same change, and one moved elsewhere stays unseen. One that a rule archives stays unseen too. Marked unseen in the same change, it is unseen. New mail that arrives while the rules run is unseen in the end, and where its own rules put it. Two rules that move a thread back and forth run once. If the rules crash, the move stands |
| After a thread moves | Trashed by hand, by a rule, by its timer, and as a new thread's first place: the list runs once, and the thread has a timer of 30 days. Set with the move, a timer stays. A rule there that moves the thread again doesn't start the list again. Made to fail, the move stands. "Keep for 30 days" made 60 and applied: threads already there go 60 days from then |
| When a day starts | A thread due today is still waiting at 6:59 and back in `now` by 8:00, in the account's time zone, on the days the clocks change too. None comes back twice. That waiting threads follow a change of time zone or hour is **superseded** (6.20) |
| Spam check | Mail from a contact skips it. Mail forged in a contact's name doesn't |
| Looking at a thread | A rule looks at the thread of an order before joining it, and sees its place and labels. With another device moving that thread at the same moment, the rules run again. A third thread besides the message's own fails, and the message is stored. A commit with every row at its limit fits. Looking at the thread that a forged reply header names changes nothing in it |
| A module runs once | Three rules that run it, a commit that starts again with the same answers, and a delivery killed just before the commit: one call. If an answer changed, or a part it wants of a thread: one more. A restore makes none |
| A broken rule | One of your rules made to fail: the others still run, and the message is stored. One action made to fail: it is in `inbox`, in a thread of its own, with no summary. With "Suspect mail" broken, suspect mail still joins nothing. If the rule said `summariser=none`, its text still isn't sent to the model |
| Kept out of summaries | Marked text in a message that a rule leaves out is in no request to the model: not when a later message arrives, nor from the sweep or a new parse |
| Your own summary | It shows at once with no model call, and a later message that doesn't match replaces it |
| A type with `summarise` off | A next step, then an email, in one thread: the text sent to the summary model holds the email only, and so does the daily sweep's |
| Marked seen by rule | A friend's unseen email, then one a rule marks seen, in one thread: the thread is unseen. A thread where a rule marked everything seen can still be marked unseen, and stays so |
| Open messages | Two in a thread: the thread row alone gives the newer and a count, then the older once it is done. The thread's place, date and read state don't change |
| A rule that adds a message | One failing email delivered five times, killed at each step, adds one next step. Ten more failing emails add none until it is done. A deleted one doesn't return. A rule can't be saved with a type that sends or that others can see. A commit with every row at its limit fits: 4 tags, 2 messages added and 2 finished |
| By hand wins | A label taken off by hand stays off, whatever arrives and whichever rules run |
| Search in a label | A search in a label of 50 among 100,000 messages finds what the same search finds when only those 50 exist |
| Cancel a send | Cancelled at the very moment it is due: it is either sent or a draft again, never both |
| Who a message is to | A rule can hold a message by an address in Bcc, by how many it goes to, or because one of 100 people has the label "Blocked", in under 2 seconds. A plugin that wants a message's `to` gets every address, and one run for a note gets its text. What a recipient is sent never shows Bcc |
| The thread of a message of yours | A reply asks for its thread and is in it. A rule above "Where you wrote it" sends one whose subject starts with a project's name to that project's thread, with the same reply headers, and an answer to it goes there too. With "Where you wrote it" deleted, each starts its own. A rule before sending sees the place of the thread asked for, and nothing for none. Asked for in `trash`, the thread is in `inbox`. With the thread deleted for good first, the draft is still there and goes in a new one. Two new messages with one subject are in two threads. One sent to yourself is there once, in the thread your rules for sent messages chose. The type is never asked to send one that has no thread. With those rules made to fail, it goes within about a minute, from a new thread in `inbox`. Killed at any step, it is sent once. If the type can't send it, it is in its thread and says so |
| What rules ask for before a message goes | A label, a thread, a place and a next step, all asked for before sending: none is there while the message is held, or after a cancel, and each is there once when it has gone. The thread chosen there wins over "Where you wrote it", and a `stop` there skips nothing in the `message.saved` list. Sent a second time after an edit, only what the second run asked for counts. A tag that moves before the time to cancel is over changes nothing: the message goes where the rule chose when Send was pressed. If that thread was deleted by then, "Where you wrote it" has its turn. Three next steps from the two lists: two are added |
| How text starts or ends | `endsWith "@club.example"` finds one address among many in `message.to`, in any case, and with a space after it. It doesn't hold for `evilclub.example`, or for a missing value. Empty text is refused |
| A message that a rule holds | It stays a draft, on every device, and nothing goes to the type. With two holds, one of which has `allowSendAnyway=false`, the answer gives both. Sent again with `sendAnyway`, a rule that checks the mark lets it go, and one that doesn't holds it again, whatever its `allowSendAnyway` says. Editing the draft clears the mark. `sendAnyway` works the same on a first send. The list runs once for each press. With every rule or plugin broken, it goes. The same send repeated, or two at once, never sends twice. A client that knows nothing of holds gets an error |
| Unsubscribe | A link to a private address, one that redirects there, or a name that changes between the check and the call, reaches nothing |
| Private messages | A draft that replies to, quotes, forwards or takes a file from one is refused, and so is a manifest that would let one be sent |
| Registration | A refused manifest leaves the last good one in use, and mail still arrives. After a wipe, the type registers again with no deploy |
| Words | Registration refuses a manifest with an incomplete `en`, or a translation whose placeholders differ. Core's own have a phrase for each kind of error and each list |

## Later features

| Feature | Where it lands |
| --- | --- |
| Importing old mail | `jmail-email` reads it, core stores it. [Notes](DATA-MODEL.md#import-a-later-version) |
| RSS | A new repo: a schedule, `fetch`, its own table, the contract. [Worked through](TYPE-CONTRACT.md#proof-what-rss-would-need) |
| Notes and next steps: messages you write that go to nobody | A new repo, [little more than two manifests](TYPE-CONTRACT.md#types-that-only-save) |
| Texts, calls | A new repo each. Recordings are files, and transcripts are `text` |
| Replying on another channel | Core: an action names the target message and the type to send with |
| Moving, merging and splitting threads | Core: [chunked jobs](DATA-MODEL.md#moving-merging-and-splitting) |
| Plugins for rules: orders, builds, bills, spam checking | A repo each, with [one function that core calls](MODULES.md#plugins-from-other-repos) |
| Rules that send, such as an automatic reply | Core: [a message of a type that sends](RULES.md#later-sending) |
| Rules that act on more than an arriving message | [The rules](RULES.md) already have a **when**. They must not read summaries |
| Notifications | The open app shows them, on [a live update](PROTOCOL.md#live-updates). [To settle](CLIENT-NEEDS.md#phone-notifications) |
| Scripts and assistants | Scoped tokens on `/v1`, through a second authoriser |
| Shared accounts | More membership rows. Read state is by account, so personal read state would need new rows |
