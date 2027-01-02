# Jmail Core Concept

I currently use gmail for my email. There are some restrictions with what I can
do there that I would like to get past, and I want more control over my data.
So, I want to build my own messaging service: a universal inbox, starting with
email. This does *not* include speaking SMTP; I'll use AWS SES to do that.

I have a previous attempt - see `../jmap-*` (separate repos, not in this one;
[summarised here](research/01-previous-attempt.md)). In that, I tried to stick to the
JMAP standard. However, as I worked on it, I found that the standard is rarely
implemented as defined. Each service and client has a set of extensions they
require to operate, so you can't just pick up an existing client and use it.
Features I wanted also required extensions that didn't yet exist. Eventually, it
became clear that trying to stick to the JMAP standard was making it difficult,
if not impossible, to implement what I want. This repo will be the start of a
new attempt, borrowing what worked from `../jmap-*`, while not trying to stick
to the JMAP standard.

## Goals

The main things I want, beyond what Gmail gives me:

- **AI summaries of threads.**
- **Control of my data**: where it lives, who can see it, and being able to
  take it elsewhere or delete it for good.
- **A universal inbox**: email, RSS and later other kinds of message in one
  place, in the same threads and the same search.

## Scope

Receiving and sending email over SMTP is handled by an existing project,
`../ses-mail`. It already does inbound routing (exact address, normalised
address, whole domain, catch-all), spam, virus and sender-authentication
checks, forwarding, bouncing, and an end-to-end canary. When mail arrives for
us, it sends us a message, and later it will send mail on our behalf. None of
that is in scope here: this project starts where ses-mail hands over.

Email is only the first kind of message. The aim is a universal inbox: RSS is
likely next, and then perhaps text messages, phone calls and others. Each of
those will have its own equivalent of ses-mail, something that gets items from
the outside world and hands them to us (and, where it makes sense, sends things
out).

Gmail and this system will run side by side for a while, with ses-mail
delivering to both.

### Which account a message is for

In the previous system, ses-mail's routing table decided this: an address
routed to JMAP named the internal account ID (and even the mailbox) directly,
so ses-mail had to know our internal identifiers.

This time, ses-mail still decides *whether* a message comes to us (routing,
spam and authentication checks), and hands it over with the recipient
address. This system owns which addresses belong to which account. Sending
needs the same mapping anyway, to know which addresses an account can send
from and to reply from the address a message was sent to.

## Versions

Each version is a starting point, open to change as things turn up.

- **0.1: intake and storage.** Accept email from ses-mail and do everything
  needed to store it, with its data and metadata (parsing, threading, people,
  files, search indexing, summaries). Just enough of an API to test that.
- **0.2: a client.** A client that can display and find threads and messages.
- **0.3: sending email.**

Later features, not designed for yet but not to be ruled out:

- RSS, then other message types (text messages, phone calls, ...).
- **Notes** (2026-12-27): a message type for what you write yourself, in any thread or a new one. Nobody
  else ever sees them. A next step is one too, kept on its thread's row until it is done.
- Languages other than English. Nothing may rule them out (2026-12-27).
- Smarter threading, including working out that a new message of one type
  belongs in a thread of another type.
