# Implementation plan

How to build [the detailed architecture](architecture/README.md), as goals made of small pull requests.
Written 2026-12-27, against rdk at commit `289aa18`. **Proposed: nothing here is built.**

**The order follows use, not layers.** The first target is one real thing on one screen: an email someone
sent you, showing in a list in your browser. Everything before that exists only to reach it.

| Goal | When it's done, you can | Repos |
| --- | --- | --- |
| [1](#goal-1-the-base-works-and-is-fast-enough) | Know that a cold start is under a second, or change the design | core |
| [2](#goal-2-log-in-and-see-an-empty-inbox) | Log in from a browser and see an empty inbox | core, web |
| [3](#goal-3-a-real-email-shows-in-the-inbox) | **See your own new email in the list.** Real testing starts | core, email, web, `ses-mail` |
| [4](#goal-4-read-an-email) | Read it, with pictures, attachments and the rest of the conversation | core, email, web |
| [5](#goal-5-deal-with-an-email) | Archive, label, flag and bin it. Usable daily, beside Gmail | core, web |
| [6](#goal-6-rely-on-it) | Stop needing Gmail as the safety copy | all |
| [7](#goal-7-find-things) | Search by words and by meaning | core, web |
| [8](#goal-8-summaries) | See a summary of each conversation | core, web |
| [9](#goal-9-live-and-instant) | See changes at once, on every device | core, web |
| [10](#goal-10-delete-for-good-and-export) | Have things really deleted, and take a copy out | core, web |
| [11](#goal-11-send) | Reply, and write new email | all |
| [12](#goal-12-other-people) | Give someone else an account | core, web |

Goals 1 to 6 are in order. After that the order is yours, within these limits:

| Goal | Needs first |
| --- | --- |
| 8 | 7.1 (events), and 7.5 (the daily sweep) for older conversations |
| 9 | Nothing |
| 10 | 7.1 |
| 11 | 7.1. **If replying matters more to you than searching, do 7.1 and then this** |
| 12 | 10, for closing an account. The rest can go any time |

This cuts across [the concept's versions](CONCEPT.md#versions): the client (0.2) starts in goal 2, not after all
of 0.1. Between them, goals 1 to 10 cover 0.1 and 0.2. Goal 11 is 0.3.

## Rules for every pull request

1. **One step, and `main` always works.** Aim for under 300 lines written by hand. Generated files don't count.
   If "and" is needed to describe it, split it.
2. **Wire it first, fill it later.** New infrastructure arrives with a stub, and the code follows.
   What a stub does depends on who is waiting:

   | Waiting | The stub | Because |
   | --- | --- | --- |
   | A person or a caller | Answers 501 with `serverFail` | They find out at once |
   | A queue holding mail | Fails, so the message stays in the queue | Nothing is lost. The queue isn't connected to real mail yet |
   | A queue of work that can be redone | Counts it and accepts it | Failing would fill the dead-letter queue and set off alarms. The daily sweep redoes the work |

3. **Tests first**, as [CLAUDE.md](../../CLAUDE.md) says.
4. **Core before types before web.** Something a client or type needs is deployed before the PR that uses it.
5. **The web app never shows a button that doesn't work.** A half-built feature stays off the screen.
6. **Changes to stored data are additive.** Until the end of goal 6, an environment may be wiped instead
   (below).
7. **A PR marked 🔑 needs you.** It adds AWS permissions, so an administrator must run rdk's `bootstrap.sh` in
   each environment **before it merges**, or the deploy fails. These are kept apart from code PRs, so there
   are few of them.
8. **After goal 6, a PR that stores something new also teaches the [repair
   job](architecture/DATA-MODEL.md#backup-restore-and-export) about it,** and tests a restore. Otherwise a
   restore would lose it, or bring back what was deleted.

"Done" always means deployed to `test` and checked there, as well as what the table says.

**Until the end of goal 6, everything stored can be thrown away.** Every address also goes to Gmail, so
jmail holds a second copy. That is what lets goal 3 store something simple and goal 4 improve it. An empty
jmail can be filled again from `ses-mail` (PRs 3.14 and 4.9).

## How rdk is used

rdk makes each repo's Terraform, permissions and pipeline. The needs below come from what jmail does,
checked against rdk's code. They aren't taken from rdk's own list of what jmail would need.

**A missing kind rarely has to hold us up.** `kind: terraform` can make any AWS resource, so each need is one
of:

- **Blocks:** no reasonable way round it. Do it in rdk before the PR named.
- **Kind wanted:** start with `kind: terraform` if the kind isn't ready, and swap later.
- **Raw is fine:** used once, so a kind isn't worth making.

**Swapping isn't free for things that hold data.** Going from raw Terraform to a kind changes the resource's
address, so Terraform would delete the table and make a new one. Goal 6 ends with a new, empty prod, which
is the last cheap moment. **So the kinds for the table and the user pool must exist by PR 6.11,** or rdk
must be able to adopt a resource that already exists.

### Everything needed from rdk, in order

| | Need | First needed | Class |
| --- | --- | --- | --- |
| R1 | **Nothing private in a public repo:** account numbers come from GitHub secrets, and job logs show no plan or apply detail | 1.2 | Blocks |
| R2 | **Deploy roles that can't read data or secrets** | 1.2 | Blocks |
| R3 | A `lambda` without the tracing layer, and without the tracer in rdk's own start-up code | 1.7 | Blocks the measurement |
| R4 | A tagged release to pin. There are none yet | 1.2 | Wanted. A commit can be pinned meanwhile |
| R5 | Plain settings on a `lambda`, as environment variables | 1.6 | Wanted. An `access` profile's values do it meanwhile |
| R6 | Kind: HTTP API. Routes to functions, IAM or JWT for each route, throttling | 1.4 | Kind wanted |
| R7 | Kind: DynamoDB table. Expiry, stream, point-in-time recovery, deletion protection, and separate read and write grants, neither allowing `Scan` | 1.5 | Kind wanted, **by 6.11** |
| R8 | Kind: static site. Private bucket, CloudFront, a second origin for the API, built files uploaded, and one file filled in for each environment | 2.5 | Kind wanted |
| R9 | Kind: user pool with a managed login and an app client | 2.1 | Kind wanted, **by 6.11** |
| R10 | Publish an address in SSM, and read one another repo published, **coping when it isn't there yet** | 2.4 | Kind wanted |
| R11 | Kind: queue. Dead-letter queue, trigger, one-at-a-time and concurrency limits, delay, partial failures, a rule in another repo allowed to send, and a trigger paused by hand that stays paused | 3.12 | Kind wanted |
| R12 | `s3-bucket`: versions, Object Lock, lifecycle and CORS | 3.4 | Kind wanted. Use rdk's bucket now, with a raw module beside it for these settings, so nothing holding data is ever swapped |
| R13 | A function allowed to call one other repo's API, by method and path | 3.18 | Raw is fine. The raw module must attach a policy naming **the exact API** to the function's role. rdk's own `access` can only name every API in the account, so test could call prod |
| R14 | Kind: alarm, on a metric or on a pattern in a log | 3.12 | Kind wanted |
| R15 | Kind: schedule that calls a function | 7.5 | Kind wanted |
| R16 | Room for permissions. rdk allows 6,144 characters for a repo's deploy permissions, and the same for what its functions may do | Unknown | **Blocks when core outgrows it.** Write down the size at every 🔑, and have rdk split the policy before it fills |
| R17 | Adopt an existing resource without replacing it | After goal 6 | Wanted. Blocks any later swap of something that holds data |
| – | Event bus, Pipe and rules; vector bucket; live channel; Step Functions | 7, 9, 10 | Raw is fine |

**On R2, the most serious.** Both of rdk's deploy roles have AWS's `ReadOnlyAccess`, for the whole account,
and any pull request from a branch in the repo can use the plan role. In the shared account that reaches
`ses-mail`'s stored email **from the first bootstrap,** before jmail holds anything. `ses-mail` also keeps
its Gmail login tokens in SSM. They are encrypted, but with the default key, which probably lets this role
read them. The fix is small: refuse the actions that read contents (objects other than its own state, table
rows and streams, vectors, log contents, SSM parameters, secrets), as rdk already refuses
`sqs:ReceiveMessage`. Two things stay allowed, as Terraform needs them: published addresses, and the web
app's own files.

**On R1.** rdk commits account numbers and says so openly. AWS doesn't treat them as secret, but [our
rule](../../CLAUDE.md#privacy) forbids it, and a number can't be taken back out of a public repo's history.
rdk also prints the whole plan to the job log, which [SECURITY.md](architecture/SECURITY.md#delivery) rules
out. Its summary comment on the pull request, which shows only names and counts, is fine.

### What jmail doesn't need from rdk

- **Deploying a PR to test before it merges.** See [decision 3](#decisions-for-the-owner).
- **A general way to share resources between repos.** Repos share entry points only, so R10 and R13 are enough.
- **Kinds for the raw rows above.** Each is used once.
- **Different resources in different environments.** A raw module can already look at the environment's type.

## Goal 1: the base works, and is fast enough

**Done when** the slowest of five requests at once, all cold, starts in under 1 second, measured from
Sydney. There is no screen in this goal, so it is as short as it can be. It comes first because failing it
changes the design.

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

## Goal 2: log in and see an empty inbox

**Done when** you open the address on your phone, log in with a passkey, and see your name and an empty inbox.

**rdk:** nothing blocks. R8, R9 and R10 are wanted. rdk builds only Go, so until R8 the web build runs in its
build hook. The files are built once for every environment, so anything that differs between them (addresses,
and the content security policy that names them) goes in one page that Terraform fills in.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 2.1 🔑 | core | User pool, managed login and app client, with [every setting in SECURITY.md](architecture/SECURITY.md#sessions). Return address: `localhost`, in test only | Someone made by hand can add a passkey and log in |
| 2.2 | core | `/v1/*` needs a login token with jmail's own scope. `make get-token` for tests | No token, an ID token and a token without the scope are each refused |
| 2.3 | core | Rows for users, logins and memberships. The operator command that creates a user and links an issuer and `sub`. `startup` reads them | Startup names the user and account. A valid login with no rows gets `forbidden` |
| 2.4 🔑 | core | Publishes its API and login addresses | Another repo can read them, and nothing private is in them |
| 2.5 🔑 | web | New repo: rdk project, CI, and a page that says "jmail" on CloudFront. Publishes its address | The page opens on a phone |
| 2.6 | web | CloudFront sends `/v1/*` to the API | The page shows "not logged in", from a real 401 |
| 2.7 | core | Adds the web app's published address as a login return address. **None published yet is not an error,** or a new environment could never start | Login returns to the page. Core still deploys with the address missing |
| 2.8 | web | Log in and out, using a maintained OpenID library. No login code of ours | Works on phone and laptop. Logging out wipes local data |
| 2.9 | web | The inbox screen, from `startup`, with an empty state | You see it on your phone |
| 2.10 🔑 | core | A made-up test user, and an IAM-only call that returns a token for it. The call works in test only | Prod has no route to it |
| 2.11 🔑 | web | A browser test of the inbox after each deploy, using that token | It fails when the inbox is broken on purpose |

The tests after a deploy run in rdk's `post-apply` hook, which is what makes a failure in test hold back
prod. That hook has no secrets from GitHub, hence 2.10. The login pages themselves are Cognito's, and are
checked by hand.

Core and web each need the other's address, which is why 2.7 is on its own.

## Goal 3: a real email shows in the inbox

**Done when** an email sent to your address shows in jmail within 30 seconds, and in Gmail as before. The
list shows sender, subject, preview and time. **This is where real testing starts.**

**rdk:** nothing blocks. R11, R12 and R14 are wanted. R13 is raw.

`note` is the made-up message type that core tests with. It puts something on the screen in 3.10, before any
of the email work. The email and `ses-mail` PRs can go on beside core's.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 3.1 | core | `contract`, a Go module of its own: the envelope and `content.json` as types and JSON Schemas. Tagged, as other repos can only use a tagged version | Good and bad samples pass and fail as they should. CI fails if the types and schemas differ, and tests this module too |
| 3.2 | core | `ingest` Lambda on `/sys/v1/types/<type>/*`, IAM only, answering 501. CI fails if core names a type | A role allowed one type is refused another |
| 3.3 | core | Address rows, the operator command to claim an address, and `addresses:resolve` | The first candidate that is claimed wins |
| 3.4 | core | The `files` bucket, versioned, and `messages:prepare` returning upload links | A file with the wrong checksum is refused |
| 3.5 | core | The [commit helper](architecture/DATA-MODEL.md#commits): one transaction, a condition on everything read, retries | A random test with commits racing each other ends correct |
| 3.6 | core | `messages:commit`: stores the envelope, then the message, a thread of its own and the log row | The same delivery sent twice, or killed at any step, leaves one message |
| 3.7 | core | Commits also write the list rows (`inbox`, `all`, `unread`) and each month's totals. `startup` and `GET /threads` read them | Newest first, one page, with the right unread count |
| 3.8 | core | `typekit`, also a tagged module: the signed client. `make note` sends a note through it | A note is stored in test |
| 3.9 | core | [Registration](architecture/TYPE-CONTRACT.md#1-registration): a type sends its manifest at each deploy. `startup` lists the types | A bad manifest fails the deploy, and the last good one stays |
| 3.10 | web | The inbox list. Checks for new mail each minute, and when you return to the app | **A note shows on your phone** |
| 3.11 🔑 | email | New repo: CI, and an rdk project with nothing in it | An empty apply succeeds |
| 3.12 🔑 | email | The queue, its dead-letter queue and alarm, and a `receive` that always fails. Publishes the queue's address and `receive`'s role | A hand-made event ends in the dead-letter queue, and the alarm reaches you |
| 3.13 | `ses-mail` | [Changes 3 and 4](architecture/SES-MAIL-CHANGES.md): the raw-email endpoint and its published address. Off unless an environment names its jmail, as it does for JMAP today | A link opens that one email. Any role but `receive` is refused. **`ses-mail` prod still deploys, with it off** |
| 3.14 | `ses-mail` | **New, change 8:** keeps the fields of the jmail event for each email, for 90 days | Kept for every email the router handles from then on |
| 3.15 | `ses-mail` | [Change 1](architecture/SES-MAIL-CHANGES.md#1-a-deliver-to-jmail-action): the `deliver-to-jmail` action, used by no rule yet | A rule with both actions triggers both |
| 3.16 | `ses-mail` | [Change 2](architecture/SES-MAIL-CHANGES.md#2-a-rule-to-jmails-queue): the rule to the queue, with the same switch | Exactly the agreed fields reach the queue |
| 3.17 | email | The parser for headers, as a library, with its [limits](architecture/EMAIL.md#limits-on-hostile-email) | Handles the old repo's samples and a fuzz test. Past a limit it still returns the headers |
| 3.18 🔑 | email | `receive` finds the accounts. An address nobody owns goes to `unrouted`. The rest still fails | **Test's role is refused by prod's API**, checked again in 3.24 |
| 3.19 | email | `receive` fetches the email, and stores the raw file and headers | **An email to a test address shows on your phone.** One that can't be parsed is stored too |
| 3.20 | email | Body text and the preview, with charsets | The list shows a preview |
| 3.21 | email | Spam and `senderVerified`, from SES's verdicts | As [EMAIL.md](architecture/EMAIL.md#what-email-supplies) says |
| 3.22 | web | Marks a sender who isn't verified | Shown for anything but `yes` |
| 3.23 | core | `make reset`, with a dry run. Refuses prod | Test is empty and still works |
| 3.24 🔑 | core, email, web | A `prod` environment. One PR in each, in that order. Then run core's deploy again, so it finds the web app's address | A merge deploys test, runs its tests, then deploys prod |

**3.14 is worth doing first of all.** Only email from that day on can be sent to jmail again later.
`ses-mail`'s stored files don't record SES's verdicts, or the full list of recipients.

Then, one step at a time: turn jmail on in `ses-mail` prod, claim your address in jmail, and give its
routing rule **both** `forward-to-gmail` and `deliver-to-jmail`.

**Before that last step,** check that R2 is live in the account, that an alarm reaches you, and that no
subject, address or body is in any of jmail's logs, queues or metrics.

## Goal 4: read an email

**Done when** you can read your ordinary day's email in jmail without opening Gmail to see something properly.

**rdk:** nothing new. Text comes through the API. Pictures and downloads from S3 need no CORS.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 4.1 | core | `GET /threads/{id}` with bodies, and `POST /files:link` | A thread and its text return in one call |
| 4.2 | web | Open an email and read it as plain text | Works on phone and laptop |
| 4.3 | email | [Safe HTML](architecture/EMAIL.md#parsing): allowlist, remote images disarmed | A set of attack emails comes out harmless |
| 4.4 | web | Shows the HTML in a locked-down frame. A button loads remote pictures | A script or a CSS `url()` that got past the sanitiser still does nothing |
| 4.5 | email | Stores attachments and inline pictures as files | Each has the right name, type and checksum |
| 4.6 | web | Inline pictures, and attachments to open or save | A PDF opens on a phone |
| 4.7 | core | [Joins messages into threads](architecture/TYPE-CONTRACT.md#how-core-finds-the-thread) by the keys they carry | One thread, whichever arrives first. Mail suggested as spam joins nothing |
| 4.8 | email, web | Email supplies the keys. The app shows a conversation, latest open and the rest folded. One PR in each | A real conversation reads in order |
| 4.9 | `ses-mail` | A command that sends the last N days of the events kept by 3.14 to jmail again. Only for email whose rule has `deliver-to-jmail` now | Run twice, it leaves one copy of each. Nothing dropped as spam or a virus is sent |

4.9 refills jmail after a wipe, with everything since 3.14. It isn't the
[import feature](architecture/DATA-MODEL.md#import-a-later-version), which stays out.

## Goal 5: deal with an email

**Done when** you can get your inbox to empty, using only jmail.

**rdk:** nothing new.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 5.1 | core | `POST /threads:modify` for read and unread, with `Idempotency-Key` | Sent twice, it changes things once. The reply gives the new state |
| 5.2 | web | Unread shown in bold. Opening marks as read | The unread count is right |
| 5.3 | core | Archive, trash, spam and back again. New mail [brings a thread back](architecture/DATA-MODEL.md#trash-spam-and-new-mail) to the inbox, except where the rule for spam says not | Each move can be reversed, restoring the labels it had. Real mail can't be hidden by a thread marked as spam |
| 5.4 | web | Buttons and swipes for those, with undo | An emptied inbox stays empty after a reload |
| 5.5 | web | Archive, Trash, Spam and All mail | Everything stored can be reached |
| 5.6 | core | Labels: create, rename, delete, put on, take off. Flags, and the `flagged` list | Up to 100 threads in a call, with a result for each |
| 5.7 | web | Labels and flags | As it says |
| 5.8 | core, web | `POST /messages:modify`, for the read state of one message. One PR in each | Marking one email unread leaves the others alone |
| 5.9 | web | Older mail as you scroll, and acting on several at once | A label of 5,000 threads scrolls to its end |

**Trash doesn't empty until goal 10,** and the app says so.

## Goal 6: rely on it

**Done when** you would be content for an address to go to jmail and nowhere else. Every item in
[Before really going live](architecture/SECURITY.md#before-really-going-live) is ticked.

**rdk:** R7 and R9 as kinds by 6.11, as this is the last chance to swap them cheaply. R14 for the alarms.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 6.1 | `ses-mail` | [Change 5](architecture/SES-MAIL-CHANGES.md#5-retry-for-24-hours): retry for 24 hours, dead-letter queue, alarm | Permission removed and put back, the email still arrives |
| 6.2 | `ses-mail` | [Change 6](architecture/SES-MAIL-CHANGES.md#6-stop-hiding-errors): stop hiding errors. **Already being worked on** | As that page says |
| 6.3 | core | Commits write rows for each address and person | Everything from one address can be listed. Mail with 1,000 recipients is still stored |
| 6.4 | core, email | `messages:lookup`, and the canary ID passed through. One PR in each | A canary email is found, with its labels |
| 6.5 | `ses-mail` | [Change 7](architecture/SES-MAIL-CHANGES.md#7-the-canary-checks-jmail): the canary checks jmail | Stopping `receive` sets off the canary's alarm |
| 6.6 🔑 | core, email | The rest of the alarms, a dashboard, and `make redrive`. One PR in each | Each alarm has been made to go off once |
| 6.7 | core, email | Reading a message back and replacing its content, and a command that parses stored email again. One PR in each | A better parser reaches email already stored |
| 6.8 🔑 | core | Point-in-time recovery, deletion protection, and Object Lock for 30 days | A locked file can't be deleted. An upload link still works into the locked bucket |
| 6.9 🔑 | core | `jobs` Lambda, with a stub for the [repair job](architecture/DATA-MODEL.md#backup-restore-and-export), and the copies of ownership changes it needs. It has its own input type, as three kinds of caller will use it | Ownership changes are copied out before the caller is told |
| 6.10 | core | The repair job, in three PRs: ownership, then mail, then thread state | A restore to the middle of a burst of mail passes the parts of the [Restore check](architecture/README.md#checks-to-build-in) that exist by now. The rest come under rule 8 |
| 6.11 🔑 | core | In test, the table and user pool move from raw Terraform to rdk's kinds: add the new, then in a second PR remove the old | No raw module holds data |
| 6.12 | all | Fixes from a security review of the real code and permissions. The [six AWS behaviours](architecture/SECURITY.md#before-really-going-live) are tried, on throwaway resources for any route not built yet | No serious finding is open |

**Then prod moves to its own AWS account.** This is a fresh start and not a move of data, so nothing has to
be copied. The new account is filled by the command from 4.9, and from then on nothing is wiped. Labels and
read marks made while testing are lost.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 6.13 | `ses-mail`, email, core | Published addresses can be read from another account. SSM allows it for its paid tier, shared through AWS RAM (to check) | Test reads them that way |
| 6.14 🔑 | core, email, web | `prod` points at the new account, and its own [domain name](#decisions-for-the-owner) if you want one. Everyone's login is made again | The app opens there, empty |
| 6.15 | `ses-mail` | Its prod sends to, and accepts calls from, the new account. Then refill | The canary passes, and your recent mail is there |

Last, with your approval, the old prod is deleted by hand, as rdk no longer manages it. Its locked files
take 30 days to go.

**Then, one address at a time,** take `forward-to-gmail` off.

## Goal 7: find things

**Done when** you find an old email by describing it, in under 2 seconds.

**rdk:** R15 is wanted, and the stream from R7. The bus, Pipe, rule and vector bucket are raw.
Bedrock calls cost money, so the first one needs your approval.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 7.1 🔑 | core | Stream → Pipe → bus → rule → `index` queue → `enrich` stub | Storing a message counts one event, holding IDs only |
| 7.2 🔑 | core | The vector bucket, and permission for the embedding model. Account setup creates the index, from Go | All ten fields, confirmed as `ENHANCED`. Credentials for another account are refused |
| 7.3 | core | Splitting text into chunks, counted the same way by `ingest` and `enrich` | Matches [SEARCH-DESIGN.md](SEARCH-DESIGN.md) on made-up mail |
| 7.4 | core | `enrich` embeds and stores | A new message is in the index within minutes |
| 7.5 🔑 | core | The daily sweep, in `jobs`: finds messages not indexed, and queues them. It also clears abandoned uploads. A one-off run covers everything, counting each message's chunks first | All mail from before 7.4 is indexed. Embedding cost is recorded for each account, with an alarm |
| 7.6 | core | `POST /search` with text only | The [search spike's](spikes/SEARCH-SPIKE-STATUS.md) made-up questions score as they did |
| 7.7 | web | The search box and results, with matches marked | Works on a phone |
| 7.8 | core | Filters: dates, sender, label, unread, flagged. Broad ones [split into date windows](SEARCH-DESIGN.md) | The reply says how far back it went, and if anything was left out |
| 7.9 | web | Filters, and "search further back" | As it says |
| 7.10 🔑 | core | Reranking in Oregon, with its 1-second limit | With it blocked, search still answers, and says so |

## Goal 8: summaries

**Done when** each conversation in the list has a summary you find useful.

**rdk:** the delay comes with R11. For 8.5, an ordinary apply would switch a paused trigger back on. A raw
module can be told to leave it alone, and a queue kind must do the same.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 8.1 🔑 | core | `summarise` queue with its 2-minute delay, to a stub in `enrich`, with permission for both models | Three quick messages in a thread lead to one job that isn't skipped |
| 8.2 | core | Writes a summary with Nemotron Nano 3 30B | Saving a summary doesn't queue another one |
| 8.3 | core | Too long or cut off: ask again, then Nova Lite | Lengths recorded, as counts only |
| 8.4 | web | Shows it as plain text, marked as written by AI | No links in it, and nothing acts on it |
| 8.5 | core | Spending alarm. Pausing by hand, with a runbook | Still paused after a deploy. Search indexing carries on |
| 8.6 | core | The sweep covers missing summaries | Older conversations have one |

## Goal 9: live and instant

**Done when** archiving on your phone clears it from your laptop within a second or two, and the app opens at
once on a poor connection.

Until now the app reloads the list each minute. That is correct, only slower, which is why this can wait.

**rdk:** the live channel is raw. If 9.4 fetches files itself to keep them, the bucket needs CORS (R12).

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 9.1 | core | The month rows gain their [fingerprints](architecture/DATA-MODEL.md#sync) | After random edits, they equal a recount |
| 9.2 | core | The nightly recount, which also fills in every older month | A deliberately wrong one is put right, with an alarm |
| 9.3 | core | `POST /sync` and `POST /threads:get` | A random client ends equal to the server |
| 9.4 | web | Keeps mail on the device, and syncs | Opens from what it holds, then catches up |
| 9.5 | web | Changes show at once, and roll back if refused | Works offline for a minute, then settles |
| 9.6 🔑 | core | The live channel, and a nudge after each commit | Only thread IDs are sent. Another account can't listen |
| 9.7 | web | Listens, and fetches what changed | The same, with half the nudges dropped |
| 9.8 | core, web | Jump to any position or date. One PR in each | 50,000 threads, any position, no paging |

## Goal 10: delete for good, and export

**Done when** something deleted is really gone everywhere, on time, and you hold a full copy of your mail.

**rdk:** Step Functions is raw. `jobs` needs a permission that no other function has, to delete locked files.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 10.1 | core | Trash and spam get a due date. Everything already there gets one 30 days from now | Trash, restore, trash again: the second date counts |
| 10.2 🔑 | core | `jobs` queue, state machine and the permission, with a purge that only reports what it would delete | A week of reports looks right |
| 10.3 | core | The real purge | [Nothing left](architecture/README.md#checks-to-build-in) but tombstones, with replies arriving throughout |
| 10.4 | web | Shows when something will be deleted | As it says |
| 10.5 | core | `POST /threads:delete`: recent login, hidden at once, erased after 7 days, operator undo | An old login gets `loginTooOld`. An undo on day 6 works |
| 10.6 | web | Delete for good, asking for a login first | As it says |
| 10.7 🔑 | core | `exports` bucket, and `POST /exports` | The export opens in another mail program |
| 10.8 | web | Ask for an export, and download it | As it says |

## Goal 11: send

**Done when** you can hold a whole conversation from jmail.

**rdk:** nothing blocks. `jmail-email` gets its table (R7) and more queues (R11), one of them fed by core's bus.
Bounces and complaints from `ses-mail` are raw.

**First, settle** whether `jmail-email` calls SES itself or asks `ses-mail` to
([left open](architecture/EMAIL.md#sending-03)).

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 11.1 | core | Drafts: create, change, delete | Two devices editing one draft: one is told, and nothing is lost |
| 11.2 | web | Write and save a draft. No send button yet | Closing the app loses nothing |
| 11.3 🔑 | core | The send action, checked against the type's manifest, its event, and a small queue whose delay is the undo time | An undo in time means no event. A send nobody reports on for 15 minutes shows as stuck |
| 11.4 🔑 | email | The table, the queue and a `send` stub that reports "failed: not implemented" | The draft shows as failed, and can be sent again |
| 11.5 | email | Builds the email as a library, plain text | Other mail programs thread the reply properly |
| 11.6 🔑 | email | `send` for real, in test only at first | Killed at any step, nothing is sent twice without someone being asked |
| 11.7 | web | Reply, reply all, forward, new, and undo | From the address the email was sent to |
| 11.8 🔑 | core, web | Attachments, through the `staging` bucket. One PR in each | A 20 MB file from a phone |
| 11.9 | email | HTML, with quoted text | Reads properly in Gmail |
| 11.10 🔑 | `ses-mail`, email | Publishes its bounce and complaint topics, then `outcomes` reports them. One PR in each | A bounce shows on the message |

## Goal 12: other people

**Done when** someone else logs in, sees only their own mail, and you didn't have to touch a database.

**rdk:** nothing new.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 12.1 | core | Invites: an operator command, and `POST /v1/invites:accept` | Claimed twice at once, it has one owner |
| 12.2 | web | The first-login screen | As it says |
| 12.3 | core | Limits on whichever of search, exports and uploads exist. A running total of storage, and a quota | Over the limit gives `rateLimited`. Incoming mail is still accepted |
| 12.4 | core, web | People: list, and everything from one person. One PR in each | As it says |
| 12.5 | core | The runbook for a lost passkey, tried for real | They find their mail as it was, and the old login is refused |
| 12.6 | core, web | Closing an account, erased after 7 days. One PR in each | An undo on day 6 brings it back, with the mail that came meanwhile |
| 12.7 | core | A second kind of login, in test | Works with no code change |

## Decisions for the owner

| | Recommendation | Otherwise |
| --- | --- | --- |
| 1. Account numbers in public repos | Add R1 to rdk first | Drop our rule. AWS doesn't call them secret, but it can't be undone |
| 2. Names | rdk makes `jmail-core-<env>-api`. **Accept that,** and change our `jmail-<env>-core` rule. The environment is still in the middle, and one pattern still matches one environment of one repo | rdk learns a second naming style, or every repo shares the project name `jmail` and its deploy permissions |
| 3. No deploy to test before merging | **Accept it.** Merging deploys test and runs its tests, and prod deploys only if they pass. Small PRs make a bad merge cheap to undo. This changes [the concept's](CONCEPT.md#ways-of-working) "a pull request is deployed to test" | rdk needs a way for one PR at a time to hold test, and to put it back |
| 4. Approving each prod deploy | Not needed: test's results are the gate, and merging is your decision, as the concept says | rdk supports a required reviewer. A sensible extra from goal 6 |
| 5. What the web app is written in | TypeScript, React and Vite, as the most widely known. Not decided anywhere yet | Any. Settle it before 2.5 |
| 6. A domain name of your own | Decide before 6.14. A passkey belongs to the login page's domain, so changing it means everyone adds theirs again | The addresses AWS gives, for good |

If 2 and 3 are agreed, the architecture, the concept and [CLAUDE.md](../../CLAUDE.md) need updating to
match, in a PR of their own before 1.1. That PR also covers three smaller differences: rdk's folders
(`handlers/`, `rdk/`, `terraform/`) replace `cmd/` and `infra/`; `ses-mail`'s change 5 comes in goal 6, not
in the same release as 1 to 4; and 3.14 with 4.9 becomes its eighth change.

## Left out on purpose

- **An OpenAPI document and a separately written client.** The architecture wants both. They are worth most
  once the API stops moving, so they come with goal 9, whose random client is the first half of that work.
- **`ETag` and `Client-Version`.** Each is a small PR, when something is slow or a second client exists.
- **Settings for each type, and `announce-accounts`.** Email needs neither. They come with the second type.
