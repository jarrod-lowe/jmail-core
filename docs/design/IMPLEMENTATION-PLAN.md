# Implementation plan

How to build [the detailed architecture](architecture/README.md), as goals made of small pull requests.
Written 2026-12-27, against rdk at commit `289aa18`. **Proposed: nothing here is built.**

**It stops at a working API. There is no UI in it** (the owner, 2026-12-27), as a lot about the UI is still to
be worked out. What waits for it is under [Later](#later).

**The order follows use, not layers.** The first target is one real thing from end to end: an email someone
sent you, coming back from the API when you ask for your inbox. Everything before that exists only to reach
it.

| Goal | When it's done, you can | Repos |
| --- | --- | --- |
| [1](#goal-1-the-base-works-and-is-fast-enough) | Know that a cold start is under a second, or change the design | core |
| [2](#goal-2-log-in-and-call-the-api) | Log in, and call the API from your command line | core |
| [3](#goal-3-a-real-email-comes-back-from-the-api) | **Get your own new email back in a list.** Real testing starts | core, email, `ses-mail` |
| [4](#goal-4-read-an-email) | Read it whole: text, safe HTML, attachments, and its conversation | core, email, `ses-mail` |
| [5](#goal-5-deal-with-an-email) | Archive, label, flag and bin it | core |
| [6](#goal-6-find-things) | Search by words and by meaning | core |
| [7](#goal-7-summaries) | Get a summary of each conversation | core |
| [8](#goal-8-never-lose-one) | Know that no email is lost, and that a backup can be restored | core, email, `ses-mail` |
| [9](#goal-9-delete-for-good-and-export) | Have things really deleted, and take a copy out | core |

Goals 1 to 4 are in order. After that, 5 to 8 can go in any order, except that 7 needs PRs 6.1 and 6.5, and 9
needs 6.1 and 6.5 too. This is all of [the concept's 0.1](CONCEPT.md#versions), plus the API that 0.2's client
will call.

## Rules for every pull request

1. **One step, and `main` always works.** Aim for under 300 lines written by hand. Generated files don't
   count. If "and" is needed to describe it, split it.
2. **Wire it first, fill it later.** New infrastructure arrives with a stub, and the code follows. What a stub
   does depends on who is waiting:

   | Waiting | The stub | Because |
   | --- | --- | --- |
   | A person or a caller | Answers 501 with `serverFail` | They find out at once |
   | A queue holding mail | Fails, so the message stays in the queue | Nothing is lost. The queue isn't connected to real mail yet |
   | A queue of work that can be redone | Counts it and accepts it | Failing would fill the dead-letter queue and set off alarms. The daily sweep redoes the work |

3. **Tests first**, as [CLAUDE.md](../../CLAUDE.md) says.
4. **Core before types.** Something a type needs is deployed before the PR that uses it.
5. **The API is written down as it grows.** A PR that adds or changes a call updates the OpenAPI document, and
   the tests check real replies against it. The UI will be designed from that document.
6. **Changes to stored data are additive.** Until people rely on jmail, an environment may be wiped instead
   (below).
7. **A PR marked 🔑 needs you.** It adds AWS permissions, so an administrator must run rdk's `bootstrap.sh` in
   each environment **before it merges**, or the deploy fails. These are kept apart from code PRs, so there
   are few of them.
8. **After goal 8, a PR that stores something new also teaches the [repair
   job](architecture/DATA-MODEL.md#backup-restore-and-export) about it,** and tests a restore. Otherwise a
   restore would lose it, or bring back what was deleted.

"Done" always means deployed to `test` and checked there, as well as what the table says.

**Nobody relies on jmail in this plan, so everything stored can be thrown away.** Without a UI, Gmail stays
your real mailbox and every address keeps going there too. That is what lets goal 3 store something simple and
goal 4 improve it. An empty jmail can be filled again from `ses-mail` (PRs 3.13 and 4.6).

**Agents use the command line on test only.** On prod it shows real mail, so only you run it there.

## How rdk is used

rdk makes each repo's Terraform, permissions and pipeline. The needs below come from what jmail does, checked
against rdk's code. They aren't taken from rdk's own list of what jmail would need.

**A missing kind rarely has to hold us up.** `kind: terraform` can make any AWS resource, so each need is one
of:

- **Blocks:** no reasonable way round it. Do it in rdk before the PR named.
- **Kind wanted:** start with `kind: terraform` if the kind isn't ready, and swap later.
- **Raw is fine:** used once, so a kind isn't worth making.

**Swapping isn't free for things that hold data.** Going from raw Terraform to a kind changes the resource's
address, so Terraform would delete the table and make a new one. The last cheap moment is the fresh start
[before anyone relies on jmail](#before-anyone-relies-on-it). **So the kinds for the table and the user pool
must exist by then,** or rdk must be able to adopt a resource that already exists.

### Everything needed from rdk, in order

| | Need | First needed | Class |
| --- | --- | --- | --- |
| R1 | **Nothing private in a public repo:** account numbers come from GitHub secrets, and job logs show no plan or apply detail | 1.2 | Blocks |
| R2 | **Deploy roles that can't read data or secrets** | 1.2 | Blocks |
| R3 | A `lambda` without the tracing layer, and without the tracer in rdk's own start-up code | 1.7 | Blocks the measurement |
| R4 | A tagged release to pin. There are none yet | 1.2 | Wanted. A commit can be pinned meanwhile |
| R5 | Plain settings on a `lambda`, as environment variables | 1.6 | Wanted. An `access` profile's values do it meanwhile |
| R6 | Kind: HTTP API. Routes to functions, IAM or JWT for each route, throttling | 1.4 | Kind wanted |
| R7 | Kind: DynamoDB table. Expiry, stream, point-in-time recovery, deletion protection, and separate read and write grants, neither allowing `Scan` | 1.5 | Kind wanted, **before anyone relies on it** |
| R8 | Kind: user pool with a managed login and an app client | 2.1 | Kind wanted, **before anyone relies on it** |
| R9 | Publish an address in SSM, and read one another repo published, **coping when it isn't there yet** | 2.7 | Kind wanted |
| R10 | Kind: queue. Dead-letter queue, trigger, one-at-a-time and concurrency limits, delay, partial failures, a rule in another repo allowed to send, and a trigger paused by hand that stays paused | 3.11 | Kind wanted |
| R11 | `s3-bucket`: versions, Object Lock and lifecycle | 3.4 | Kind wanted. Use rdk's bucket now, with a raw module beside it for these settings, so nothing holding data is ever swapped |
| R12 | A function allowed to call one other repo's API, by method and path | 3.17 | Raw is fine. The raw module must attach a policy naming **the exact API** to the function's role. rdk's own `access` can only name every API in the account, so test could call prod |
| R13 | Kind: alarm, on a metric or on a pattern in a log | 3.11 | Kind wanted |
| R14 | Kind: schedule that calls a function | 6.5 | Kind wanted |
| R15 | Room for permissions. rdk allows 6,144 characters for a repo's deploy permissions, and the same for what its functions may do | Unknown | **Blocks when core outgrows it.** Write down the size at every 🔑, and have rdk split the policy before it fills |
| R16 | Adopt an existing resource without replacing it | Once people rely on it | Wanted. Blocks any later swap of something that holds data |
| – | Event bus, Pipe and rules; vector bucket; Step Functions | 6, 9 | Raw is fine |

**On R2, the most serious.** Both of rdk's deploy roles have AWS's `ReadOnlyAccess`, for the whole account,
and any pull request from a branch in the repo can use the plan role. In the shared account that reaches
`ses-mail`'s stored email **from the first bootstrap,** before jmail holds anything. `ses-mail` also keeps its
Gmail login tokens in SSM. They are encrypted, but with the default key, which probably lets this role read
them. The fix is small: refuse the actions that read contents (objects other than its own state, table rows
and streams, vectors, log contents, SSM parameters, secrets), as rdk already refuses `sqs:ReceiveMessage`.
Published addresses stay allowed, as Terraform needs them.

**On R1.** rdk commits account numbers and says so openly. AWS doesn't treat them as secret, but [our
rule](../../CLAUDE.md#privacy) forbids it, and a number can't be taken back out of a public repo's history.
rdk also prints the whole plan to the job log, which [SECURITY.md](architecture/SECURITY.md#delivery) rules
out. Its summary comment on the pull request, which shows only names and counts, is fine.

### What jmail doesn't need from rdk

- **A static site kind, for now.** The UI will need one: a bucket, CloudFront and built files.
- **Deploying a PR to test before it merges.** See [decision 3](#decisions-for-the-owner).
- **A general way to share resources between repos.** Repos share entry points only, so R9 and R12 are enough.
- **Kinds for the raw rows above.** Each is used once.
- **Different resources in different environments.** A raw module can already look at the environment's type.

## Goal 1: the base works, and is fast enough

**Done when** the slowest of five requests at once, all cold, starts in under 1 second, measured from Sydney.
Nothing here is useful by itself, so it is as short as it can be. It comes first because failing it changes
the design.

**rdk:** R1, R2 and R3 block. R4 to R7 are wanted.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 1.1 | core | CI: format, lint, unit tests, vulnerability and secret checks. A check that no Terraform names another repo's bucket, table or index | A bad example of each fails |
| 1.2 🔑 | core | The rdk project with a `test` environment and nothing in it | An empty apply succeeds from `main`. No account number in the repo or its logs. **The plan role is refused** an email and a parameter in `ses-mail` |
| 1.3 | core | `api` Lambda answering 501 to everything | Invoking it returns the error shape in [PROTOCOL.md](architecture/PROTOCOL.md#errors) |
| 1.4 🔑 | core | HTTP API sending `/v1/*` to `api`, IAM only for now, throttled. The first test run after each deploy, allowed to call it | A signed call gets the 501. An unsigned one is refused |
| 1.5 🔑 | core | The table, with `PK`, `SK` and an expiry attribute. `api` may read and write, but not scan | `api` starts with the table's name. Nothing uses it yet |
| 1.6 🔑 | core | `GET /v1/startup` does its real work on made-up rows: membership with its own role, then one account's rows with credentials limited to that account | Rows return. **The limited credentials are refused** on another account's rows and on a scan. This test stays for good |
| 1.7 | core | `make cold-start`: five calls at once to new instances, with and without the tracing layer. Results written down | Numbers recorded, and tracing settled |

**Stop here and decide.** Pass: carry on. Fail: SnapStart, or [the A+B
hybrid](ARCHITECTURE-CANDIDATES.md#two-hybrids-are-worth-keeping-in-view), before anything else is built.

## Goal 2: log in and call the API

**Done when** you log in with a passkey, run one command, and get back your name and an empty inbox.

**rdk:** nothing blocks. The user pool and published address kinds (R8, R9) are wanted.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 2.1 🔑 | core | User pool, managed login and app client, with [every setting in SECURITY.md](architecture/SECURITY.md#sessions). The app client is for the command line, so it returns to `localhost` | Someone made by hand can add a passkey and log in |
| 2.2 🔑 | core | A made-up test user, and an IAM-only call that returns a token for it. The call works in test only | Prod has no route to it |
| 2.3 | core | `/v1/*` needs a login token with jmail's own scope. The tests after each deploy, and `make cold-start`, now log in as the test user | No token, an ID token and a token without the scope are each refused |
| 2.4 | core | Rows for users, logins and memberships. The operator command that creates a user and links an issuer and `sub`. `startup` reads them | Startup names the user and account. A valid login with no rows gets `forbidden` |
| 2.5 | core | The `jmail` command: `jmail login` opens Cognito's page in a browser, using a maintained OAuth library. `jmail call GET /threads` calls anything and prints the reply | You drive the API as yourself. No token is printed or left readable by others |
| 2.6 | core | The OpenAPI document, starting with `startup` and the errors. Tests check replies against it | A reply that doesn't match fails CI |
| 2.7 🔑 | core | Publishes its API and login addresses | Another repo can read them, and nothing private is in them |

One general `jmail call` is enough for the whole plan, so no later goal needs work on the command.

The tests after a deploy run in rdk's `post-apply` hook, which is what makes a failure in test hold back prod.
That hook has no secrets from GitHub, hence 2.2. The login pages themselves are Cognito's, and are checked by
hand.

## Goal 3: a real email comes back from the API

**Done when** an email sent to your address is in the reply to `jmail call GET /threads` within 30 seconds,
and in Gmail as before. It has the sender, subject, preview and time. **This is where real testing starts.**

**rdk:** nothing blocks. R10, R11 and R13 are wanted. R12 is raw.

`note` is the made-up message type that core tests with. It gives the API something to return in 3.8, before
any of the email work. The email and `ses-mail` PRs can go on beside core's.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 3.1 | core | `contract`, a Go module of its own: the envelope and `content.json` as types and JSON Schemas. Tagged, as other repos can only use a tagged version | Good and bad samples pass and fail as they should. CI fails if the types and schemas differ, and tests this module too |
| 3.2 | core | `ingest` Lambda on `/sys/v1/types/<type>/*`, IAM only, answering 501. CI fails if core names a type | A role allowed one type is refused another |
| 3.3 | core | Address rows, the operator command to claim an address, and `addresses:resolve` | The first candidate that is claimed wins |
| 3.4 | core | The `files` bucket, versioned, and `messages:prepare` returning upload links | A file with the wrong checksum is refused |
| 3.5 | core | The [commit helper](architecture/DATA-MODEL.md#commits): one transaction, a condition on everything read, retries | A random test with commits racing each other ends correct |
| 3.6 | core | `messages:commit`: stores the envelope, then the message, a thread of its own and the log row | The same delivery sent twice, or killed at any step, leaves one message |
| 3.7 | core | Commits also write the list rows (`inbox`, `all`, `unread`) and each month's totals. `startup` and `GET /threads` read them | Newest first, one page, with the right unread count |
| 3.8 | core | `typekit`, also a tagged module: the signed client. `make note` sends a note through it | **A note comes back from `GET /threads`** |
| 3.9 | core | [Registration](architecture/TYPE-CONTRACT.md#1-registration): a type sends its manifest at each deploy. `startup` lists the types | A bad manifest fails the deploy, and the last good one stays |
| 3.10 🔑 | email | New repo: CI, and an rdk project with nothing in it | An empty apply succeeds |
| 3.11 🔑 | email | The queue, its dead-letter queue and alarm, and a `receive` that always fails. Publishes the queue's address and `receive`'s role | A hand-made event ends in the dead-letter queue, and the alarm reaches you |
| 3.12 | `ses-mail` | [Changes 3 and 4](architecture/SES-MAIL-CHANGES.md): the raw-email endpoint and its published address. Off unless an environment names its jmail, as it does for JMAP today | A link opens that one email. Any role but `receive` is refused. **`ses-mail` prod still deploys, with it off** |
| 3.13 | `ses-mail` | **New, change 8:** keeps the fields of the jmail event for each email, for 90 days | Kept for every email the router handles from then on |
| 3.14 | `ses-mail` | [Change 1](architecture/SES-MAIL-CHANGES.md#1-a-deliver-to-jmail-action): the `deliver-to-jmail` action, used by no rule yet | A rule with both actions triggers both |
| 3.15 | `ses-mail` | [Change 2](architecture/SES-MAIL-CHANGES.md#2-a-rule-to-jmails-queue): the rule to the queue, with the same switch | Exactly the agreed fields reach the queue |
| 3.16 | email | The parser for headers, as a library, with its [limits](architecture/EMAIL.md#limits-on-hostile-email) | Handles the old repo's samples and a fuzz test. Past a limit it still returns the headers |
| 3.17 🔑 | email | `receive` finds the accounts. An address nobody owns goes to `unrouted`. The rest still fails | **Test's role is refused by prod's API**, checked again in 3.22 |
| 3.18 | email | `receive` fetches the email, and stores the raw file and headers | **An email to a test address comes back from the API.** One that can't be parsed is stored too |
| 3.19 | email | Body text and the preview, with charsets | The list shows a preview |
| 3.20 | email | Spam and `senderVerified`, from SES's verdicts | As [EMAIL.md](architecture/EMAIL.md#what-email-supplies) says |
| 3.21 | core | `make reset`, with a dry run. Refuses prod | Test is empty and still works |
| 3.22 🔑 | core, email | A `prod` environment. One PR in each, in that order | A merge deploys test, runs its tests, then deploys prod |

**3.13 is worth doing first of all.** Only email from that day on can be sent to jmail again later.
`ses-mail`'s stored files don't record SES's verdicts, or the full list of recipients.

Then, one step at a time: turn jmail on in `ses-mail` prod, claim your address in jmail, and give its routing
rule **both** `forward-to-gmail` and `deliver-to-jmail`.

**Before that last step,** check that R2 is live in the account, that an alarm reaches you, and that no
subject, address or body is in any of jmail's logs, queues or metrics.

## Goal 4: read an email

**Done when** everything in an ordinary day's email can be had from the API, in a form a UI could show safely.

**rdk:** nothing new.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 4.1 | core | `GET /threads/{id}` with bodies, and `POST /files:link` | A thread and its text return in one call |
| 4.2 | email | [Safe HTML](architecture/EMAIL.md#parsing): allowlist, remote images disarmed | A set of attack emails comes out harmless |
| 4.3 | email | Stores attachments and inline pictures as files | Each has the right name, type and checksum |
| 4.4 | core | [Joins messages into threads](architecture/TYPE-CONTRACT.md#how-core-finds-the-thread) by the keys they carry | One thread, whichever arrives first. Mail suggested as spam joins nothing |
| 4.5 | email | Supplies the thread keys | A real conversation comes back in order, as one thread |
| 4.6 | `ses-mail` | A command that sends the last N days of the events kept by 3.13 to jmail again. Only for email whose rule has `deliver-to-jmail` now | Run twice, it leaves one copy of each. Nothing dropped as spam or a virus is sent |

4.6 refills jmail after a wipe, with everything since 3.13. It isn't the [import
feature](architecture/DATA-MODEL.md#import-a-later-version), which stays out.

## Goal 5: deal with an email

**Done when** a day's email can be sorted entirely through the API.

**rdk:** nothing new.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 5.1 | core | `POST /threads:modify` for read and unread, with `Idempotency-Key` | Sent twice, it changes things once. The reply gives the new state |
| 5.2 | core | Archive, trash, spam and back again. New mail [brings a thread back](architecture/DATA-MODEL.md#trash-spam-and-new-mail) to the inbox, except where the rule for spam says not | Each move can be reversed, restoring the labels it had. Real mail can't be hidden by a thread marked as spam |
| 5.3 | core | Labels: create, rename, delete, put on, take off. Flags, and the `flagged` list | Up to 100 threads in a call, with a result for each |
| 5.4 | core | `POST /messages:modify`, for the read state of one message | Marking one email unread leaves the others alone |
| 5.5 | core | `GET /threads` for any label, a page at a time | A label of 5,000 threads can be read to its end, with none missed or repeated |

**Trash doesn't empty until goal 9.**

## Goal 6: find things

**Done when** you find an old email by describing it, in under 2 seconds.

**rdk:** the schedule kind (R14) is wanted, and the stream from R7. The bus, Pipe, rule and vector bucket are
raw. Bedrock calls cost money, so the first one needs your approval.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 6.1 🔑 | core | Stream → Pipe → bus → rule → `index` queue → `enrich` stub | Storing a message counts one event, holding IDs only |
| 6.2 🔑 | core | The vector bucket, and permission for the embedding model. Account setup creates the index, from Go | All ten fields, confirmed as `ENHANCED`. Credentials for another account are refused |
| 6.3 | core | Splitting text into chunks, counted the same way by `ingest` and `enrich` | Matches [SEARCH-DESIGN.md](SEARCH-DESIGN.md) on made-up mail |
| 6.4 | core | `enrich` embeds and stores | A new message is in the index within minutes |
| 6.5 🔑 | core | The `jobs` Lambda and its daily sweep: finds messages not indexed, and queues them. It also clears abandoned uploads. `jobs` has its own input type, as three kinds of caller will use it. A one-off run covers everything, counting each message's chunks first | All mail from before 6.4 is indexed. Embedding cost is recorded for each account, with an alarm |
| 6.6 | core | `POST /search` with text only | The [search spike's](spikes/SEARCH-SPIKE-STATUS.md) made-up questions score as they did |
| 6.7 | core | Commits write rows for each address and person | Everything from one address can be listed. Mail with 1,000 recipients is still stored |
| 6.8 | core | Filters: dates, sender, label, unread, flagged. Broad ones [split into date windows](SEARCH-DESIGN.md) | The reply says how far back it went, and if anything was left out |
| 6.9 | core | `GET /people`, and everything from one person | People made from your mail come back, with their messages |
| 6.10 🔑 | core | Reranking in Oregon, with its 1-second limit | With it blocked, search still answers, and says so |

## Goal 7: summaries

**Done when** each conversation in the list has a summary you find useful.

**rdk:** the delay comes with R10. For 7.4, an ordinary apply would switch a paused trigger back on. A raw
module can be told to leave it alone, and a queue kind must do the same.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 7.1 🔑 | core | `summarise` queue with its 2-minute delay, to a stub in `enrich`, with permission for both models | Three quick messages in a thread lead to one job that isn't skipped |
| 7.2 | core | Writes a summary with Nemotron Nano 3 30B. The API returns it, marked as written by AI | Saving a summary doesn't queue another one. It is plain text with no links |
| 7.3 | core | Too long or cut off: ask again, then Nova Lite | Lengths recorded, as counts only |
| 7.4 | core | Spending alarm. Pausing by hand, with a runbook | Still paused after a deploy. Search indexing carries on |
| 7.5 | core | The sweep covers missing summaries | Older conversations have one |

## Goal 8: never lose one

**Done when** all seven [`ses-mail` changes](architecture/SES-MAIL-CHANGES.md) are done, which 0.1 requires,
and a restore has been tried for real.

**rdk:** the alarm kind (R13) is wanted.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 8.1 | `ses-mail` | [Change 5](architecture/SES-MAIL-CHANGES.md#5-retry-for-24-hours): retry for 24 hours, dead-letter queue, alarm | Permission removed and put back, the email still arrives |
| 8.2 | `ses-mail` | [Change 6](architecture/SES-MAIL-CHANGES.md#6-stop-hiding-errors): stop hiding errors. **Already being worked on** | As that page says |
| 8.3 | core, email | `messages:lookup`, and the canary ID passed through. One PR in each | A canary email is found, with its labels |
| 8.4 | `ses-mail` | [Change 7](architecture/SES-MAIL-CHANGES.md#7-the-canary-checks-jmail): the canary checks jmail | Stopping `receive` sets off the canary's alarm |
| 8.5 🔑 | core, email | The rest of the alarms, a dashboard, and `make redrive`. One PR in each | Each alarm has been made to go off once |
| 8.6 | core, email | Reading a message back and replacing its content, and a command that parses stored email again. One PR in each | A better parser reaches email already stored |
| 8.7 🔑 | core | Point-in-time recovery, deletion protection, and Object Lock for 30 days | A locked file can't be deleted. An upload link still works into the locked bucket |
| 8.8 🔑 | core | A stub in `jobs` for the [repair job](architecture/DATA-MODEL.md#backup-restore-and-export), and the copies of ownership changes it needs | Ownership changes are copied out before the caller is told |
| 8.9 | core | The repair job, in three PRs: ownership, then mail, then thread state | A restore to the middle of a burst of mail passes the parts of the [Restore check](architecture/README.md#checks-to-build-in) that exist by now. The rest come under rule 8 |

## Goal 9: delete for good, and export

**Done when** something deleted is really gone everywhere, on time, and you hold a full copy of your mail.

**rdk:** Step Functions is raw. `jobs` needs a permission that no other function has, to delete locked files.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 9.1 | core | Trash and spam get a due date. Everything already there gets one 30 days from now | Trash, restore, trash again: the second date counts |
| 9.2 🔑 | core | `jobs` queue, state machine and the permission, with a purge that only reports what it would delete | A week of reports looks right |
| 9.3 | core | The real purge | [Nothing left](architecture/README.md#checks-to-build-in) but tombstones, with replies arriving throughout |
| 9.4 | core | `POST /threads:delete`: recent login, hidden at once, erased after 7 days, operator undo | An old login gets `loginTooOld`. An undo on day 6 works |
| 9.5 🔑 | core | `exports` bucket, and `POST /exports` | The export opens in another mail program |

## Later

Not planned in detail. Each gets its own goals and pull requests when its turn comes.

| | What | Waits for |
| --- | --- | --- |
| **A UI** | `jmail-web`, on CloudFront. It adds a second app client in Cognito and starts from the OpenAPI document | You, on what it should be |
| **Staying in step** | Month fingerprints, `POST /sync`, `POST /threads:get`, and live updates | The UI. The nightly recount fills in older months, so nothing is lost by waiting |
| **Sending** | Drafts, `send` and `outcomes`, bounces from `ses-mail`, attachments to upload | Whether `jmail-email` or `ses-mail` calls SES ([left open](architecture/EMAIL.md#sending-03)). It can go before the UI if you want it |
| **Other people** | Invites, limits and quotas, closing an account, a second kind of login | Someone else wanting an account |

`ETag`, `Client-Version`, a separately written client, settings for each type and `announce-accounts` wait
too.

### Before anyone relies on it

That is, before an address stops going to Gmail:

- **Prod moves to its own AWS account,** as a fresh start and not a move of data. It is refilled by 4.6.
  Published addresses must then be readable from another account, which SSM allows through AWS RAM (to check).
- **The table and user pool use rdk's kinds,** and not raw Terraform.
- **Your own domain name, if you want one.** A passkey belongs to the login page's domain, so changing it
  later means everyone adds theirs again.
- **A security review of the real code and permissions,** and the rest of [Before really going
  live](architecture/SECURITY.md#before-really-going-live).

## Decisions for the owner

| | Recommendation | Otherwise |
| --- | --- | --- |
| 1. Account numbers in public repos | Add R1 to rdk first | Drop our rule. AWS doesn't call them secret, but it can't be undone |
| 2. Names | rdk makes `jmail-core-<env>-api`. **Accept that,** and change our `jmail-<env>-core` rule. The environment is still in the middle, and one pattern still matches one environment of one repo | rdk learns a second naming style, or every repo shares the project name `jmail` and its deploy permissions |
| 3. No deploy to test before merging | **Accept it.** Merging deploys test and runs its tests, and prod deploys only if they pass. Small PRs make a bad merge cheap to undo. This changes [the concept's](CONCEPT.md#ways-of-working) "a pull request is deployed to test" | rdk needs a way for one PR at a time to hold test, and to put it back |
| 4. Approving each prod deploy | Not needed: test's results are the gate, and merging is your decision, as the concept says | rdk supports a required reviewer. Worth adding once people rely on it |

If 2 and 3 are agreed, the architecture, the concept and [CLAUDE.md](../../CLAUDE.md) need updating to match,
in a PR of their own before 1.1. That PR also covers three smaller differences: rdk's folders (`handlers/`,
`rdk/`, `terraform/`) replace `cmd/` and `infra/`; `ses-mail`'s change 5 comes in goal 8, not in the same
release as 1 to 4; and 3.13 with 4.6 becomes its eighth change.
