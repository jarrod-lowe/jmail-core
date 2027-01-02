# Security

From a security review of this design on 2026-12-26, on paper only. Rules that belong to one part are on
that part's page. This page holds the threat model, sessions, delivery, and what is accepted. Like the
rest of the design, nothing here is built or tested.

## What is protected, and from whom

**Assets:** the mail (which includes other services' password resets), login sessions, the map of who
owns which address, the deploy roles, and not losing anything.

| Who | What limits them |
| --- | --- |
| Someone sending hostile email | [Parsing limits](EMAIL.md#limits-on-hostile-email), the sanitiser and sandboxed frame, SES's sender checks, the [spam rule](DATA-MODEL.md#trash-spam-and-new-mail) |
| A forged or unverified sender, by way of a careless rule | A rule that goes by the subject, the text or `message.claimedFrom` acts on anybody's mail. So a stranger could [put mail in one of your threads](RULES.md#joining-a-thread), and have that thread archived, trashed or marked as spam unseen. **Core doesn't stop it** (the owner, 2026-12-29). They can't tag a thread in spam, or delete anything but their own message. Such a rule can also put real mail in [a thread in spam](DATA-MODEL.md#trash-spam-and-new-mail), where it isn't seen (the owner, 2026-12-31). The starting rules don't. `suspect` mail joins nothing. A thread that is trashed can be taken out for 30 days with the starting rules, and brought back for 7 more. With a rule that [deletes what moves](RULES.md#what-core-doesnt-stop), only the 7 |
| Someone on the internet with no login | The JWT check on every call but two, which hold nothing private: [what a client connects to](PROTOCOL.md#how-a-client-connects), and `GET /openapi.json`, which is the API's own document. Invite-only accounts, throttling |
| A logged-in user after another account | Membership on every request, then credentials limited to one account |
| Someone with a stolen token or device | [Sessions](#sessions), and [decision A](#decisions) |
| A compromised type Lambda | [A role for each function](#a-role-for-each-function) |
| A plugin that rules use, compromised or badly made | It [has no permission in core](MODULES.md#plugins-from-other-repos), may ask only [two kinds of question](MODULES.md#questions), and can only hand back a thread it was given. **A plugin is the owner's own code, or chosen by them, and a rule can send it anything,** private messages and Bcc addresses included. So a bad one could keep or leak what it is sent |
| A compromised core Lambda | **Little.** See [accepted risks](#accepted-risks) |
| A bad dependency or pull request | [Delivery](#delivery) |

## Sessions

**Cognito does the login. jmail has no login code to maintain** (the owner, 2026-12-26).

| Cognito does it, by configuration | jmail does it |
| --- | --- |
| Login pages, passwords, passkeys, authenticator codes, MFA | Maps a token's issuer and `sub` to a jmail user |
| Adding a passkey, on Cognito's managed login pages | Claims a one-time invite, which links a login to a user |
| Issuing, refreshing, rotating and revoking tokens | Checks membership on every request |
| Logging out, and signing out everywhere | Checks how recent the login was, for [three risky actions](#decisions) |
| Federation with other login providers, later | – |

API Gateway checks the token's signature and expiry, also by configuration.

**Settings:** managed login on the Essentials plan; no self sign-up; MFA required; passkeys need user
verification, and count as MFA only with `FactorConfiguration` set to
`MULTI_FACTOR_WITH_USER_VERIFICATION`; access tokens last 15 minutes; refresh tokens rotate; account
recovery is `admin_only`. The app's tokens don't carry the `aws.cognito.signin.user.admin` scope, which would
let a stolen one add its own passkey.

- **Session tracking is on, and the app client's `SSOSession.MaxValidityMinutes` is 0,** so Cognito always asks
  for a real login. Otherwise its browser cookie hands out new tokens for an hour with no login. People stay
  logged in through refresh tokens, so they won't notice.
- **Every client sends the browser to Cognito's logout page as soon as it has its tokens.** The setting above
  doesn't cover Cognito's page for adding a passkey. That page reuses the browser's last login, and offered to
  save a passkey 18 minutes after one (tried on 2026-12-29). So whoever used the browser next could add their
  own passkey, and get in later from anywhere. After the logout, the page refuses, and the client's refresh
  token still works (both tried). Core can't make a client do this.
- **The issuer type is `UPDATED`,** which AWS recommends, chosen before the first login. Changing it later
  changes every token's issuer, which would lock everyone out until their login rows are moved.

### Ready for federation

Logging in through another provider is a later requirement, so nothing may assume that a login was
defined in Cognito:

- **The only identity used is the token's issuer and `sub`.** Cognito gives a federated user a `sub` too.
  Never use the username, email address or password state.
- **Nothing listens to Cognito:** no triggers and no sign-up or confirmation events, as some of them don't
  happen for federated logins. Everything starts from the first request with a valid token.
- **The invite is the gate, not "no self sign-up".** A federated user appears in Cognito at their first
  login whatever that setting says. Without an invite they reach nothing.
- **MFA is the provider's job** for a federated login, as Cognito's doesn't apply.
- **One user may have several logins.** Federation adds a command that links one more, so that is how someone moves to a
  provider.

### Ending access

- **Sign out everywhere** is Cognito's `AdminUserGlobalSignOut`. It stops refreshes at once, and with
  session tracking on it ends browser sessions too. But an access
  token already issued works until it expires, **up to 15 minutes**, as API Gateway doesn't check for
  revocation.
- **Faster:** removing the login's rows in jmail stops it within a minute, but for [live updates](PROTOCOL.md#live-updates).
- **Logging out** goes through Cognito's logout page. What a client has kept on the device is the client's to wipe,
  and core can't. Threads and bodies are sent `no-store`, so none is in the browser's HTTP cache.

### Getting back in after losing a passkey

Someone with AWS access does it. Cognito has no administrator call to delete a passkey, so the login is replaced, with
one command (step 2.8, tried in test on 2026-12-31). It works in every environment, prod too:

1. **Look first.** This changes nothing, and says who the user is and how many logins go:

   ```bash
   AWS_PROFILE=ses-mail make replace-login ENV=prod EMAIL=<the address they log in with> DRY_RUN=1
   ```

2. **Run it without `DRY_RUN=1`,** and type the environment's name when it asks. It deletes all the user's logins in
   Cognito, which also makes the lost passkey useless, and makes a new one with that address. Then, in one transaction,
   it links the new login to the user and removes the old ones.
3. **Give the person the password that it shows,** by a way that isn't jmail. It works once, within 7 days. Nothing is
   emailed, as that mail might go to the mailbox they can't open.
4. **They log in** with that password. Cognito asks for a new one, an authenticator app and a passkey. Then they find
   their mail as it was. They can delete the old passkey from their devices.

**Don't delete the old login by hand first.** Only that leads from the address to the user. If a device
was stolen, the login can be disabled in Cognito first, and the command still works.

**If it stops halfway,** run the command that it showed, with `USER=<the user's ID>`. That finishes it from anywhere.
If the login is gone and nobody has the ID, this lists every user's ID and name. It reads the whole table, which costs
cents for each GB:

```bash
AWS_PROFILE=ses-mail aws dynamodb scan --table-name jmail-core-prod-main \
  --filter-expression 'begins_with(PK, :user) AND SK = :meta' --projection-expression 'PK, #name' \
  --expression-attribute-names '{"#name":"name"}' \
  --expression-attribute-values '{":user":{"S":"USER#"},":meta":{"S":"META"}}'
```

The ID is what comes after `USER#`.

- **It refuses an address whose login belongs to another user,** or to nobody unless `USER` says whose it should be.
- **An access token from the old login** still passes API Gateway for up to 15 minutes, but reaches nothing in jmail.
- **Live updates:** a connection that is open already can hear the IDs of the account's changed threads for up to 24 hours,
  and nothing else of them. Accepted for now (the owner, 2026-12-31). Before accounts can be shared, this has to
  [change the channel's name](PROTOCOL.md#live-updates) too.
- **A login that exists already can't be linked yet.** Federation adds that: the person logs in once, gets nothing, and
  the operator links the `sub` that Cognito now shows. The command removes a federated login from jmail, but can't touch
  it at its provider.

**There is no code or invite that opens an existing mailbox,** so there is none to leak. Each person should add a second
passkey, so that this is rare.

### Limits

Each person has limits on what costs money, answered with [`rateLimited`](PROTOCOL.md#errors), and the whole API has a
throttle. Invite codes have at least 128 random bits, so guessing isn't practical.

- **Search: 200 an hour for each person in each account** (6.10), counted by the clock hour. So somebody can make 400 in a few
  minutes, around the end of an hour. Searches are counted and not what they cost, even those that only list a sender's mail, as
  [reranking](../SEARCH-DESIGN.md#6-rerank), at about US$0.002 each, will be nearly all of it. So a person can spend at most
  about US$0.43 an hour in an account.
- **Exports and uploads** get theirs with 9.5 and 12.3.

## A role for each function

Every Lambda has its own role, allowed only the calls it makes, by method and path. No function gets
`/sys/v1/types/<type>/*`.

| Role | May call in core |
| --- | --- |
| `jmail-email` `receive` | `addresses:resolve`, `messages:prepare`, `messages:commit`, and register its type's manifest |
| `jmail-email` `send` (0.3) | `addresses:resolve`, read a message or draft, `messages:prepare`, `messages:commit`, report an action |
| `jmail-email` `outcomes` (0.3) | Report an action |
| `jmail-email` `unsubscribe-start` | Read a message. It passes one address to `unsubscribe`, by a queue |
| `jmail-email` `unsubscribe` | Report an action. It [calls addresses that strangers chose](CLIENT-NEEDS.md#unsubscribing), so it can't read mail |
| Re-parsing, when it exists | Read a message, replace its content |
| The function that registers a type with no function of its own, such as a note | Register that type's manifest |
| The function that registers a [plugin](MODULES.md), later | Register its manifest. The plugin itself may call nothing |
| `ses-mail`'s canary | `messages:lookup` |

**In core, `may-listen` may only read `LOGIN#` rows,** as it decides who hears the [live updates](PROTOCOL.md#live-updates)
of an account. Only `api` and `ingest` may send those. No IAM policy can hold a sender to one account's channel, so there
core's own code alone keeps accounts apart. A mistake in it could show somebody else a thread's ID, and nothing more.

**`clock` may only read `ACCTS`, and send to one queue.** `jobs` takes each job from there, and does it with credentials for the rows
of the account that the message names, and no other's. A message has the account's ID and the name of the task.

So `receive`, which parses whatever strangers send, can add mail but can't read or rewrite any. **It can also replace
email's manifest,** since a type [registers itself](TYPE-CONTRACT.md#1-registration) (2026-12-30). Someone who took it over
could change email's words and settings, but never its `audience`, nor another type's manifest: AWS allows its role only
email's path, and core takes only email's manifest there. No function may bypass Object Lock. In core, only
`ingest`, `jobs` and `api` may call a plugin, by functions named `<repo>-<env>-module`.

## Delivery

The repos are public, and merging deploys to prod.

- **Prod's deploy role** can be used only from the protected `main` branch, through a protected GitHub
  environment. Test has its own role and environment.
- **Pull requests from forks get no AWS credentials,** and `pull_request_target` never runs a pull
  request's code.
- **Actions are pinned to a commit.** Dependency updates open pull requests by themselves but **never merge
  by themselves**, as some of the old repos allowed.
- **Terraform plans and account IDs are visible in public logs.** rdk's pipeline prints them, and they can't
  all be hidden (the owner, 2026-12-27). So no secret or private value may be in a Terraform input, output or
  resource.
- **Deletion protection** on prod's table and user pool. `make reset` refuses to run on prod.
- **Test's deploy role may only touch its own repo's test names,** such as `jmail-core-test-*`, and roles it
  creates must carry a boundary with the same limit. **Names don't work for API Gateway, Cognito, AppSync and
  CloudFront,** whose addresses hold a generated ID. For those the role needs rdk's `rdk:environment` tag, set
  to `test`, on the resource and on creating it, and can't change that tag.
- **The test role can't raise its own rights.** The deploy roles, the boundary policy and the GitHub trust
  are set up apart, outside those names. It can't remove or swap a boundary, and may pass only test roles.
  See the accepted risk below.

## Encryption

Everything is encrypted at rest with AWS-managed keys, and every bucket refuses plain HTTP. Customer
keys would add cost and a way to lose data, with little gain while one operator holds everything.

## Decisions

All by the owner, on 2026-12-26.

| | Decided |
| --- | --- |
| A. Deleting everything from an unlocked device | Exporting and closing an account need a login within the last 10 minutes. What is deleted for good is hidden at once, and [erased 7 days later](DATA-MODEL.md#deleting-for-good). That deleting needed the same login is superseded, [below](#recent-login) |
| B. Losing a passkey | [Someone with AWS access resets it](#getting-back-in-after-losing-a-passkey). Cognito does everything it can, and federation must stay possible |
| C. Test and prod in one AWS account | Together for now, kept apart by [names](README.md#environments-and-releases). **Separated before really going live** |
| D. DMARC failure when the sender's policy is `quarantine` | [Spam](EMAIL.md#what-email-supplies) |
| E. When the AI spending alarm goes off | The operator can [pause summaries by hand](README.md#background-work). Nothing pauses by itself |

### Recent login

**For exporting and closing an account,** core uses the token's `auth_time`. The app sends the user to Cognito with
`prompt=login`, which Cognito also passes to a provider. Refreshing a token doesn't change `auth_time`. To check for
each provider when federation comes: it may log someone in again without asking. Nothing else protects an export, while
closing an account also waits 7 days.

**Deleting for good needs none in core, by hand or by [a rule](RULES.md#deleting-for-good)** (the owner, 2026-12-29).
Whether to ask for one first is up to the client. In core, the 7 days are the protection.

## Accepted risks

- **Until go-live, test and prod share an AWS account.** Names and tags stop them colliding, but are a
  weaker wall than an account: one policy mistake in test could reach prod. **Separate them before prod
  holds mail that anyone relies on.**
- **A compromised core Lambda can reach every account.** Per-account credentials guard against bugs.
- **The operator can read everyone's mail.** Family members should be told.
- **Up to 50 excerpts for each search go to Oregon,** including mail others sent to that account.
- **`ses-mail` keeps raw mail for 90 days, and old versions 30 more,** even after jmail deletes it for
  good. It also logs subjects and tags files with them. The owner put data held there out of scope on
  2026-12-21.
- **A download link works for anyone who holds it,** for up to 10 minutes. Replies with links are sent `no-store`.
- **A hostile email can make a summary or a search order misleading.** Nothing acts on either.
- **Records of address changes outlive a closed account** by 90 days.
- **Cognito's own backup goes back one day.** On the Essentials plan it can
  [restore](https://docs.aws.amazon.com/cognito/latest/developerguide/user-pool-point-in-time-recovery.html) people,
  passwords and passkeys in the same pool, at no charge (from its documentation, not tried). It doesn't help
  if the pool itself is deleted, which means linking every person again by hand. Deletion protection is there
  against that, and rdk stops a deployment that would delete a protected pool.

## Before really going live

- Test and prod are in separate AWS accounts.
- The real code and AWS permissions have had a security review. This one was only on paper.
- jmail's own clients are shown to log out of Cognito's page [after each login](#sessions). Its page for adding
  a passkey doesn't ask for a fresh login, as was hoped here (tried on 2026-12-29).
- These have been tried on AWS, as its documentation doesn't settle them:
  - `auth_time` changes only with a real login, including a federated one.
  - Deleting a Cognito user stops its refresh tokens and browser session at once.
  - API Gateway's IAM check tells apart every path in the [role table](#a-role-for-each-function), such as
    `{id}:report`.
  - The tag conditions hold for every call Terraform makes.
  - What SES reports for an email with two `From` headers.
