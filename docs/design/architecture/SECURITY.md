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
| Someone on the internet with no login | The JWT check, invite-only accounts, throttling |
| A logged-in user after another account | Membership on every request, then credentials limited to one account |
| Someone with a stolen token or device | [Sessions](#sessions), and [decision A](#decisions) |
| A compromised type Lambda | [A role for each function](#a-role-for-each-function) |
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
- **One user may have several logins,** so moving to a provider means claiming an invite with the new one.

### Ending access

- **Sign out everywhere** is Cognito's `AdminUserGlobalSignOut`. It stops refreshes at once, but an access
  token already issued works until it expires, **up to 15 minutes**, as API Gateway doesn't check for
  revocation.
- **Faster:** removing the login's row in jmail stops it within a minute.
- **Logging out** goes through Cognito's logout page and wipes local data: the app keeps bodies in storage it
  controls, not in the browser's HTTP cache.

### Getting back in after losing a passkey

Someone with AWS access does it, with a written runbook. Cognito has no administrator call to delete a
passkey, so the login is replaced:

1. Delete the person's user in Cognito, which also makes the lost passkey useless.
2. Create a new one, in the console or CLI.
3. Run the command that makes an invite **for the existing jmail user**, marked to replace their old logins.
4. They log in and claim it. Their accounts and mail are untouched.

The invite is the normal one, with a user named in it. It works the same for any kind of login. Each person
should add a second passkey, so that this is rare.

### Limits

Each user has limits on search, exports and uploads, answered with `rateLimited`, and the whole API has a
throttle. Invite codes have at least 128 random bits, so guessing isn't practical.

## A role for each function

Every Lambda has its own role, allowed only the calls it makes, by method and path. No function gets
`/sys/v1/types/<type>/*`.

| Role | May call in core |
| --- | --- |
| `jmail-email` `receive` | `addresses:resolve`, `messages:prepare`, `messages:commit` |
| `jmail-email` `send` (0.3) | `addresses:resolve`, read a message or draft, `messages:prepare`, `messages:commit`, report an action |
| `jmail-email` `outcomes` (0.3) | Report an action |
| Re-parsing, when it exists | Read a message, replace its content |
| The type's deploy | Register its manifest |
| `ses-mail`'s canary | `messages:lookup` |

So `receive`, which parses whatever strangers send, can add mail but can't read or rewrite any. In core,
only `jobs` may bypass Object Lock.

## Delivery

The repos are public, and merging deploys to prod.

- **Prod's deploy role** can be used only from the protected `main` branch, through a protected GitHub
  environment. Test has its own role and environment.
- **Pull requests from forks get no AWS credentials,** and `pull_request_target` never runs a pull
  request's code.
- **Actions are pinned to a commit.** Dependency updates open pull requests by themselves but **never merge
  by themselves**, as some of the old repos allowed.
- **Terraform plans stay out of public logs,** as they show account IDs.
- **Deletion protection** on prod's table and user pool. `make reset` refuses to run on prod.
- **Test's deploy role may only touch `jmail-test-*` names,** and roles it creates must carry a boundary
  with the same limit. See the accepted risk below.

## Encryption

Everything is encrypted at rest with AWS-managed keys, and every bucket refuses plain HTTP. Customer
keys would add cost and a way to lose data, with little gain while one operator holds everything.

## Decisions

All by the owner, on 2026-12-26.

| | Decided |
| --- | --- |
| A. Deleting everything from an unlocked device | Deleting for good, exporting and closing an account need a login within the last 10 minutes. Mail deleted that way is hidden at once, and [erased 7 days later](DATA-MODEL.md#deleting-for-good) |
| B. Losing a passkey | [Someone with AWS access resets it](#getting-back-in-after-losing-a-passkey). Cognito does everything it can, and federation must stay possible |
| C. Test and prod in one AWS account | Together for now, kept apart by [names](README.md#environments-and-releases). **Separated before really going live** |
| D. DMARC failure when the sender's policy is `quarantine` | [Spam](EMAIL.md#what-email-supplies) |
| E. When the AI spending alarm goes off | The operator can [pause summaries by hand](README.md#background-work). Nothing pauses by itself |

**The recent login (A)** uses the token's `auth_time`. The app sends the user to Cognito with
`prompt=login`, so that an open session isn't simply reused. To check for each provider when federation
comes: it may log someone in again without asking. The 7 days protect the mail either way.

## Accepted risks

- **Until go-live, test and prod share an AWS account.** Names stop them colliding, but are a weaker wall
  than an account: one policy mistake in test could reach prod. **Separate them before prod holds mail that
  anyone relies on.**
- **A compromised core Lambda can reach every account.** Per-account credentials guard against bugs.
- **The operator can read everyone's mail.** Family members should be told.
- **Up to 50 excerpts for each search go to Oregon,** including mail others sent to that account.
- **`ses-mail` keeps raw mail for 90 days, and old versions 30 more,** even after jmail deletes it for
  good. It also logs subjects and tags files with them. The owner put data held there out of scope on
  2026-12-21.
- **A download link works for anyone who holds it,** for about 10 minutes.
- **A hostile email can make a summary or a search order misleading.** Nothing acts on either.
- **Records of address changes outlive a closed account** by 90 days.
- **Cognito has no backup.** Losing the pool means a new invite for every person.