- Moving messages between threads, merging threads, and splitting them.
- Merging people by hand. Adding contacts, with labels for rules to use, is [a list of its
  own](architecture/ORGANISING.md#contacts) (the owner, 2027-01-02).
- Rules that send something, such as an automatic reply. None can now, and [the design leaves
  room](architecture/RULES.md#later-sending) (2026-12-28).
- Automatic rules that archive or flag messages as they arrive. Rules that label
  have [been designed](architecture/RULES.md) (2026-12-27).
- Bulk import of existing history from Gmail. Its summaries are made up front (2026-12-26).
- Push notifications to phones. **Decided:** notifications come only while the app is open, so there is no push
  (2026-12-31).
- Programmatic access for scripts or AI assistants, with scoped tokens.
- Calendar invites in email.
- AI help beyond summaries, such as sorting or prioritising.

## Messages and threads

- **Messages of many types.** A message is one item from any source: an email,
  an RSS entry, a text message, a phone call. All types share a common core, so
  they can be listed and searched together: who it's from, who it's to, when, a
  title or subject, a short preview, attachments, and read state.
  Each type also has its own detail that only it understands, such as email
  headers and MIME parts, or a call's duration and recording.
- **New types don't disturb existing ones.** Adding a type doesn't change the
  core or the other types.
- **Intake is idempotent for every type.** Each source has its own way of
  recognising a duplicate (Message-ID for email, entry ID for RSS), and retries
  or redelivery never create a second copy.
- **Sources work differently.** Some push to us (ses-mail sends a message when
  mail arrives), and some have to be pulled on a schedule (RSS). Both have to
  fit.
- **Threads are first class.** A thread is an ordered group of messages, and
  the messages don't have to be the same type: an email, a text in reply, then
  a phone call. A thread has its own identity and state, and is what the inbox
  usually shows.
- **Every message belongs to exactly one thread.**
- **Messages are threaded automatically by type-specific rules**: email by
  `In-Reply-To` and `References`, falling back to the subject; texts by
  contact; RSS by feed or by article. Threading copes with messages arriving out
  of order. For now, a thread only gains a message of another type when the
  user replies on a different channel; working that out automatically comes
  later. So do moving a message to another thread, merging threads, and
  splitting one, so the model shouldn't rule those out.
- **Read state is split between message and thread.** Each message has its own
  read state, and a thread is unseen if any message that came in to it is
  (2026-12-31). So marking one message seen doesn't make the thread seen if another
  is unseen, and a new message arriving makes the thread unseen again. This
  replaces "reading the latest message does".
  [How that's modelled](architecture/DATA-MODEL.md#read-state).
- **Places and labels** (2026-12-27). A thread is in exactly one place, which says
  what you're doing with it: Inbox, Now, one of the waiting places, Archive, Trash
  or Spam. It can also have any number of labels, which say what it's about and are
  mainly for narrowing a search. There's one Inbox across all message types.
  Inside core a place is a label too, one that a thread has exactly one of.
  [How](architecture/ORGANISING.md).
- **Rules** (2026-12-27) are lists of steps, run when something happens: check this,
  then do that. Every account starts with some, which do such things as bringing a
  thread back, checking for spam and asking for an AI summary. You can edit, move,
  turn off or delete any of them (2026-12-29). Rules can label, archive and move, mark as seen, choose
  what notifies you, leave messages out of AI summaries or set the summary, and
  add a note or next step, put messages in a thread you picked or
  keep those about one thing together, act after a delay or on a date, and hold a
  message you are about to send (2026-12-29).
  What a rule knows comes from modules, and [more can be added](architecture/MODULES.md) (2026-12-28).
- **Labels belong to threads,** and a flag is one of them. This is the starting assumption;
  leave room to move them to messages if implementation shows that's the
  better choice.
- **Archive, trash, spam and deletion.** Archiving removes a thread from the
  Inbox, whether you do it or a rule does. Trash keeps things for a set period, then deletes them for good,
  unless you turn that off.
  Threads that get past ses-mail's checks can be marked as spam, or as not
  spam. Deleting for good really removes everything: the messages, their
  files, and anything derived from them, such as search entries and summaries.
- **People are a concept in their own right.** A person has zero or more
  addresses for each message type: email addresses for email, numbers for
  texts, numbers for calls, feeds for RSS, and so on. An address belongs to a
  type, not just to the person: a phone number that takes calls can't
  necessarily take texts, so the same number can be listed for one type and not
  the other. This lets a mixed-type thread show who's who, lets threading and
  search work by person as well as by address, and tells a client which
  channels it can use to reach someone. Each account has its own people. For
  now, a person is created automatically for every address we see, and marked
  as created automatically. Merging comes later. The contacts that you add
  yourself, and put labels on, are [another
  list](architecture/ORGANISING.md#contacts) (the owner, 2027-01-02).
- **Search works across types.** One search covers every message type at once,
  and narrowing to particular types is just another filter. Filters on the
  common fields (sender, recipient, date, label, read and flagged state) mean
  the same thing for every type. A filter on a person matches any of their
  addresses, whatever the type. Free-text and meaning-based search cover each
  type's own content too: an email's body, an RSS article's text, a call's
  transcript. Results can be shown as messages or as threads. A new type becomes
  searchable when it's added, without changing search for the others.
- **Replies target a specific message**, usually the latest in its thread, but replying to one part way through is
  common even with plain email. The reply joins the same thread, unless a rule of yours says otherwise (2026-12-29).
- **Outbound messages belong in threads too.** A message sent through a type's
  channel (via ses-mail for email) appears in its thread like any other.
- **Showing mixed threads is for client UI design.** How a mixed-type thread is
  shown, and which channel a reply goes out on by default, will come out of the
  client UI design; the protocol only has to support replying to any message.

## Carried over from the previous attempt

There are a number of things I really liked in the previous project, such as
the following. Where they say "mail", read "message" unless it's specific to
email.

### Talking to clients

- One call per screen: operations are designed around what a client is likely to show.
  A query returns the items themselves, with the fields the client asks for,
  not just IDs to fetch afterwards.
- Bulk operations: one call can act on many items of the same kind (e.g. label
  40 threads, or mark them seen), reporting success or failure per item.
- A startup call: one request returns what every client needs at launch
  (account, enabled features, limits, labels, and the first page of the
  inbox).
- No general-purpose batching. The old "send a list of steps, with later steps
  using earlier results" was a feature of JMAP. It costs a lot of protocol
  handling, forces every request through a single dispatcher, and defeats HTTP
  caching. The calls above cover what it was used for, and independent requests
  can run in parallel. If clients later need to combine data freely, a standard
  query layer is the option to consider, not a homemade protocol.
- Staying up to date: a client that has been offline or asleep can catch up
  quickly and cheaply, without reloading everything, however long it's been
  away. A client holds only the part of the data it cares about (e.g. recent
  threads, the threads on screen, the labels) rather than a full copy, and
  catching up applies to that part. Within it, the client ends up with exactly
  what the server has, with nothing missed and nothing duplicated. It can widen
  or narrow what it holds at any time, such as when the user scrolls far back
  in a big inbox.
- Explicit protocol versions from the start, so old clients (particularly
  mobile apps that update late) keep working while the server moves on.
- Discovery: a client can ask what accounts it has, what features are on, and
  what limits apply, rather than having them hard-coded.
- Live updates: an open client sees new messages and changes made elsewhere
  (on another device, or by background processing) within seconds, without the
  user refreshing.
- Predictable errors: a small fixed set of error kinds, reported per request
  or, for bulk operations, per item.

### Shape of the system

- A small, stable core (identity, accounts, the request protocol, file storage)
  with features added around it. Adding a feature, such as a new kind of data or
  a new method, doesn't require changing the core.
- Features stay apart: one feature never reaches into another's data, only uses
  what it exposes.
- Features can react to things that happen elsewhere. For example, when an
  account is created, each message type sets up what it needs for that
  account.
- Two kinds of caller: people, through a login, and trusted automated processes
  (ses-mail and other sources, background jobs, tests), with their own
  credentials. Both can reach the same operations. Every operation checks that the caller is allowed
  to act on the account named.
- Access is invite-only for now. An invited person's account is set up on their
  first login, with no other manual provisioning, and with a quota.
- Room for later: more than one account per person, and shared accounts.

### Files and attachments

- Raw messages and attachments are stored once, never changed, and referred to
  by an opaque ID.
- Uploads and downloads of any size, without going through a size-limited or
  costly path. Access is checked, and download links expire.
- Quota is checked before an upload is accepted, and abandoned uploads get
  cleaned up.
- Deleting is fast for the user, and the actual clean-up happens reliably
  afterwards. Anything marked deleted can't be downloaded.
- Any secret or key involved can be rotated without downtime, and something
  warns when one is due.

### Message features

- Email is parsed properly: its MIME structure, every charset (with a clear
  flag when decoding was lossy), encoded headers, address lists and dates.
  Large bodies can be truncated, with a flag saying so.
- Search that combines exact filters with free-text and meaning-based search,
  and highlights the matches (see "Search works across types" above).
- An AI summary of each thread (and possibly of each message).
- Slow work (indexing, summaries, clean-up) happens in the background and
  doesn't hold up intake or the user.

### Client experience (from the demo webmail client)

Core has to make these possible. Whether a client does them is [its own choice](architecture/README.md#invariants)
(2026-12-29).

- Changes show on screen instantly and sync in the background, rolling back if
  the server rejects them.
- Multi-level undo and redo.
- Any position in a big inbox can be reached without paging, with data loaded
  just ahead of where the user scrolls.

### Operations

- Background work retries failures, sets aside what keeps failing, raises an
  alert, and has a runbook for recovery.
- Observable: structured logs, tracing that follows a request end to end, and
  dashboards and alarms (including for unusual behaviour).
- End-to-end checks: ses-mail's canary already sends real mail regularly; it
  should be able to confirm that the mail arrived here and appeared in the
  inbox.

### Ways of working

- Infrastructure as code, for separate test and prod environments, all driven
  from a Makefile.
- Strictly test-first, with code structured so it's easy to test.
- Don't hide errors: missing configuration is a failure, never a cue to quietly
  do nothing.
- Developer conveniences: a generated test user, an easy way to get a token, and
  an environment reset (with a dry run).
- Tests that use an independent client to check the protocol behaves as
  documented.
- Automated checks on every change: formatting, linting and static analysis
  for all code, infrastructure definitions and docs (including spelling and
  Markdown style). The same checks run locally through the Makefile and in the
  pipeline, and a failing check blocks the change.
- Security checks in the pipeline: known vulnerabilities in dependencies,
  secrets committed by mistake, and insecure infrastructure settings.
- Every change goes through a pull request; the main branch is protected and
  always deployable.
- A real test environment for development: work in progress can be deployed
  from my machine to test quickly, to try it against real AWS services, real
  clients and real incoming messages (e.g. from ses-mail's test environment),
  before raising a pull request. Mocks and local emulation don't replace this.
- Prod is only ever deployed from the pipeline, never from a laptop. Merging the
  pull request is the gate: once merged, it's deployed to test, the end-to-end
  tests run there, and it goes on to prod only if they pass. Prod deploys need no
  separate approval. (Changed 2026-12-27: a pull request used to be deployed to
  test before merging, which rdk doesn't do.)
- Infrastructure changes show their planned effect for review before they're
  applied.
- Changes to how data is stored are safe to apply to the live system, since
  merging deploys straight to prod: no downtime, and old and new code can run
  side by side while a change rolls out.
- Dependencies are kept up to date automatically, with updates going through
  the same checks.
- Each deployable part declares the permissions it needs, and is given no more.

## Non-functional requirements

### Region

- I'll deploy into ap-southeast-2, but nothing is tied to a region: the code
  uses whichever region it's deployed into, and the system can be deployed into
  any region that has the services it needs.
- Don't design around any service that isn't available in ap-southeast-2.
  **One exception is approved** (2026-12-24): search may send the query and up
  to 50 email excerpts to Cohere Rerank on Bedrock in Oregon (us-west-2), as that
  model isn't offered in Sydney. It applies to every account (2026-12-26).
- Prefer Australia for personal mail. Going outside is fine when there's a real
  need: say why, and ask the owner first.

### Scale

- Users: me, plus perhaps a few family or friends. Design for tens of accounts,
  not thousands.
- Data: about 20 years of history per account, roughly 500,000 messages and
  50 GB of files. Importing from Gmail is a large one-off load.
- Arrival rate: hundreds of messages a day per account, with bursts (an RSS
  poll, a busy mailing list).

### Cost

- Low standing costs overall: close to zero when idle, and roughly $10–20 a
  month at normal personal use. Cost grows with use, not with time.
- AI work (summaries, search indexing) is the main variable cost. It has an
  alarm and no cap (2026-12-26).

### Responsiveness

- Startup and opening a thread take under about 1 second; most other calls
  under about 300 ms. An occasional slow first request after idle is acceptable, up to
  [3 seconds](COLD-START.md).
- Search takes under about 2 seconds.
- A new message appears within about 30 seconds of its source handing it over.
  Summaries and search indexing can lag by minutes.

### Durability and availability

- Once a message is accepted from a source, it is never lost.
- Data can be restored to an earlier point in time, and raw messages are
  protected against accidental deletion for a period.
- Everything can be exported in standard formats (e.g. mbox or EML for email),
  so the data is never locked in.
- Best effort is fine for reading. Intake must never drop a message: if we're
  unavailable, the source has to be able to hold it and retry.

### Security and privacy

- Encrypted at rest and in transit.
- Strict separation between accounts.
- Message content sent to AI services stays within AWS and isn't used for
  training.
- Login supports multi-factor authentication.
- Retention rules can be set where they matter (e.g. call recordings).

### Clients

- Web first, with mobile or native clients later.
- Usable over slow or unreliable connections.

### Maintainability

- One person can run it: little to patch, nothing to babysit, and upgrades
  apply in place.

## Task

Lets work up a few overall architectures - using AWS - that we could use to
implement a new attempt at this. We should avoid standing fees wherever
possible; so no EC2 or permanent ECS. Serverless is the best, so even limit
lambda if there are other options available. At this time we are looking only
for a few general architecture options - turning the chosen one into a detailed
architecture will come later.

**Where this has got to:** the options are in
[ARCHITECTURE-CANDIDATES.md](ARCHITECTURE-CANDIDATES.md). The owner chose B on
2026-12-26, and its detailed design is in [architecture/](architecture/README.md). Nemotron Nano 3 30B will write the
summaries ([decided 2026-12-26](spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26)).
