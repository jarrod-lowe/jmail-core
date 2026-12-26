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
| Someone with a stolen token or device | [Sessions](#sessions), and decisions [A](#decisions-for-the-owner) and [B](#decisions-for-the-owner) |
| A compromised type Lambda | [A role for each function](#a-role-for-each-function) |
| A compromised core Lambda | **Little.** See [accepted risks](#accepted-risks) |
| A bad dependency or pull request | [Delivery](#delivery) |

## Sessions

- **Cognito:** no self sign-up. MFA is required, and passkeys need user verification and count as MFA only
  with `FactorConfiguration` set to `MULTI_FACTOR_WITH_USER_VERIFICATION`.
- **Access tokens last 15 minutes.** API Gateway checks signature and expiry but not revocation, so a
  revoked token works until it expires. Refresh tokens rotate.
- **"Sign out everywhere"** sets a "signed out before" time on the user row. `api` checks it with
  membership, against the token's `auth_time`, so it takes effect within a minute. It also revokes the
  refresh tokens.
- **The app's tokens don't carry the `aws.cognito.signin.user.admin` scope,** which would let a stolen
  token add its own passkey. Adding one goes through Cognito's own login pages (to check).
- **Logging out wipes local data:** the app keeps bodies in storage it controls and can clear, not in the
  browser's HTTP cache.
- **Limits for each user** on search, exports, uploads and invite attempts, answered with `rateLimited`,
  and a throttle on the whole API. Invite codes have at least 128 random bits.

## A role for each function

Every Lambda has its own role, allowed only the calls it makes, by method and path. No function gets
`/sys/v1/types/<type>/*`.

| Role | May call in core |
| --- | --- |
| `jmail-email` `receive` | `addresses:resolve`, `messages:prepare`, `messages:commit` |
| `jmail-email` `send` (0.3) | Read a message or draft, `prepare`, `commit`, report an action |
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
- Test must not be able to reach prod: decision [C](#decisions-for-the-owner).

## Encryption

Everything is encrypted at rest with AWS-managed keys, and every bucket refuses plain HTTP. Customer
keys would add cost and a way to lose data, with little gain while one operator holds everything.

## Decisions for the owner

**Open.** The recommendation isn't built into the other pages until the owner agrees.

| | Question | Recommendation |
| --- | --- | --- |
| A | Whoever holds an unlocked device can delete the whole mailbox for good, or export it. Object Lock doesn't help, as the purge bypasses it | Ask for a login within the last 10 minutes before deleting for good, exporting or closing an account. Hide deleted mail at once, but erase its files 7 days later, so that an operator can undo it |
| B | How does someone who loses their passkey get back in? | Two passkeys for each person, and an operator command that links a new login to the same user. No recovery by email to an address jmail hosts: a thief reading the mail could use it, and a locked-out owner couldn't |
| C | Test and prod share an AWS account, so a bad dependency running in test could reach prod | A separate AWS account for test. It has no charge of its own. The alternative is a permissions boundary, which is easier to get wrong |
| D | What happens to mail that fails DMARC when the sender's policy is `quarantine`? Today it arrives as normal | Put it in spam, as the sender's policy asks |
| E | AI spending has an alarm and no cap. What can the operator do when it goes off? | A switch, used by hand, that pauses summaries. Nothing pauses by itself |

## Accepted risks

- **A compromised core Lambda can reach every account.** Per-account credentials guard against bugs.
- **The operator can read everyone's mail.** Family members should be told.
- **Up to 50 excerpts for each search go to Oregon,** including mail others sent to that account.
- **`ses-mail` keeps raw mail for 90 days, and old versions 30 more,** even after jmail deletes it for
  good. It also logs subjects and tags files with them. The owner put data held there out of scope on
  2026-12-21.
- **A download link works for anyone who holds it,** for about 10 minutes.
- **A hostile email can make a summary or a search order misleading.** Nothing acts on either.
- **Records of address changes outlive a closed account** by 90 days.
- **Cognito has no backup.** Losing the pool means relinking every login by hand.
