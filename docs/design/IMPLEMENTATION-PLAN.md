# Implementation plan

How to build [the detailed architecture](architecture/README.md), as goals made of small pull requests.
Written 2026-12-27, against rdk at commit `289aa18`. **Goals 1 and 2 are done.** Goal 3 is built in test, and
its last step, prod, is [put off until near the end](#goal-3-a-real-email-comes-back-from-the-api). Goal 5 is being built.
**[The order from here](#the-order-from-here) follows what the web app needs** (the owner, 2026-12-31).

**There is no UI in it** (the owner, 2026-12-27). [`jmail-web` has the plan](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md) of a
first, simple one that only reads email. It has moved up, and 10.1 and 10.8 with it: they come as soon as 4.1 is done, beside
the rest of goals 4 and 5 (the owner, 2026-12-31). Goals 1 to 9 end at a working API. [Goals 10 to
13](#goals-10-to-13-ready-for-a-client) are what core still needs for the client designed since, in outline. The rest is
under [Later](#later).

**The order follows use, not layers.** The first target is one real thing from end to end: an email someone
sent you, coming back from the API when you ask for your inbox. Everything before that exists only to reach
it.

| Goal | When it's done, you can | Repos |
| --- | --- | --- |
| [1](#goal-1-the-base-works-and-is-fast-enough) | Know that a cold start is quick enough, or change the design | core |
| [2](#goal-2-log-in-and-call-the-api) | Log in, and call the API from your command line | core |
| [3](#goal-3-a-real-email-comes-back-from-the-api) | **Get your own new email back in a list.** Real testing starts | core, email, `ses-mail` |
| [4](#goal-4-read-an-email) | Read it whole: text, safe HTML, attachments, and its conversation | core, email, `ses-mail` |
| [5](#goal-5-deal-with-an-email) | Archive, label, flag and bin it | core |
| [6](#goal-6-find-things) | Search by words and by meaning | core |
| [7](#goal-7-summaries) | Get a summary of each conversation | core |
| [8](#goal-8-never-lose-one) | Know that no email is lost, and that a backup can be restored | core, email, `ses-mail` |
| [9](#goal-9-delete-for-good-and-export) | Have things really deleted, and take a copy out | core |
| [10 to 13](#goals-10-to-13-ready-for-a-client) | Build the client on it, write notes and next steps, send, and be told on your phone. In outline only | core, email, note |

Goals 1 to 4 are in order, but nothing waits for 3.22 (prod), which is put off. After that, 5 and 6 can go in either
order, and so can 7 and 8 once these are done:

- 7 needs PRs 6.1 (events), 6.5 (`jobs` and its daily sweep), and 6.14 and 6.16 (your own rules).
- 8 needs 6.5, and 6.7 (rows for each address, which the canary's lookup reads).
- 9 needs 6.1, 6.5 and all of 8.
- **6.5 is postponed** (the owner, 2027-01-01) until everything else works, so what needs it has to wait for it, or have its part of
  it first.

Goals 1 to 9 are all of [the concept's 0.1](CONCEPT.md#versions), plus the API that 0.2's client will call.

## The order from here

Agreed with the owner on 2026-12-31, so that they can do more in [the web app](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md),
in test. It moves some of goals 6, 10 and 12 ahead of the rest.

| | In the web app, you could then | Needs from core and email | Waits for rdk |
| --- | --- | --- | --- |
| 1 | Mark read and unread | 5.1, done | |
| 2 | Move threads between places, undo that, and see each place | 5.2, done | |
| 3 | See mail older than the newest 50, and how many threads each place has. A reply that comes while you move its thread can't be hidden | 5.4, 5.7 and 10.4 | |
| 4 | Use your own labels and flags, and change many threads at once | 5.5, done | |
| 5 | Have your own rules label and move new mail. Through the API at first, and not in the app | [6.14, 6.15, 6.23 and 6.18](#your-own-rules-first) | |
| 6 | Put a thread off until a date, have a rule mark it seen as it moves, and search | [The rest of goal 6](#goal-6-find-things): 6.12, 6.25 to 6.27 and 6.2 to 6.4 (done), 6.6, 6.8, 6.24 and the others, with 6.5 and 6.29 last | |
| 7 | Read a summary of each conversation | [Goal 7](#goal-7-summaries) | |
| 8 | Write and change a note of your own, in any thread | 11.8, 11.1 with 11.7, 11.2, and note 11.4 | |
| 9 | Write drafts, reply and send | [Goal 12](#goal-12-sending), from 12.1 to 12.5 | [R34](RDK-REQUIREMENTS.md#goal-12-sending), for 12.10 only |

- **"Goal 6 is our priority now, then 7, ... and finally back to Web"** (the owner, 2027-01-01, 14:01). So 6 and 7 are
  those goals, and the steps of the web app follow. This supersedes the order from earlier that day, when [rules in the app,
  days and notes](#rules-in-the-app-days-and-notes) came before search. Notes and next steps are in goal 11 again.
- **5 was settled on 2026-12-31.** Before that, sending came before labels and search, and your own rules had no place here.
- **A note comes before sending** (the owner, 2027-01-02). Both create a message in the same way, and a note needs no delivery
  and nothing new from rdk. Where the two come among the web app's other steps is still to be said.
- **[Live updates](#goal-10-a-client-can-be-built) (10.3) go on beside these.**

### Your own rules first

Agreed with the owner on 2026-12-31. **"Having the rule system, running and editable via API, is far more urgent than a UI
editor for the rules."** None of this waits for rdk. In this order:

| | Step | What | Waits for |
| --- | --- | --- | --- |
| 1 | 6.14, part 1 | **Done.** More for a rule to use, while rules still run from core's file: the rest of the [comparisons](architecture/RULES.md#conditions); in `message`, `subject`, `to`, `toCount`, `domains`, `claimedFrom` and `claimedDomains`; in `thread`, `labels` and `hasUnread` (from 6.19); `labelThread` and `unlabelThread`, with a label you took off staying off | |
| 2 | 6.14, part 2 | **Done.** Each account runs its own copy of the starting rules, which also says which one each is a copy of, and its `rev`. `GET /rules` | |
| 3 | 6.14, part 3, with 6.15 | **Done.** Adding, changing, ordering, turning off and deleting any rule, a starting rule included, with the checks when saving. Rules may move threads from the start | Parts 1 and 2 |
| 4 | 6.23 | **Done.** Seeing which starting rules are new or changed, and taking them. It was to be last, but steps after this one add starting rules, and an account with its own copies would never get them | Part 3 |
| 5 | 6.18 | **Done.** Rules that join a thread you picked, and `thread.id` to compare with one | Part 3 |

**Different people can build these at once,** if each keeps to its own part of the code:

- **Part 1 has what rules can use:** the engine, `internal/kernel/rules/rules.go`, which gains only the comparisons; the modules and
  actions in `internal/kernel/intake`; and in `internal/kernel/modify`, remembering a label taken off by hand. It changes no call.
- **Part 2 has where rules are kept:** the rows, the calls and `api/openapi.yaml`. In `intake` it changes only where the list of
  rules comes from.
- **Part 3 needs both,** as the checks when saving have to know every module, action and comparison there is.
- **6.23 and 6.18 can go side by side.** 6.23 is about rules that are kept, and 6.18 about the action `joinThread`.

- **There are to be no built-in rules, but for those [after everything](architecture/RULES.md#after-everything)** (the owner,
  2026-12-31). All the others are only what an account starts with.
- **Rules are kept by trigger from the start,** and only `message.arrives` runs at first. `thread.moved` moves here from 9.1,
  and comes with 6.26, so that a rule can mark a thread read as it moves (the owner, 2027-01-01). Its starting rule "Keep for 30
  days" sets a timer, so that comes later. "Archived is read" comes with it.
- **The [preview](architecture/RULES.md#making-one) waits for the UI editor,** as 6.24. Until then, you try a rule by sending
  an email to test.
- **After search:** contacts (6.21, done in test), tags (6.22), timers set by a rule (6.20, now built), a rule that looks for words in the text of an email,
  and the rest of 6.12 to 6.22. Timers set by hand (6.12) were to be here too, and [came before
  it](#rules-in-the-app-days-and-notes) (the owner, 2027-01-01).

### Rules in the app, days and notes

Agreed with the owner on 2027-01-01, and **changed by them the same day,** as [the order](#the-order-from-here) says. They
were to come before the rest of search. Now 6.25, 6.26 and 6.24 are only steps of goal 6, beside search, and **11.1 to 11.3,
with 11.7, wait for goal 11**. Nothing in search waits for any of these. None needs a change to rdk: the schedule (R23) that
6.25 needs is in v0.5.18, which core has. Each still waits for what the table says, and those that change the same generated
files go one at a time:

| | Step | What | Waits for |
| --- | --- | --- | --- |
| 1 | 6.12 | Putting a thread off until a date, by hand. **Done in test (2027-01-01)** | 6.1 |
| 2 | 6.25 🔑 | Bringing it back that day, by a starting rule. It brings the `jobs` Lambda and its first schedule, which were to come with 6.5. **Done in test (2027-01-01)** | 6.12 |
| 3 | 6.26 | Rules for a thread that has moved, which can mark it read, so that archiving can do that too. **Done in test (2027-01-01)** | 6.25 |
| 4 | 11.1, with 11.7 | Writing a note, and the rules that give it its thread. **Done in test (2027-01-02)** | 6.1 |
| 5 | 11.2 | Changing one. Deleting and restoring one are **superseded** (the owner, 2027-01-02) | 11.1 |
| 6 | 11.3 | Next steps, which stay open until they are done | 11.1 |
| 7 | 6.24 | The preview of a rule | |
| Any time | 6.27 | **Done in test (2027-01-01).** Telling the app what a rule can be made of, so that its editor for rules (Web 12) can offer that. Web 12 waits for it | |

- **11.4 is in `jmail-note`.** Notes come first, and next steps once 11.3 is done.
- **The web app's steps** are in [its own
  plan](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md#step-6-rules-a-day-batches-shortcuts-and-notes).
  Two of them, Web 10 and Web 14, wait for nothing.
- **An account that has its rules [gets no new starting rule by itself](architecture/RULES.md#when-starting-rules-change).** Steps
  2 and 4 add some, so the web app offers them before it has days and notes.
- **The details of each are settled when it starts.** That the rules of 11.7 run in the call that saves the
  note, and not in the background, was settled so.
- **Left for later:** timers set by a rule (6.20, now built), rules that add or finish a next step (11.5 and 11.6), and
  [what you left in Sweep](architecture/CLIENT-NEEDS.md#left-for-later) on every device (10.5).

## Rules for every pull request

1. **One step, and `main` always works.** Aim for under 300 lines written by hand. That is a guideline and
   not a limit, and tests and generated files don't count. If "and" is needed to describe it, split it.
2. **Wire it first, fill it later.** New infrastructure arrives with a stub, and the code follows. What a stub
   does depends on who is waiting:

   | Waiting | The stub | Because |
   | --- | --- | --- |
   | A person or a caller | Has no route. A call is added once it is written, and until then AWS answers 404 | They find out at once |
   | A queue holding mail | Fails, so the message stays in the queue | Nothing is lost. The queue isn't connected to real mail yet |
   | A queue of work that can be redone | Counts it and accepts it | Failing would fill the dead-letter queue and set off alarms. The daily sweep redoes the work |

3. **Tests first**, as [CLAUDE.md](../../CLAUDE.md) says.
4. **Core before types.** Something a type needs is deployed before the PR that uses it.
5. **The API is written down as it grows.** A PR that adds or changes a call updates the OpenAPI document, and
   the tests check real replies against it, with
   [internal/apitest](../../internal/apitest/apitest.go). CI fails if no test checks a call's reply. The UI will be
   designed from that document.
6. **Changes to stored data are additive.** Until people rely on jmail, an environment may be wiped instead
   (below).
7. **A PR marked 🔑 needs you.** It uses a new kind or a new permission, so an administrator must run rdk's
   `bootstrap.sh` in each environment **before it merges**, or the deploy fails. These are kept apart from
   code PRs, so there are few of them.
8. **After goal 8, a PR that stores something new also teaches the [repair
   job](architecture/DATA-MODEL.md#backup-restore-and-export) about it,** and tests a restore. Otherwise a
   restore would lose it, or bring back what was deleted.

"Done" always means deployed to `test` and checked there, as well as what the table says.

**Nobody relies on jmail in this plan, so everything stored can be thrown away.** Without a UI, Gmail stays
your real mailbox and every address keeps going there too. That is what lets goal 3 store something simple and
goal 4 improve it. An empty jmail can be filled again from `ses-mail` (PRs 3.13 and 4.6).

**Agents use the command line on test only.** On prod it shows real mail, so only you run it there.

## How rdk is used

rdk makes the Terraform, permissions and pipeline for `jmail-core` and `jmail-email`. `ses-mail` keeps its own
Terraform.

**We don't use `kind: terraform`** (the owner, 2026-12-27). It is rdk's escape hatch, and
`hooks/check` refuses it. Instead, **rdk is extended just ahead of the work:** each goal below starts with
what it needs from rdk, what that must do for jmail, and the PR that can't start without it. Build a goal's
rdk work while the goal before it is under way. If something isn't ready, do another PR meanwhile, and don't
work round it.

**[RDK-REQUIREMENTS.md](RDK-REQUIREMENTS.md) has the full requirements** for each, in order. The tables below
are a summary.

The needs come from what jmail does, checked against rdk's code. They aren't taken from rdk's own list of what
jmail would need. Today rdk has only `lambda` and `s3-bucket` that we can use.

| Goal | New kinds | Added to what exists |
| --- | --- | --- |
| 1 | HTTP API, DynamoDB table | Standard code checks, narrower deploy roles. `lambda`: settings, limited credentials. Tests after a deploy |
| 2 | User pool, published address | HTTP API: login tokens |
| 3 | Queue, alarm | `s3-bucket`: versions, lifecycle. Calling another repo's API. Values that differ by environment |
| 4, 5 | – | – |
| 6 | Event bus, table-to-bus link, event rule, vector bucket, schedule | Table: stream. `lambda`: AI models |
| 7 | – | Queue: delay, pausing |
| 8 | Dashboard | Table: backups, protection, using a restored copy. `s3-bucket`: Object Lock |
| 9 | State machine | – |

**Three rules for every kind:**

- **Each comes with narrow grants,** such as "read" or "send", for the functions that use it. The tables below
  name the ones jmail needs. The environment's permissions boundary has to allow the same.
- **A later feature is switched on in place.** Adding a stream, backups or Object Lock must never replace a
  table, bucket or user pool that holds data.
- **Its permissions have to fit.** AWS limits the size of a policy, and each kind adds to the deploy roles and
  the boundary. Watch the size with each kind, and split the policy before it fills.

**A static site kind** will be needed for the UI, and not before. **Deploying a PR to test before it merges**
isn't needed ([decision 2](#decisions-for-the-owner)).

## Goal 1: the base works, and is fast enough

**Done when** the slowest of five requests at once, all cold, starts in under 3 seconds, measured in Sydney. It was
1 second until [the owner changed it](COLD-START.md) (2026-12-30).
Nothing here is useful by itself, so it is as short as it can be. It comes first because failing it changes
the design.

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R1 | **Standard code checks** | Before anything deploys, and on every pull request: formatting, lint, unit tests, known vulnerabilities and committed secrets. It covers every Go module in the repo, as `contract` and `typekit` are their own, and Markdown. The same checks run on a laptop with one command. Today rdk checks only that its generated files are up to date | 1.1 |
| R2 | Deploy roles that can't read data | Below | 1.1 |
| R3 | A tagged release | **Done:** v0.1.0 | – |
| R4 | Kind: **HTTP API** | Sends a method and path to a function. IAM login for each route. Throttling. Grants "call" for named routes only. Gives out its URL | 1.4 |
| R5 | Tests after a deploy | The `post-apply` hook may call the project's own IAM routes, and is told their address | 1.4 |
| R6 | Kind: **DynamoDB table** | Two string keys, an expiry attribute, pay per request. Grants "read" and "read and write". **Neither allows a scan** | 1.5 |
| R7 | `lambda`: settings | Plain values as environment variables | 1.6 |
| R8 | `lambda`: limited credentials | The function may ask STS for credentials narrower than its own (`GetScopedCredentials`) | 1.6 |

**R2 is the most serious.** Both of rdk's deploy roles have AWS's `ReadOnlyAccess`, for the whole account, and
any pull request from a branch in the repo can use the plan role. In the shared account that reaches
`ses-mail`'s stored email **from the first bootstrap,** before jmail holds anything. `ses-mail` also keeps its
Gmail login tokens in SSM. They are encrypted, but the default key lets anyone who may read them decrypt them.
The fix is small: refuse the actions that read contents (objects other than its own state, table rows and
streams, vectors, log contents, SSM parameters, secrets), as rdk already refuses `sqs:ReceiveMessage`.
Published addresses stay allowed.

**Account numbers will be visible** (the owner, 2026-12-27). rdk already does the best it can. They can't be
kept out of a public repo that deploys to AWS, as logs and addresses contain them too. So nothing may depend
on them being secret. Email addresses, SSO names, credentials and anything from mail are still never
committed.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 1.1 🔑 | core | The rdk project with a `test` environment and nothing in it, with rdk's code checks | An empty apply succeeds from `main`. A bad example of each kind of mistake fails. **The plan role is refused** an email and a parameter in `ses-mail` |
| 1.2 | core | A check of our own: fails if a definition uses `kind: terraform`. That also stops one repo naming another's storage, as no other kind can | A definition that uses it fails |
| 1.3 | core | `api` Lambda answering 501 to everything | Invoking it returns the error shape in [PROTOCOL.md](architecture/PROTOCOL.md#errors) |
| 1.4 🔑 | core | HTTP API sending `/v1/*` to `api`, IAM only for now, throttled. The first test run after each deploy, allowed to call it | A signed call gets the 501. An unsigned one is refused. (The route for all of `/v1/*` has since been removed) |
| 1.5 🔑 | core | The table, with `PK`, `SK` and an expiry attribute. `api` may read and write, but not scan | `api` starts with the table's name. Nothing uses it yet |
| 1.6 🔑 | core | `GET /v1/startup` does its real work on made-up rows: membership with its own role, then one account's rows with credentials limited to that account | Rows return. **The limited credentials are refused** on another account's rows and on a scan. This test stays for good |
| 1.7 | core | `make cold-start`: five calls at once to new instances, with tracing on, as rdk sets it up and as it will really run. Results written down | Numbers recorded. **[Done](COLD-START.md) (2026-12-30)** |

**1.1 is proved** (2026-12-30), in a pull request made to fail and never merged,
[#53](https://github.com/jarrod-lowe/jmail-core/pull/53):

- **A bad example of each kind was stopped,** each for its own reason: wrong formatting, a lint mistake, a failing
  test, a dependency with a known vulnerability, a made-up secret and bad Markdown
  ([run](https://github.com/jarrod-lowe/jmail-core/actions/runs/52621018704)).
- **The plan role was refused a real email and a real parameter** of `ses-mail`. AWS said each time that it was an
  explicit deny, and for the email that it was in the role's own policy
  ([run](https://github.com/jarrod-lowe/jmail-core/actions/runs/52622464034/job/162840651342)). The email was a test
  one, in `ses-mail`'s test bucket. The parameter was refused with and without decryption. Only core's plan role was
  tried for real. For the other repos' plan roles and all the deploy roles, AWS's policy simulator says the same.
- **To test this again, ask for a file that exists.** For one that doesn't, S3 says only that listing the bucket was
  denied, whether or not the role may read files.

**Decided 2026-12-30: carry on,** with [a new target](COLD-START.md). The choice was, on a pass, to carry on, and on a
fail, SnapStart, or [the A+B
hybrid](ARCHITECTURE-CANDIDATES.md#two-hybrids-are-worth-keeping-in-view), before anything else is built.

## Goal 2: log in and call the API

**Done when** you log in with a passkey, run one command, and get back your name and an empty inbox. **That works
(2026-12-30)**, in test. **2.8 works too, so goal 2 is finished (2026-12-31).**

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R9 | Kind: **user pool** | Managed login with its own address, an app client with its return addresses, our own scope, and [every setting in SECURITY.md](architecture/SECURITY.md#sessions). Three of them aren't in Terraform yet. Grants "manage users" | 2.1 |
| R11 | HTTP API: login tokens | A route accepts tokens from a user pool, with a scope | 2.3 |
| R12 | Kind: **published address** | Puts one of our addresses in SSM for other repos, and reads one that another repo put there. **Still deploys when it isn't there yet** | 2.7 |

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 2.1 🔑 | core | User pool, managed login and app client, with [every setting in SECURITY.md](architecture/SECURITY.md#sessions). The app client is for the command line, so it returns to `localhost` | Someone made by hand can add a passkey and log in. **Done (2026-12-30)** |
| 2.2 🔑 | core | [A way for the tests to log in](RDK-REQUIREMENTS.md#the-test-login) with no person there | The tests after a deploy get a token with our scope. It reaches nothing in prod, as rdk makes no test login there. **Done (2026-12-30)** |
| 2.3 | core | `/v1/*` needs a login token with jmail's own scope. The tests after each deploy, `make cold-start`, and how `make sample` reads the list, now log in this way. It adds a second test login, with a scope that no call uses, and real calls replace 2.2's check of the token | No token, an ID token and a token without the scope are each refused. **Done (2026-12-30)** |
| 2.4 | core | Rows for users, logins and memberships. The operator command that creates a user and links an issuer and `sub`. `startup` reads them | Startup names the user and account. A valid login with no rows gets `forbidden`. A test login shows this in test, as prod has none. **Done (2026-12-30)** |
| 2.5 | core | The `jmail` command: `jmail login` opens Cognito's page in a browser, using a maintained OAuth library. `jmail call GET '/threads?list=inbox'` calls anything and prints the reply | You drive the API as yourself. No token is printed or left readable by others. **Done (2026-12-30):** the owner used `jmail login`, `jmail logout` and `jmail call` in test with a real account |
| 2.6 | core | The OpenAPI document, starting with `startup` and the errors. Tests check replies against it | A reply that doesn't match fails CI. **Done (2026-12-30)** |
| 2.7 🔑 | core | Publishes its API and login addresses | Another repo can read them, and nothing private is in them. **Done (2026-12-30):** `jmail-email` reads the API's address |
| 2.8 | core | The operator command that [replaces a lost login](architecture/SECURITY.md#getting-back-in-after-losing-a-passkey): `make replace-login` makes a new login for a user that there is, and removes the old ones. `DIRLOG` learns to record a removed row. **Before 3.22,** so that nobody can be locked out of prod | Somebody with a new login finds their mail as it was. The old login gets `forbidden`. **Done (2026-12-31):** the owner replaced their own login in test and found the same user and account. The old login had ended |

**2.1 is proved** (2026-12-30). Every setting in [SECURITY.md](architecture/SECURITY.md#sessions) was read back from AWS
and matches. The owner was added by hand, saved a passkey and logged in again with it. Three things for later steps:

- **The command has to listen on `localhost:8765`,** as Cognito compares whole addresses. 2.5 kept that port. It is in
  [people.yaml](../../rdk/people.yaml) and in [`cmd/jmail`](../../cmd/jmail/cognito.go), which have to agree.
- **A login lasts 30 days,** which is rdk's default.
- **The login address is Cognito's own.** Moving to a domain name of our own means that everyone adds their passkeys again.

**2.3 is proved** (2026-12-30). The tests after a deploy show that no token gets a 401, and one without the scope a 403,
both from AWS. No test login gives an ID token, so the owner tried their own by hand: AWS refused it, and let their access
token through. `make sample` and `make cold-start` have run with the test login.

**2.4 is proved** (2026-12-30). The tests after the deploy show both halves, and startup gave the owner their own name and
account. These were agreed with the owner:

- **`make create-user ENV=test NAME=… EMAIL=…` finds the login by its email address,** and neither stores nor shows that.
  They have to be in the user pool already. It makes the user and an account of their own in one transaction, and gives the
  account's ID, which `make claim-address` needs. Doing it again changes nothing.
- **An account has a name of its own,** to tell a person's accounts apart. It starts as the user's name, or `ACCOUNT_NAME`.
- **It starts with a language only,** English unless `LANGUAGE` says otherwise. The step that first uses the time zone, or
  when a day starts, adds it, also to the accounts that there are by then.
- **Replacing a login became a step of its own,** 2.8, as it is the first thing that removes a directory row.
- **A third test login, `stranger`, has no rows,** and shows the `forbidden`. It adds one token to each deployment.

One general `jmail call` is enough for the whole plan, so no later goal needs work on the command.

The tests after a deploy run in rdk's `post-apply` hook, which is what makes a failure in test hold back prod.
That hook has no secrets from GitHub. The login pages themselves are Cognito's, and are checked by hand.

## Goal 3: a real email comes back from the API

**Done when** an email sent to your address is in the reply to `jmail call GET '/threads?list=inbox'` within 30
seconds, and in Gmail as before. It has the sender, subject, preview and time. **This is where real testing starts.**

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R13 | `s3-bucket`: versions and lifecycle | Keeps old versions, and moves or removes files by age and prefix | 3.4 |
| R14 | Kind: **queue** | A dead-letter queue, kept 14 days. Triggers a function: how many at once, how many functions at most, and failures reported one by one. Grants "send". A rule in a repo that doesn't use rdk may send to it | 3.11 |
| R15 | Kind: **alarm** | On a queue's depth or age, a function's errors, or a pattern in a log. Tells a topic, to which you add your address by hand, so it is never committed | 3.11 |
| R16 | Calling another repo's API | A function, or the `post-apply` hook, may call named methods and paths on **the exact API** whose address was published. A test function must not reach prod's. It covers `ses-mail`'s endpoint too, which rdk didn't make. **Done (2026-12-30)** in rdk v0.5.13. Prod's refusal can only be tried in 3.22 | 3.17 |
| R33 | `lambda`: limits by the account in the path | For calls that AWS roles sign, credentials limited by a variable in the path. Also a limit with no value, for calls that have no account. **Done (2026-12-30)** | 3.17 |
| R10 | Values that differ by environment | Deletion protection and lock times differ between prod and test. The resources are the same, as rdk's rules ask | 3.22 |

`sample` is the made-up message type that core tests with. (It was called `note` until 2026-12-27, when notes
became a real type planned for later.) It gives the API something to return in 3.8, before
any of the email work. The email and `ses-mail` PRs can go on beside core's.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 3.1 | core | `contract`, a Go module of its own: the envelope and `content.json` as types and JSON Schemas. Tagged, as other repos can only use a tagged version | Good and bad samples pass and fail as they should. CI fails if the types and schemas differ, and tests this module too |
| 3.2 | core | `ingest` Lambda on `/sys/v1/types/<type>/*`, IAM only, answering 501. CI fails if core names a type | A role allowed one type is refused another. (The route for all of a type's calls has since been removed) |
| 3.3 | core | Address rows, the operator command to claim an address, and `addresses:resolve` | The first candidate that is claimed wins. **Done (2026-12-30)** |
| 3.4 | core | The `files` bucket, versioned, and `messages:prepare` returning upload links | A file with the wrong checksum is refused. **Done (2026-12-30)** |
| 3.5 | core | The [commit helper](architecture/DATA-MODEL.md#commits): one transaction, a condition on everything read, retries | A random test with commits racing each other ends correct |
| 3.6 | core | `messages:commit`: stores the envelope, then the message, a thread of its own and the log row | The same delivery sent twice, or killed at any step, leaves one message. **Done (2026-12-30)** |
| 3.7 | core | Commits also write the list rows (`inbox`, `all`, `unread`) and each month's totals. `startup` and `GET /threads` read them | Newest first, one page, with the right unread count. **Done (2026-12-30)** |
| 3.8 | core | `typekit`, also a tagged module: the signed client. `make sample` sends a sample message through it | **It comes back from `GET /threads`**. **Done (2026-12-30)** |
| 3.9 | core | [Registration](architecture/TYPE-CONTRACT.md#1-registration): core takes a type's manifest, and `typekit` sends it. `startup` lists the types, and `GET /v1/words` gives their [words and core's](architecture/PROTOCOL.md#languages) | A bad manifest is refused, and the last good one stays. So is an incomplete `en`, or a changed `audience`. `contract` finds the first two in CI. **Done (2026-12-30)** |
| 3.10 🔑 | email | New repo: an rdk project with nothing in it, with the same checks as core | An empty apply succeeds |
| 3.11 🔑 | email | The queue `received`, its dead-letter queue and alarm, and a `receive` that always fails. Publishes the queue's address. **Done (2026-12-30),** alarm included. It doesn't publish `receive`'s role: `ses-mail` [works out the name](architecture/SES-MAIL-CHANGES.md#3-an-endpoint-for-the-raw-email) | A hand-made event ends in the dead-letter queue (**it does**), and the alarm reaches you (**it does**, through Pushover) |
| 3.12 | `ses-mail` | [Changes 3 and 4](architecture/SES-MAIL-CHANGES.md): the raw-email endpoint and its published address. Off unless an environment names its jmail, as it does for JMAP today. **Done (2026-12-30)** in test. Prod's comes with 3.22 | A link opens that one email. Any role but `receive` is refused (**both are so**, and `receive` itself fetches with it since 3.18). **`ses-mail` prod still deploys, with it off** (its plan shows no changes) |
| 3.13 | `ses-mail` | [Change 8](architecture/SES-MAIL-CHANGES.md#8-send-stored-events-again), first half: keeps the fields of the jmail event for each email, for 90 days | Kept for every email the router handles from then on |
| 3.14 | `ses-mail` | [Change 1](architecture/SES-MAIL-CHANGES.md#1-a-deliver-to-jmail-action): the `deliver-to-jmail` action, used by no rule yet. **Done (2026-12-30)**, with a rule for one test address | A rule with both actions triggers both (**it does**, in test) |
| 3.15 | `ses-mail` | [Change 2](architecture/SES-MAIL-CHANGES.md#2-a-rule-to-jmails-queue): the rule to the queue, with the same switch. **Done (2026-12-30)** in test. Prod's rule comes with 3.22 | Exactly the agreed fields reach the queue (**they do**) |
| 3.16 | email | The parser for headers, as a library, with its [limits](architecture/EMAIL.md#limits-on-hostile-email) | Handles the old repo's samples and a fuzz test. Past a limit it still returns the headers |
| 3.17 🔑 | email | `receive` finds the accounts. An address nobody owns goes to `unrouted`. The rest still fails. **Done in test (2026-12-30)** | **Test's role is refused by prod's API.** There is no prod yet, so AWS's policy simulator checked it (below), and **3.22 has to try it for real** |
| 3.18 | email | `receive` registers the type when it starts, fetches the email, and stores the raw file and headers. **Done in test (2026-12-30),** with the libraries of 3.19, 3.20, 4.2, 4.3 and 4.7 (below) | **An email to a test address comes back from the API** (**it does**). One that can't be parsed is stored too (**it is**) |
| 3.19 | email | Body text and the preview, with charsets and the rest of the [limits](architecture/EMAIL.md#limits-on-hostile-email). As a library first. **Done in test (2026-12-30),** as `receive` uses it since 3.18 | The library handles the old repo's samples and a fuzz test, and the list shows a preview (**it does**) |
| 3.20 | email | Spam and `senderVerified`, from SES's verdicts. As a library first. **Done in test (2026-12-30),** as `receive` uses it since 3.18 for `senderVerified` and `suspect`. Its `scan` waits for 6.13 | The library does as [EMAIL.md](architecture/EMAIL.md#what-email-supplies) says |
| 3.21 | core | `make reset`, with a dry run. Refuses prod. **Done (2026-12-30)** | Test is empty and still works (**both are so:** only the rows it keeps were left, unchanged, and then `make sample` worked) |
| 3.22 🔑 | core, email | A `prod` environment. One PR in each, in that order. **[Put off until near the end](#goal-3-a-real-email-comes-back-from-the-api)** (the owner, 2026-12-31) | A merge deploys test, runs its tests, then deploys prod. Test's `receive` is refused by prod's API |

**3.2 is built with 3.3** (2026-12-30). The tests after the deployment showed that the first claimed candidate wins, in
either order, and that unsigned calls are refused. Since then:

- **A role allowed one type is refused another,** as a test after each of `jmail-email`'s deployments checks. The type's own
  repo sets that limit on its role, with R16, and AWS holds the role to it. Core doesn't check it as well (the owner,
  2026-12-30). `{type}` is a path variable of its own in every call, which R16 needs.
- **`make claim-address` works in AWS.** It has claimed `ses-mail`'s test address for a made-up account, which 3.18 can use.
- **An account has to be there first.** 2.4's `make create-user` makes real ones. `make claim-address` refuses an account
  that isn't there. It can't move an address or take one away yet.

**3.17 was tried in test** (2026-12-30), with a made-up event for an address that nobody owned:

- It went to `unrouted`, was looked up five times, and was set aside with an alarm. Once the address was claimed, trying it
  again by hand found the account. It then failed, as storing comes in 3.18, and was deleted.
- **AWS's policy simulator says that `receive`'s real role may make one call,** the lookup, on test's API and as `email`.
  Another API, another type and the other calls are refused. Prod's API will be such another one.

**3.18 is in two PRs** of `jmail-email`: the raw file and headers, then the text, HTML and files. The owner agreed on
2026-12-30 that:

- It uses the libraries that were waiting for it, and leaves the rest of the envelope to its own steps: thread keys to 4.5,
  `senderKind`, `about` and `automatic` to 5.8, and the type's own variables to 6.13. Email stored before those has none
  of them. Wiping jmail and sending it all again (4.6) adds them, for as long as `ses-mail` keeps the raw email.
- **`receive` has 512 MB and 2 minutes.** An ordinary email of 40 MB, the most that SES takes, needed 136 to 204 MB, and
  the worst hostile one 355 MB. AWS's tracing layer comes on top. That was
  measured on a computer and not in Lambda.

**Tried in test** (2026-12-30), with made-up emails sent through SES:

- An ordinary one came back from `GET /threads` with its subject, preview and sender. It was stored with its text, safe
  HTML, a picture that the HTML shows and an attachment. Each file had the right name, type and hash, and a remote picture
  was disarmed.
- One nested more deeply than the parser goes, with a subject that couldn't be decoded, was stored too, marked `lossy` and
  `truncated`, with its raw file whole.
- **SES won't send an email that is badly broken,** so only unit tests cover those.
- `receive` used 108 MB at most. The largest emails haven't been tried there.
- An email sent again hasn't been tried yet in AWS. 4.6 does that.

**3.4 left one thing, which is done:** `ingest` had credentials for every account until rdk's R33. Now each of its calls
has them [for one account only](architecture/README.md#isolation-and-trust) (2026-12-30), and a test after each deploy
checks that AWS holds it to that.

**3.13 is worth doing first of all.** Only email from that day on can be sent to jmail again later.
`ses-mail`'s stored files don't record SES's verdicts, or the full list of recipients.

**Prod waits until near the end, probably until sending works too** (the owner, 2026-12-31), so that far more of the app is
used in test first. The other goals go on without it. Before, it was to wait only until email could be read in a UI.

After 3.22, one step at a time: turn jmail on in `ses-mail` prod, run `jmail-email`'s deploy again so that it finds
`ses-mail`'s address, claim your address in jmail, and give its routing rule **both** `forward-to-gmail` and
`deliver-to-jmail`.

**Before that last step,** check that:

- R2 is live in the account, and an alarm reaches you.
- No subject, address or body is in any of jmail's logs or metrics.
- The queue `received`, its dead-letter queue and `unrouted` hold [the agreed
  fields](architecture/SES-MAIL-CHANGES.md#2-a-rule-to-jmails-queue) and nothing else. Those include the
  recipient addresses, which `receive` needs to find the account.

## Goal 4: read an email

**Done when** everything in an ordinary day's email can be had from the API, in a form a UI could show safely.

**Needed from rdk:** nothing new.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 4.1 | core | `GET /threads/{id}` with bodies, one body by itself, and `POST /files:link`. **Done in test (2026-12-31).** A thread gives its newest 50 messages | A thread and its text return in one call (**they do**) |
| 4.2 | email | [Safe HTML](architecture/EMAIL.md#parsing): allowlist, remote images disarmed. **Done in test (2026-12-30),** and stored since 3.18 | A set of attack emails comes out harmless |
| 4.3 | email | Stores [attachments and inline pictures](architecture/EMAIL.md#parsing) as files. **Done in test (2026-12-30),** and uploaded since 3.18 | Each has the right name, type and checksum |
| 4.4 | core | [Joins messages into threads](architecture/TYPE-CONTRACT.md#how-core-finds-the-thread) by the keys they carry. **Done in test (2026-12-31)** | One thread, whichever arrives first. `suspect` mail joins nothing |
| 4.5 | email | Supplies [the thread keys](architecture/EMAIL.md#what-email-supplies). **Done in test (2026-12-31)** | A real conversation comes back in order, as one thread (**it does**: an email and a reply from a real mail app, and a made-up conversation of four, one of them joined by its subject) |
| 4.6 | `ses-mail` | Change 8, second half: a command that sends the last N days of the events kept by 3.13 to jmail again. Only for email whose rule has `deliver-to-jmail` now. **Done (2026-12-30)** in test | Run twice, it leaves one copy of each (**it does**, on a core that 3.21 had just emptied). Nothing dropped as spam or a virus is sent (shown by its unit tests, as test held no such email) |
| 4.7 | email | The rest of the [text for search and summaries](architecture/EMAIL.md#parsing): a version without quotes and signatures, and leaving out text hidden by a style sheet, its size or its colour, with a library that brings style sheets inline. **Done in test (2026-12-30),** and stored since 3.18. Before 6.4 and 7.3, which read it | The summary spike's made-up hidden text is gone, and a reply gives only what its sender wrote |
| 4.8 | email | [Style sheets](architecture/EMAIL.md#parsing) in the safe HTML, filtered like the styles on an element, for the phone layout and dark mode. Before `jmail-web` shows real email on a phone. **Done in test (2026-12-31).** What was stored before it has no style sheets until test is refilled, once for this and 4.5 | The attack emails, with style sheets added, are still harmless. A newsletter fits a phone (**it does**, and so does each of 369 public templates that fits as written) |

4.6 refills jmail after a wipe, with everything since 3.13. It isn't the [import
feature](architecture/DATA-MODEL.md#import-a-later-version), which stays out.

## Goal 5: deal with an email

**Done when** a day's email can be sorted entirely through the API.

**Needed from rdk:** nothing new.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 5.1 | core | `POST /threads:modify` for read and unread, with `Idempotency-Key`. **Done in test (2026-12-31).** Up to 10 threads in a call. Marking read has [`arrived`](architecture/ORGANISING.md#moving-a-thread-that-has-just-changed) already | Sent twice, it changes things once. The reply gives the new state |
| 5.2 | core | [Labels](architecture/ORGANISING.md#labels) as data: the built-in ones, the `place` set, and an entry on the thread for each. Moving by hand. Moving a thread out of spam [registers its messages' keys](architecture/TYPE-CONTRACT.md#how-core-finds-the-thread). Startup gives the places, with their words, and `GET /threads` takes any of them. **Done in test (2026-12-31)** | Each move can be reversed. After random moves at once, every thread is in exactly one place |
| 5.3 | core | The [rule handler](architecture/RULES.md), small, with [the built-in modules](architecture/MODULES.md#built-in-modules) `message`, `findThread` and `thread`, and [after everything](architecture/RULES.md#after-everything). With only the [starting rules](architecture/RULES.md#the-starting-rules) for a message that arrives, run from core's own file, less "Blocked senders", "Doubtful mail", "Spam check", and those that summarise and notify. "Suspect mail", "Replies to you" and "Join" take over deciding which thread, and 4.4's code becomes `findThread`. "Answers" and "Back again" replace [5.2's stopgap](architecture/DATA-MODEL.md#trash-spam-and-new-mail). A message that starts a thread in spam registers no keys, `suspect` or not. **Done in test (2026-12-31)** | Each rule has a test. The engine's code names no ordinary place |
| 5.4 | core | [What a client knew of](architecture/ORGANISING.md#moving-a-thread-that-has-just-changed), by the numbers of messages and not by a time, so that a move runs the rules for what came meanwhile. A thread is unread [whenever something comes in](architecture/DATA-MODEL.md#read-state). [What may join a thread in spam](architecture/DATA-MODEL.md#trash-spam-and-new-mail), by the starting rule "More spam". **Done in test (2026-12-31)** | Real mail can't be hidden by a thread marked as spam, or by a move that crosses a reply |
| 5.5 | core | Your own labels: create, rename, delete, put on, take off. `flagged`. Raises the most threads in a call [from 10 to 100](architecture/DATA-MODEL.md#commits), in several transactions, with a way to carry on after a failure between them. One change can then both move a thread and mark it. **Done in test (2026-12-31),** in three parts: listing, making, renaming, deleting and [restoring](architecture/CLIENT-NEEDS.md#undoing-a-deleted-label) labels, and their names in startup (part 1). Then 100 threads in a call, which came before the rest as labels make a thread need more rows (part 2). Then putting labels and `flagged` on threads, and their lists (part 3). What rules need for labels comes with those in 6. They have no colours, and those deleted stay until 6.5 (the owner, 2026-12-31) | Up to 100 threads in a call, with a result for each |
| 5.6 | core | `POST /messages:modify`, for the read state of single messages, up to 100 of one thread. **Done in test (2027-01-01).** A thread is now unread [if any message in it is](architecture/DATA-MODEL.md#read-state), and marking it read marks all that the client had. That supersedes going by the last to arrive, from 5.4. What is stored keeps the state that it had | Marking one email unread leaves the others alone |
| 5.7 | core | `GET /threads` a page at a time, for any label (since 5.2 it gives the newest 50 of any built-in one), and `GET /threads/{id}` the same way. **Done in test (2026-12-31)** | A label of 5,000 threads can be read to its end, and so can a thread of 500 messages, with none missed or repeated |
| 5.8 | core, email | [`senderKind` and `about`](architecture/ORGANISING.md#who-sent-it-and-what-its-about), in four PRs (the owner, 2026-12-31). First, core gives clients both, on a message and its thread, and a rule can set `senderKind` with [`setMessage`](architecture/RULES.md#setting-a-field-of-the-message). Then core's [registry of modules](architecture/MODULES.md#the-registry), with a manifest for each, as later ones may live in other repos. Then core's [module `github`](architecture/MODULES.md#github), with a default rule that uses it to set both. Last, email gives [its guess](architecture/EMAIL.md#who-an-email-is-from) of `senderKind`, and `automatic`. **Done in test (2027-01-01)** | A build email from GitHub says what it is about, and that it failed |

**"Read" and "unread" became "seen" and "unseen" on 2027-01-02** (the owner), in the API, the rules and the table, as "we don't
know if the user actually _read_ anything". Nothing else changed. Nothing converts what was stored under the
old names, so `test` is emptied after the deployment. In the steps that were done before, here and in goal 6, `read`, `unread` and `hasUnread` are the names of that time, and
so is the rule "Archived is read". [The names now](architecture/DATA-MODEL.md#read-state).

**Trash doesn't empty until goal 9.**

## Goal 6: find things

**Done when** you find an old email by describing it, in under 2 seconds.

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R17 | Table: stream | New versions of changed rows. **Done** in rdk v0.5.18, as are R18 to R20 | 6.1 |
| R18 | Kind: **event bus** | One for each environment. **Done.** Only tables publish to it, and functions can't | 6.1 |
| R19 | Kind: **table-to-bus link** | From a table's stream to a bus. Passes on only matching rows (new `LOG` rows), and **only named fields**. A dead-letter queue. **Done,** as a connection of the table. It is a small function of rdk's, the relay. That it is an EventBridge Pipe is superseded | 6.1 |
| R20 | Kind: **event rule** | Sends matching events from a bus to a queue. **Done,** as a connection of the queue. A queue in another repo can't have one yet | 6.1 |
| R21 | Kind: **vector bucket** | S3 Vectors. The function makes the indexes itself, so grants are "create an index", "write" and "query" | 6.2 |
| R22 | `lambda`: AI models | May call named Bedrock models and inference profiles, in named Regions. Oregon for 6.11 | 6.2 |
| R23 | Kind: **schedule** | Calls a function at a set time, in New Zealand time | 6.25 |

Bedrock calls cost money, so the first one needs your approval.

**The numbers below aren't the order.** 6.14, 6.15, 6.23 and 6.18 come [before the rest](#your-own-rules-first).

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 6.1 🔑 | core | Stream → rdk's relay → bus → `index` queue → `enrich` stub, which logs the IDs. The [`correlationId`](architecture/README.md#running-it) comes with it, in the log and the event. It is the `deliveryId`, so the API and `typekit` need no change. **Done in test (2027-01-01)** | Storing a message counts one event, holding IDs only |
| 6.2 🔑 | core | The vector bucket, and permission for the embedding model, which nothing calls until 6.4. `enrich` makes [an account's index](SEARCH-DESIGN.md#the-index) with its first message, from Go, and checks it with each. `make reset` deletes the indexes. **Done in test (2027-01-01).** That account setup makes it, and that it has ten fields, is superseded | All [six fields](SEARCH-DESIGN.md#full-text-fields), confirmed as `ENHANCED`. Credentials for another account are refused |
| 6.3 | core | Splitting text into chunks, counted the same way by `ingest` and `enrich`. **Done in test (2027-01-01),** as [a library](../../internal/kernel/chunks/chunks.go) that `ingest` counts with since 6.4 | Matches [SEARCH-DESIGN.md](SEARCH-DESIGN.md) on made-up mail |
| 6.4 | core | [`enrich` embeds and stores](SEARCH-DESIGN.md#what-enrich-does), and marks each message as indexed. In two parts. Part 1 has `ingest` save [how many vectors](SEARCH-DESIGN.md#4-date-windows-for-broad-filters) each new message has, and each day. Part 2 is the rest. **Done in test (2027-01-01)** | A new message is in the index within minutes |
| 6.5 🔑 | core | **Postponed until everything works** (the owner, 2027-01-01), as no old mail is brought in before then. Until it is done, search doesn't find mail from before 6.4, and nothing looks for messages that were missed. The daily sweep of the `jobs` Lambda, which comes with 6.25: finds messages not indexed, and queues them. It also clears abandoned uploads, and before them [the address rows](architecture/DATA-MODEL.md#rows-for-each-address) of a message that was never stored. It is another task of `jobs`, which a message on the queue `work` names. The function `clock` sends one for each account, as it does for 6.25. A one-off run covers everything, counting each message's chunks first, and writes the address rows that mail from before 6.7 lacks, and the people from before 6.9 | All mail from before 6.4 is indexed. Embedding cost is recorded for each account, with an alarm |
| 6.6 | core | `POST /search` with text only, and [what was agreed](SEARCH-DESIGN.md#in-production) for it. It doesn't need 6.5. **Done in test (2027-01-02),** with [the scores of its proof](SEARCH-DESIGN.md#the-proof) | The [search spike's](spikes/SEARCH-SPIKE-STATUS.md) invented messages are found as they were. Its questions about real mail were deleted with it |
| 6.7 | core | [Rows for each address](architecture/DATA-MODEL.md#rows-for-each-address), which `ingest` writes before it stores a message. The rows for each person move to 6.9, as nothing reads them before (the owner, 2027-01-02). It adds no call: 6.8 does. **Done in test (2027-01-02)** | Everything from one address can be listed. Mail with 1,000 recipients is still stored |
| 6.8 | core | [Filters](SEARCH-DESIGN.md#filters): dates, sender, place, label, unseen, flagged. In two parts. Part 1 is dates and sender, with broad ones [split into date windows](SEARCH-DESIGN.md#4-date-windows-for-broad-filters), and listing by sender with no text. **Done in test (2027-01-02).** Part 2 is the rest, for which core looks up which messages to search. **Done in test (2027-01-02),** with [the scores of its proof](SEARCH-DESIGN.md#the-proof). That labels go in the index here is **superseded** (the owner, 2027-01-02): that is 6.29 | The reply says how far back it went, and if anything was left out |
| 6.9 | core | Everybody who ever mailed you, and everything from one of them. This isn't [the contacts](architecture/ORGANISING.md#contacts), which you add by hand: it has rows and calls of its own, and a name that is still to be chosen. `people` doesn't fit, as a shop isn't a person (the owner, 2027-01-02). Storing a message makes the rows for each person, which were to come with 6.7. Mail from before it makes no people until 6.5 | People made from your mail come back, with their messages |
| 6.10 | core | [A limit on searches](architecture/SECURITY.md#limits) for each person, answered with `rateLimited`. Before reranking, which is what makes a search cost money. It didn't need 6.9. [A test](../../deploy-tests/smoke/core_search_limit_test.go) that runs only when asked for proves it in AWS. **Done in test (2027-01-02)** | Past the limit, that person is refused and nobody else is. A normal day's use never reaches it |
| 6.11 🔑 | core | [Reranking](SEARCH-DESIGN.md#6-rerank) in Oregon, with its 1-second limit. **Done in test (2027-01-02)** | With it blocked, search still answers, and says so |
| 6.12 | core | [Timers](architecture/RULES.md#timers) set by hand, in `threads:modify`, so that a thread can be put off until a date. **Done in test (2027-01-01).** [What was agreed](architecture/RULES.md#timers): a thread in any place can have one, only days for now, and it always goes to `now`. Bringing it back is 6.25, with [when a day starts](architecture/ORGANISING.md#when-a-day-starts). The `thread.moved` list comes with 6.26 | [Moving a thread cancels its timer](architecture/RULES.md#moving-a-thread-cancels-its-timer), and an undo brings back both |
| 6.13 | core, email | **Done in test (2027-01-01).** A type's own [variables](architecture/TYPE-CONTRACT.md#variables) in its manifest and the envelope, read in a rule as [a module](architecture/MODULES.md#a-message-types-own). Email's `scan` and `list` are two. The starting rule "Doubtful mail" is [**superseded**](architecture/RULES.md#doubtful-mail): SES was unsure of none of 9,337 real emails in three months (the owner, 2027-01-01). One PR in each | A rule can read `email.scan` and `email.list`. That a pipeline email from GitHub says so is **superseded**, as the module `github` does (5.8). A rule of your own puts an email that SES wasn't sure of in spam |
| 6.14 | core | **Done in test (2026-12-31).** [Your own rules](architecture/RULES.md#the-stored-form), stored as JSON, with a description, `enabled`, a [list for each trigger](architecture/RULES.md#order-and-stop) and the [checks when saving](architecture/RULES.md#checks-when-saving). Each account gets its copy of the starting rules here, which until then all run from core's own file. Those can be edited, moved, turned off and deleted. **In three parts, [before the rest of this goal](#your-own-rules-first),** together with 6.15. The preview is now 6.24 | A rule for GitHub's pipeline emails labels those and no others from GitHub. The starting rules gone [check](architecture/README.md#checks-to-build-in) passes for those there are |
| 6.15 | core | **Done in test (2026-12-31).** [Your rules may move threads](architecture/RULES.md#when-your-rule-moves-a-thread), in the order you choose. Part of 6.14 | The [checks](architecture/README.md#checks-to-build-in) for a rule that archives, one that trashes, and rules that disagree |
| 6.16 | core | Applying a rule to old mail, to label, move or both, and undoing it | It moves only what is still in the inbox and matches in full. Undoing leaves alone what you have moved since |
| 6.17 | core | [`setMessage`](architecture/RULES.md#setting-a-field-of-the-message), for `read` and `senderKind`. `read` came with 5.4, and `senderKind` was brought forward to 5.8 | A message that a rule marks read never hides an unread one |
| 6.18 | core | **Done in test (2026-12-31).** [Rules that join a thread you picked](architecture/RULES.md#joining-a-thread), or give each message its own. New mail only | Its [check](architecture/README.md#checks-to-build-in) passes |
| 6.19 | core | `hasUnread` and `hasOpen` in the [`thread` module](architecture/MODULES.md#built-in-modules), for a rule that [looks before it moves](architecture/RULES.md#when-your-rule-moves-a-thread). `hasUnread` comes with 6.14, and `hasOpen` with 11.3 | A rule that archives only a thread with nothing else unread or open leaves the others |
| 6.20 | core | [Timers](architecture/RULES.md#timers) by rule. **Done in test (2027-01-02).** The action `setTimer` sets one for a moment, with values of the rule's own, which the rules read when it comes (the owner, 2027-01-02). The modules [`timer`](architecture/MODULES.md#timer), [`times`](architecture/MODULES.md#times) and [`account`](architecture/MODULES.md#account) come with it, and timers set by hand have the same form. That there are days as well as moments, a `next` that core knows, and a module `dates` is **superseded**. An account that has its own copy of the rules needs the new "Its time" put in its place. "Keep for 30 days" stays in 9.1. Needed 6.25, and [`thread.moved`](architecture/RULES.md#after-a-thread-moves) from 6.26 | The timers [check](architecture/README.md#checks-to-build-in) passes. The one for a time from a message moves to [the first plugin that reads one](#later) |
| 6.21 | core | [Contacts](architecture/ORGANISING.md#contacts): adding one, whole domains, and labels on them. **Done in test (2027-01-02)**, with the module `contacts`, and the label "Blocked" with the starting rule "Blocked senders". Accounts that have their own copy of the rules [have to add that one](architecture/RULES.md#when-starting-rules-change) | A new shop given a label is picked up by a rule that doesn't change. The label "Blocked" and the starting rule "Blocked senders" work |
| 6.22 | core | [Tags](architecture/RULES.md#tags): `tagThread`, the `TAG#` rows, and [the questions](architecture/MODULES.md#questions) about them, which are the first, so the [call and its reply](architecture/MODULES.md#a-call-and-its-reply) and [keeping results](architecture/MODULES.md#keeping-results) come here too, with an invented module that runs inside core's tests | The keeping together [check](architecture/README.md#checks-to-build-in) passes, and the biggest commit fits |
| 6.23 | core | **Done in test (2026-12-31).** [When starting rules change](architecture/RULES.md#when-starting-rules-change): `GET /v1/default-rules`, with a version for all of them and a `rev` for each, and `from` when a rule is added or changed. A client compares and decides (the owner, 2026-12-31), which supersedes core offering each and taking an answer. A step that adds or changes a starting rule tells the owner, until the web app has an editor for rules. Needs 6.14, and comes [straight after it](#your-own-rules-first) | The starting rules that change [check](architecture/README.md#checks-to-build-in) passes |
| 6.24 | core | The [preview](architecture/RULES.md#making-one) of a rule that isn't saved, which was part of 6.14. With the UI editor for rules in `jmail-web` | It gives what the rule matches and its near misses, and changes nothing |
| 6.25 🔑 | core | [`time.comes`](architecture/RULES.md#when-its-time-comes), looked for hourly by the `jobs` Lambda, which comes here with its first schedule (R23), and the starting rule "Its time". **Done in test (2027-01-01).** [`clock` starts each hour, and sends `jobs` a message for each account](architecture/README.md#compute). [A day starts](architecture/ORGANISING.md#when-a-day-starts) at 7 am in Auckland for every account at first, and the two settings for that come when they are needed (the owner, 2027-01-01). Startup now offers `day`. An account that has its own copy of the rules needs the new one added. Was part of 6.12. Needs 6.12, and [comes straight after it](#rules-in-the-app-days-and-notes) | One due today is back in `now`, once, and says why |
| 6.26 | core | The [`thread.moved`](architecture/RULES.md#after-a-thread-moves) list, with rules that can mark the thread read. **Done in test (2027-01-01).** They run the `thread` module for what they need to know of it (the owner, 2027-01-01). So a rule, and not the client, decides that archiving marks as read. [`trigger.movedBy`](architecture/RULES.md#after-a-thread-moves) says who moved it, and the new action [`setThread`](architecture/RULES.md#marking-a-thread-seen-or-unseen) marks it, also in `time.comes`. The starting rule is "Archived is read", which an account that has its own copy of the rules needs added. Changes [the actions](architecture/RULES.md#actions), and that a rule there can't mark anything. Was part of 6.20. Needs 6.25 | A thread that you archive is marked read by a rule, in the same change as the move, and one that you move elsewhere isn't |
| 6.27 | core | **Done in test (2027-01-01).** [`GET /v1/rule-parts`](architecture/RULES.md#what-a-rule-can-be-made-of): what a rule can be made of, with names in the language asked for, and a version. Core also refuses a module or an action that isn't for the rule's event. The UI's editor for rules (Web 12 in `jmail-web`) waits for it | Every choice in the editor comes from core, and a rule made from them saves |
| 6.28 | core | Marking what matched in the messages that a search finds, and putting [exact phrases](SEARCH-DESIGN.md#2-lookups-the-indexs-own-hybrid) first. Both were to come with 6.6 (the owner, 2027-01-01). After 6.8 | A reply says where the words are. A message with a quoted phrase comes before one with only its words |
| 6.29 | core | [Labels in the search index](architecture/ORGANISING.md#labels-are-in-the-search-index), so that a search with a label that is on over 500 messages misses none. It was part of 6.8. Done with 6.5, as both write again what the index has of old messages | A label on over 500 messages finds a message that the search would miss without it |

## Goal 7: summaries

**Done when** each conversation in the list has a summary you find useful.

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R24 | Queue: delay | New messages wait 2 minutes | 7.1 |
| R25 | Queue: pausing | A trigger switched off by hand stays off through a deploy. An ordinary apply would switch it back on | 7.5 |

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 7.1 🔑 | core | `summarise` queue with its 2-minute delay, to a stub in `enrich`, with permission for both models | Three quick messages in a thread lead to one job that isn't skipped |
| 7.2 | core | [`summariseThread`](architecture/RULES.md#summaries), with the summariser stored on each message: standard, none, or your own text. Before any text goes to a model | Your own text shows at once, and a later message that doesn't match clears it. The stub's list of what it would read leaves out a message with `summariser=none` |
| 7.3 | core | Writes a summary with Nemotron Nano 3 30B. The API returns it, marked as written by AI | Saving a summary doesn't queue another one. It is plain text with no links |
| 7.4 | core | Too long or cut off: ask again, then Nova Lite | Lengths recorded, as counts only |
| 7.5 | core | Spending alarm. Pausing by hand, with a runbook | Still paused after a deploy. Search indexing carries on |
| 7.6 | core | The sweep covers missing summaries, and a rule about them can be applied to old mail | Older conversations have one, but not those a rule left out |

## Goal 8: never lose one

**Done when** all eight [`ses-mail` changes](architecture/SES-MAIL-CHANGES.md) are done, which 0.1 requires,
and a restore has been tried for real.

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R26 | Kind: **dashboard** | Graphs of the project's own functions, queues and table | 8.5 |
| R27 | `s3-bucket`: Object Lock | 30 days, in governance mode, switched on for a bucket that has files | 8.7 |
| R28 | Table: backups and protection | Point-in-time recovery for 7 days, and deletion protection | 8.7 |
| R29 | Table: using a restored copy | **AWS restores into a new table.** The kind has to be able to take that one over in place of the old, with every grant, stream and link moved to it | 8.9 |

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 8.1 | `ses-mail` | [Change 5](architecture/SES-MAIL-CHANGES.md#5-retry-for-24-hours): retry for 24 hours, dead-letter queue, alarm. **Done in test (2026-12-30).** Prod gets it with its rule, in 3.22 | Permission removed and put back, the email still arrives, **once it is resent by hand** |
| 8.2 | `ses-mail` | [Change 6](architecture/SES-MAIL-CHANGES.md#6-stop-hiding-errors): stop hiding errors. **Done** (2026-12-30) | As that page says |
| 8.3 | core, email | `messages:lookup`, and the canary ID passed through. One PR in each | A canary email is found, with its labels |
| 8.4 | `ses-mail` | [Change 7](architecture/SES-MAIL-CHANGES.md#7-the-canary-checks-jmail): the canary checks jmail | Stopping `receive` sets off the canary's alarm |
| 8.5 🔑 | core, email | The rest of the alarms, one for [rules that crash](architecture/RULES.md#when-something-fails) among them, a dashboard, and `make redrive`. One PR in each | Each alarm has been made to go off once |
| 8.6 | core, email | Reading a message back and replacing its content, and a command that parses stored email again. One PR in each | A better parser reaches email already stored |
| 8.7 🔑 | core | Point-in-time recovery, deletion protection, and Object Lock for 30 days. **The recovery is on already, for 7 days,** in [backups.yaml](../../rdk/backups.yaml): rdk v0.5.18 turns it on for every table | A locked file can't be deleted. An upload link still works into the locked bucket |
| 8.8 🔑 | core | A stub in `jobs` for the [repair job](architecture/DATA-MODEL.md#backup-restore-and-export), and the copies of ownership changes it needs | Ownership changes are copied out before the caller is told |
| 8.9 | core | The repair job, in three PRs: ownership, then mail, then thread state | A restore to the middle of a burst of mail passes the parts of the [Restore check](architecture/README.md#checks-to-build-in) that exist by now. The rest come under rule 8 |

## Goal 9: delete for good, and export

**Done when** something deleted is really gone everywhere, on time, and you hold a full copy of your mail.

| | Needed from rdk | What jmail needs it to do | Before |
| --- | --- | --- | --- |
| R30 | Kind: **state machine** | Step Functions: runs a function step by step, with retries and waits. Grants "start" | 9.2 |
| R31 | **Dropped** (2026-12-31), as [nothing deletes a locked file](architecture/DATA-MODEL.md#a-locked-file-goes-later) | – | – |

R30 is a lot of rdk work for one goal. The alternative is for `jobs` to pass each next step to itself through
its queue, which needs no new kind. Decide when goal 8 is under way.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 9.1 | core | [Deleting by rule](architecture/RULES.md#deleting-for-good): `deleteForGood` in every list, and the starting rules "Emptying" and "Keep for 30 days". For accounts that exist, both are new, to answer, and the second is applied to what is already in trash and spam | Trash, restore, trash again: the days count from the second time. The deleting by rule and after a thread moves [checks](architecture/README.md#checks-to-build-in) pass |
| 9.2 🔑 | core | The state machine for `jobs`, whose queue `work` came with 6.25, with a purge that only reports what it would delete. `files` keeps old versions under `mail/` for 7 days | A week of reports looks right |
| 9.3 | core | The real purge, [address rows](architecture/DATA-MODEL.md#rows-for-each-address) included | [Nothing left](architecture/README.md#checks-to-build-in) but tombstones, with replies arriving throughout |
| 9.4 | core | `POST /threads:delete`: hidden at once, erased after 7 days, operator undo | Nothing is erased before day 7. An undo on day 6 works |
| 9.5 🔑 | core | `exports` bucket, and `POST /exports`, with a limit on exports for each person from the start | The export opens in another mail program. An old login gets `loginTooOld`. Past the limit, another is refused with `rateLimited` |

## Goals 10 to 13: ready for a client

**Not planned as closely as the goals above,** and their numbers will change. They cover core's side of
[what a client needs](architecture/CLIENT-NEEDS.md). The client itself is planned in `jmail-web`. What a web
page needs from rdk, core's side included, is in [`jmail-web`'s
list](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/RDK-REQUIREMENTS.md). Sending isn't in either list yet.

### Goal 10: a client can be built

**Done when** the client can show and sort mail, with two devices staying in step. **Needed from rdk:** a second app
client, live updates (AppSync Events), a static site kind for `jmail-web`, a way to open one route on purpose, calls from
named web addresses (CORS), and a domain name for the API.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 10.1 🔑 | core | **Moved up: next after 4.1.** The web app's client `web` in Cognito, which returns to [the address that AWS gave the app](#the-web-apps-login-client). It can ask only for the scope `api` | Cognito's login page opens for the web app, and returns to it. **Done (2026-12-31)** |
| 10.8 | core | [How a client connects](architecture/PROTOCOL.md#how-a-client-connects), and [calls allowed from the app's address](#calls-from-the-web-app). **Done in test (2026-12-31).** **Moved up: straight after 10.1,** as `jmail-web` can't be deployed without it. The API keeps the address that AWS gave it | With no login, `web` and `cli` each get their own answer, and every other call is refused. A page elsewhere can't read an answer. The tests after a deploy show that Cognito's login page opens for `web` |
| 10.9 | core | App IDs, and [settings for each app](architecture/PROTOCOL.md#settings-for-each-app). Was part of 10.1 | Two apps can't see each other's |
| 10.10 🔑 | core | The API on its own domain name. Was part of 10.8. Before anyone but the owner uses the app | The app works on the new name, and the old address still answers |
| 10.2 | core | `POST /sync` and `POST /threads:get`, from the month fingerprints. A nightly recount fills in older months | A random client that misses nudges ends equal to the server |
| 10.3 🔑 | core | [Live updates](architecture/PROTOCOL.md#live-updates). **Moved up: straight after `jmail-web`'s Web 4** (the owner, 2026-12-31). It needn't wait for 10.2, as the web app can fetch startup again when told of a change. `jmail-web`'s [Web 7](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md#the-steps) then listens, and removes its check every 30 seconds. **Done in test (2026-12-31)**: a move on one device showed on another at once, and a new email showed 22 seconds after it was sent from Gmail, against 41 before | A change on one device shows on another within seconds |
| 10.4 | core | [Totals](architecture/CLIENT-NEEDS.md#totals-for-each-place) in startup. Your addresses moved to 12.4, as nothing needs them before sending (the owner, 2026-12-31). **Done in test (2026-12-31)** | Startup is still under 3 seconds cold |
| 10.5 | core | [Left for later](architecture/CLIENT-NEEDS.md#left-for-later), and "still want this" | Both hold on another device |
| 10.6 | core | [Undoing a deleted label](architecture/CLIENT-NEEDS.md#undoing-a-deleted-label): what 5.5 and [6.14](#your-own-rules-first) left. Contacts with the label need nothing, as it [stays on them](architecture/ORGANISING.md#labels-on-contacts) (6.21) | Every thread, rule and contact has it back |
| 10.7 🔑 | core | [Small pictures](architecture/CLIENT-NEEDS.md#small-pictures) | A hostile picture fails alone, and the original still opens |

#### The web app's login client

Agreed with the owner on 2026-12-31, for 10.1. It is `web` in [people.yaml](../../rdk/people.yaml):

- **It returns to `/callback` after a login, and to `/` after logging out,** at the address that AWS gave the app's CDN.
  Cognito compares whole addresses, so the app has to use exactly these. After each login it
  passes through `/` too, as it [logs out of Cognito's page](architecture/SECURITY.md#sessions) then.
- **The address stays the same until the CDN is deleted.** It is written out here, as rdk takes these addresses only as text.
- **It asks for `api` only,** and not for `unused`, which is there for the tests.
- **A copy of the app on `localhost` can't log in with it.** That can be added if it is missed.
- **The app has to send a PKCE challenge every time,** as Cognito lets a login start without one (tried).
- **10.8 brings the lasting test of it,** as the tests after a deploy can learn the client's ID from the call that 10.8 adds.

**10.1 is proved** (2026-12-31). The owner logged in with a passkey through the web app's client and came back to its site.
Logging out of Cognito's page went back there too. Cognito refused other return addresses, on that site and elsewhere, and the
scope `unused`.

#### The browser test's account

This is core's part of `jmail-web`'s [Web 6](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md#the-steps), a
browser test after each of its deployments. **Done, and proved in test** (2026-12-31). Agreed with the owner:

- **The test login `web` is only for that test,** and [people.yaml](../../rdk/people.yaml) lets `jmail-web` use it. Core's
  tests use it too, to make its account. Two runs that need it at once wait for each other.
- **It has a made-up account of its own** with [one message](../../internal/madeup/browsermail/browsermail.go), as the browser
  test moves that and marks it unseen. The words that the test looks for are in
  [internal/madeup](../../internal/madeup/madeup.go).
- **Core's tests after each deployment put both there,** and `make reset` stores the message again.
- **A change in core that breaks the app shows only at `jmail-web`'s next deployment.** Enough for now (the owner).

#### Calls from the web app

Agreed with the owner on 2026-12-31, for 10.8:

- **Core's answer has the API's own address,** as a link to oneself is the usual thing. How it finds that out is in
  [PROTOCOL.md](architecture/PROTOCOL.md#how-a-client-connects).
- **The open call takes 1 request a second, and 10 at one moment.** Only the web app's deploy and our own tests make it.
- **`cors_origins` in [core.yaml](../../rdk/core.yaml) is written out, for test only.** Prod gets its own when it has a web app.
  rdk could one day take an address that another project publishes. But the typed one shows in a pull request which
  pages are let in, and it changes only if the CDN is deleted.
- **`localhost` isn't in it,** as it isn't in the login client. The `jmail` command still finds core's addresses in SSM.
- **The tests after a deploy check** both clients' answers, an unknown name, that Cognito's login page opens for `web`, and that
  a browser lets only the app's page call the API and read an answer. They use the app's address, so prod's goes there too.

**Shown in test on 2026-12-31:** those tests passed. In Chromium, the app's page read core's answer, and its calls with an
`Authorization` header got past the browser's check. A page of another site could do neither. The token was made up, so the
page read a 401: the web app's own login is the first to send a real one.

### Goal 11: notes and next steps

**11.1 to 11.4, and 11.7, were to come before the rest of search. They [are here again](#the-order-from-here)** (the owner, 2027-01-01).

**Done when** you can write and correct a note in any thread, and give it a next step. Deleting one is
**superseded** (the owner, 2027-01-02): you move its thread to `trash`. **Needed from rdk:** nothing new.

**This is where creating a message of any type is built** (the owner, 2027-01-02): "This should be creating _messages_, not
just _emails_". Goal 12 adds only what sending needs. The order is 11.8, 11.1 with 11.7, 11.2 and 11.4, and then
[the app's form](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md#step-6-rules-a-day-batches-shortcuts-and-notes).
11.4 registers notes first, and next steps once 11.3 is done.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 11.8 | core | **Done in test (2027-01-02).** [`compose`](architecture/TYPE-CONTRACT.md#a-form-to-create-one) in the manifest: that a user can create a message of the type, what the form needs, its words, and whether finishing it saves or sends. Startup gives it, and says [which types each account can create](architecture/PROTOCOL.md#message-types). With `sample`, which sends, and the private `sampleNote`, which saves and is for 11.1. Until 12.4, startup says `notYet` for a type that sends | A client can make the form for `sample` from what startup and the words say, and nothing else. A manifest that breaks the rules for private types is refused |
| 11.1 | core | `POST /messages`, with a private version of the `sample` type. **Done in test (2027-01-02).** It came in two PRs: storing such a message, then the call, with 11.7 | [Every rule for private types](architecture/TYPE-CONTRACT.md#private-types) holds, and one written after the restore point [survives a restore](architecture/DATA-MODEL.md#backup-restore-and-export) |
| 11.2 | core | [Changing one](architecture/CLIENT-NEEDS.md#changing-and-deleting-a-note). **Built, and not yet tried in test.** It comes in two PRs: the call, with search, and then `message.changed` as a trigger for rules. Deleting and restoring one are **superseded** (the owner, 2027-01-02), as only rules delete for good | Two devices changing the same note: the second is told. A search finds the new words, and not the old |
| 11.3 | core | [`untilDone`](architecture/ORGANISING.md#messages-to-be-done): `open` on the thread, and marking done | The open messages [check](architecture/README.md#checks-to-build-in) passes |
| 11.4 🔑 | note | A manifest for notes, with the icon `pen`, and a function on a schedule (R23) that registers it. Once 11.3 is done, one for next steps too | A client can create both with no change to the client |
| 11.5 | core | [Rules that add a message](architecture/RULES.md#adding-a-message), on new mail and on mail already here. Needs 6.16 | The [check](architecture/README.md#checks-to-build-in) for one passes. Undoing leaves what you changed or finished |
| 11.6 | core | [Rules that finish messages](architecture/RULES.md#finishing-messages) | One you wrote, changed or reopened stays open |
| 11.7 | core | [Rules for what you save](architecture/RULES.md#after-you-save-or-send), run in the call that saves it, which give each message its thread: "Where you wrote it" and "New thread of yours". **Done in test (2027-01-02).** In the same PR as the call, as without them the thread that it asks for would count for nothing. "Summarise what you write" comes with goal 7 | The rules for what you save [check](architecture/README.md#checks-to-build-in) passes |

### Goal 12: sending

**Done when** you can reply to an email and the answer joins the same thread. **Needed first:** 11.8,
11.1 and 11.7. **Needed from rdk:** [R34](RDK-REQUIREMENTS.md#goal-12-sending), before 12.10.

**[`ses-mail` does the sending](architecture/EMAIL.md#sending-03)** (the owner, 2027-01-02). The steps were split the same day,
so that each is small enough for one piece of work. The first email goes after these, in this order: 12.1, 12.9, 12.4,
12.8, 12.10, then 12.5. 12.11 needs only to come before 12.5, and can go beside the others. The app's steps for writing and sending
are in [its own plan](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md#step-8-write-and-send). 12.2, 12.3, 12.6, 12.7
and 12.12 come after that.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 12.1 | core | [Drafts](architecture/CLIENT-NEEDS.md#drafts), each with [the thread it asks for and the message it answers](architecture/CLIENT-NEEDS.md#which-thread-a-message-of-yours-goes-in) | A draft moves between devices, and an older copy never wins. One that asks for a thread comes with it |
| 12.2 | core | [Finding people](architecture/CLIENT-NEEDS.md#finding-people-as-you-type) | People you have written to come first |
| 12.3 | core | `POST /uploads`, with a limit for each person | A 20 MB attachment arrives whole |
| 12.4 🔑 | core | The `send` action, and [cancelling a send](architecture/CLIENT-NEEDS.md#cancelling-a-send), with `sample`. It runs the `message.saved` list, which 11.7 brought, in `jobs` before a message goes. It leaves a place for [changes to the message](architecture/RULES.md#changing-what-goes) (12.12) | Cancelled at the last moment, it is sent or a draft, never both. The thread of a message of yours [check](architecture/README.md#checks-to-build-in) passes, but for the answer |
| 12.5 🔑 | email | [`send`](architecture/EMAIL.md#sending-03): builds the email, records the attempt, hands it to `ses-mail` and reports. Needs 12.8, 12.10 and 12.11 | A reply arrives, and its answer joins the thread |
| 12.6 🔑 | email, `ses-mail` | Bounces and complaints | A bounce shows on the message sent |
| 12.7 🔑 | email | [Unsubscribing](architecture/CLIENT-NEEDS.md#unsubscribing) | The Unsubscribe [check](architecture/README.md#checks-to-build-in) passes |
| 12.8 | core | [Rules before a message goes](architecture/RULES.md#before-a-message-goes), with `sample`: the `message.preSend` list, `holdMessage`, "Send it" and "Forgotten attachment", and keeping what the rules ask for until the message goes. Also "Out of Spam". Needs 12.4, and comes before 12.5, so that no client learns to send without it | The checks for a [held message, and for what rules ask for before it goes](architecture/README.md#checks-to-build-in), pass |
| 12.9 | core | [Your addresses](architecture/CLIENT-NEEDS.md#your-own-addresses) in startup, with the default. Split from 12.4 | A client can offer the address a reply should be from |
| 12.10 🔑 | core | [Handing an action to its type](architecture/TYPE-CONTRACT.md#4-actions-and-reports): the event `action-requested`, the calls that read the message and report `done`, `failed` or `unknown`, and `typekit` for them, with `sample`. Clients see the state. Split from 12.4. Needs R34 | A type in another repo is told once a send can't be cancelled, and its report shows on the message. One with no report after 15 minutes raises an alarm |
| 12.11 | `ses-mail` | A call that takes a finished email from `jmail-email` and sends it through SES | Only `jmail-email`'s `send` can call it. It refuses a sender outside `ses-mail`'s own domains |
| 12.12 | core | [Changes to what goes](architecture/RULES.md#changing-what-goes), asked for by rules. After the first email has gone. Which change comes first is settled then | A cancelled or held message isn't changed. If a change fails, nothing goes, and the user is told why |

### Goal 13: notifications

**Done when** the open app tells you about a message from a person. **Notifications come only while the app is open**
(the owner, 2026-12-31). So the app shows them itself when [a live update](architecture/PROTOCOL.md#live-updates)
comes, and core needs no push service, list of devices or signing key. The details are settled when this goal starts.
[The earlier design](architecture/CLIENT-NEEDS.md#phone-notifications) used one.

| PR | Repo | What | Done when |
| --- | --- | --- | --- |
| 13.1 | web | The open app shows a notification when a live update comes. It replaces a push service, devices and the signing key in core | One notification for each message, and none after logging out |
| 13.2 | core | [Rules that notify or don't](architecture/RULES.md#actions) | The open app shows a notification for what a rule says, and none for the rest |

## Later

Not planned in detail. Each gets its own goals and pull requests when its turn comes.

| | What | Waits for |
| --- | --- | --- |
| **The full UI** | [`jmail-web`](https://github.com/jarrod-lowe/jmail-web), on CloudFront. [A simple one](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/PLAN.md) that reads email comes much sooner | Goal 10, and you, on what it should be. That is worked out in its own repo |
| **What someone is asking** | [Picking out the question](architecture/CLIENT-NEEDS.md#what-someone-is-asking) in a thread | A small paid test, and your approval of it |
| **Plugins from other repos** | [Registering, calling and turning off one](architecture/MODULES.md#plugins-from-other-repos), then the first: orders, builds or bills. One that reads a date from a message brings the limits for [a stranger's time](architecture/RULES.md#timers) and its [check](architecture/README.md#checks-to-build-in), which were part of 6.20 | 6.22, and a way in rdk to let one stack's function call another's. For any that calls AI or another service, your decision |
| **Spam check** | [The rule](architecture/RULES.md#spam-check) and its plugin | Plugins, and 12.2, which knows who you have written to |
| **Rules that send** | [An automatic reply](architecture/RULES.md#later-sending) | Goal 12, and your decision |
| **More for rules** | [Patterns of your own](architecture/MODULES.md#later-patterns-of-your-own), [tags of your own](architecture/RULES.md#tags), and [more summarisers](architecture/RULES.md#summaries) | A real need for each. Your decision on any summariser |
| **Seen and unseen by rules** | Whether to move more of it into the rules (the owner, 2026-12-31). A rule chooses only [how a message starts](architecture/DATA-MODEL.md#read-state) (5.4). The rest is special in core's code: `seen` is a detail of a message and not a label, a thread is unseen if any of its messages is (5.6), core says which messages a mark on a thread is for, `unseen` is a list with no label, and a mark by hand runs no rules | Your decision, perhaps with 9.1, when a move by hand first runs rules |
| **Files over 5 GB** | Uploading one in parts, as S3 takes at most 5 GB in one upload (the owner, 2026-12-30) | A type of message that has any |
| **Opening `winmail.dat`** | Taking out the files that some Outlook emails wrap in one (the owner, 2026-12-30) | Real email that has one |
| **An MCP server** | One for jmail (the owner, 2027-01-01). Nothing about it is designed yet | A design, with you |
| **Other people** | Invites, storage quotas, closing an account, a second kind of login | Someone else wanting an account |

`ETag`, `Client-Version`, a separately written client, settings for each type and `announce-accounts` wait
too.

### Before anyone relies on it

That is, before an address stops going to Gmail:

- **Prod moves to its own AWS account,** as a fresh start and not a move of data. It is refilled by 4.6.
  Published addresses must then be readable from another account, which SSM allows through AWS RAM. Calls to an
  HTTP API from another account need a role to assume in the API's account.
- **Your own domain name, if you want one.** A passkey belongs to the login page's domain, so changing it
  later means everyone adds theirs again.
- **A security review of the real code and permissions,** and the rest of [Before really going
  live](architecture/SECURITY.md#before-really-going-live).

## Decisions for the owner

All answered on 2026-12-27. The other documents have been brought into line.

| | Decided |
| --- | --- |
| 1. Names | The ones rdk makes: `jmail-core-<env>-api`, in place of `jmail-<env>-core` |
| 2. Testing before merging | Not on AWS. Merging deploys test and runs its tests, and prod deploys only if they pass. Small PRs make a bad merge cheap to undo |
| 3. Approving each prod deploy | Not needed. Merging is the approval. Worth looking at again once people rely on jmail |
| 4. Account numbers in public repos | [Accepted](#goal-1-the-base-works-and-is-fast-enough), where rdk puts them |
| 5. `kind: terraform` | [Not used](#how-rdk-is-used). rdk is extended just ahead of the work |
