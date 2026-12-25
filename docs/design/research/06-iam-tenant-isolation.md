# 06: IAM-enforced per-account isolation (DynamoDB, S3, S3 Vectors, DSQL)

Question: can jmail use short-lived IAM credentials, scoped to one jmail
account, so that a bug in request code cannot read or write another account's
data? Can the same cover S3 and S3 Vectors? Is there a DSQL equivalent for C?

"Account" means a jmail account inside one AWS account. All docs fetched
2026-12-21.

## Verdict

- **Practical for Lambda code paths (B, C's API, D's command Lambda, all
  workers): yes.** Cost is one STS call per (warm execution environment,
  account) pair, cached; STS has no charge. Complexity is a small credential
  cache plus key-design rules. **High confidence.**
- **DynamoDB:** `dynamodb:LeadingKeys` with `ForAllValues:StringLike`
  supports a prefix match such as `acct_01J…#*`. It covers GetItem, Query,
  BatchGet/BatchWrite (every key in the batch) and each item of
  TransactWriteItems/TransactGetItems (including ConditionCheck). Scan cannot
  be scoped and must not be granted. **High.** That GSI queries are checked
  against the *index's* partition key is the natural reading but isn't
  stated in the docs: **medium, test it in a spike.**
- **S3: yes**, by object-ARN prefix plus `s3:prefix` for ListBucket.
  **High.**
- **S3 Vectors: yes, if each account has its own index.** The index is an
  IAM resource with its own ARN. A shared index with a metadata filter
  can't be scoped, because there is no condition key on filters. **High**
  on resources; **medium-high** that a policy variable or literal works in
  the index name, since that is the general IAM rule and the S3 Vectors docs
  show no example.
- **A (AppSync JS resolvers): mostly no.** Data sources sign with a fixed
  service role. `useCallerCredentials` exists, but only for Cognito
  identity-pool credentials, and it conflicts with the agreed auth model.
  **Medium.**
- **C (DSQL): no IAM row scoping and no RLS.** There are two partial
  equivalents: security-barrier views keyed on a per-transaction setting,
  or one cluster per account. See below.
- **Background services (Step Functions, Pipes, EventBridge) stay
  trusted.** Lambda workers inside the pipeline can scope themselves once
  they know the account.

**What it protects against:** a request handler that uses the wrong account
ID, forgets a key prefix, or builds a key from client input. **What it
doesn't:** a compromised Lambda. The base role can still mint credentials
for any account, so this is defence in depth against bugs, not a boundary
against an attacker inside the function.

## 1. Mechanism

### Option 1 (preferred): `sts:GetScopedCredentials` (new, 19 Nov 2026)

- Takes the caller's *temporary* credentials (a Lambda execution role
  session qualifies) and returns narrower credentials. The result is the
  intersection with an inline `Policy` of up to 2,048 characters. Identity
  is preserved, and up to 3 scope-down layers are allowed.
  `DurationSeconds` is 1–129,600 s but can't exceed the caller's remaining
  session lifetime (`InsufficientSessionLifetime`); omit it to inherit.
  Only Regional endpoints work, not the global one.
  [API ref](https://docs.aws.amazon.com/STS/latest/APIReference/API_GetScopedCredentials.html)
- Quota: **200 req/s per account per Region, separate** from the 600 req/s
  shared AssumeRole pool.
  [IAM/STS quotas](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_iam-quotas.html)
- No second role, no trust policy, no session tags, and no role-chaining
  cap. Put the account ID **literally** in the policy (resource ARNs and
  the `LeadingKeys` value). Go SDK v2 supports it.
- Caveat: it is 1 month old. Check that it's in ap-southeast-2 and in the
  Go SDK version you pin. Fall back to option 2 if not.

### Option 2: `sts:AssumeRole` + `sts:TagSession` into a `tenant-data` role

- The base role may only `sts:AssumeRole` and `sts:TagSession` on
  `tenant-data`. The trust policy requires `aws:RequestTag/jmailAccount`.
  The `tenant-data` policy uses `${aws:PrincipalTag/jmailAccount}`.
- Limits: 50 session tags; keys up to 128 characters, values up to 256;
  session policy up to 2,048 characters; minimum duration 900 s.
  Lambda-role → role is **role chaining, so 1 h maximum**. It draws on the
  shared 600 req/s STS quota.
  [quotas](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_iam-quotas.html)
- Policy variables work in the resource part of an ARN (after the fifth
  colon) and in string conditions. A missing tag matches nothing, so the
  policy fails closed.
  [policy variables](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_variables.html)

### Shared considerations

- **Cost:** STS calls are free (IAM and STS have no charge; long-standing,
  not re-checked today). **Latency:** one Regional STS round trip
  (expected ~10–50 ms, not measured) on the first request for an account in
  each warm environment. Cache by account ID until about 1 minute before
  expiry. At jmail's scale, call volume is negligible against the quotas.
- **Account IDs must not contain `*` or `?`**, and the policy must include
  a delimiter (`acct_X#*`, not `acct_X*`), or `StringLike` and ARN
  wildcards can match other accounts (`acct_1` vs `acct_10`). Cognito's
  ABAC page gives this warning explicitly.
  [Cognito ABAC](https://docs.aws.amazon.com/cognito/latest/developerguide/attributes-for-access-control.html)
- **Cognito identity pools plus principal tags** are an alternative for
  client-held credentials. Tags come from ID-token claims, so jmail
  account IDs would have to be immutable custom attributes. That breaks
  several accounts per user, shared accounts, and federated users being
  separate Cognito users (shared element 9). Not recommended.

## 2. DynamoDB detail

Source: [DynamoDB FGAC conditions](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/specifying-conditions.html).

- `dynamodb:LeadingKeys` is the partition key and requires `ForAllValues`.
  For a String key: "use `StringEquals`, or `StringLike` for a prefix
  match". So `"ForAllValues:StringLike": {"dynamodb:LeadingKeys":
  ["acct_01J…#*"]}` is supported. **Add `"Null": {"dynamodb:LeadingKeys":
  "false"}`**: `ForAllValues` is true when the key is absent (as in Scan),
  so without it an unkeyed request passes.
- **BatchGetItem / BatchWriteItem:** the condition sees every item's
  partition key. **TransactGet / TransactWrite:** "authorizes each item …
  separately" with that item's action (`GetItem`, `PutItem`, `UpdateItem`,
  `DeleteItem`, `ConditionCheckItem`). A per-account counter
  `acct_X#STATE` used as a ConditionCheck or Update is fine.
  **Grant `dynamodb:ConditionCheckItem`**, or transactions with checks fail.
- **Scan:** never grant it on the scoped session. Ops and repair jobs use
  the trusted role.
- **Indexes:** grant `table/T/index/*` as well. LSIs share the base
  partition key, so they're safe. For a GSI query, the key in the request
  is the index's partition key. The docs show index-ARN policies with
  `LeadingKeys` but never say "index PK" explicitly. Spike: query a GSI
  whose PK lacks the prefix and confirm AccessDenied.
- `dynamodb:Attributes`, `Select` and `ReturnValues` aren't needed for
  tenancy. Skip them: they force every key and index attribute to be listed
  and every read to use `SPECIFIC_ATTRIBUTES`.
- **Key-design constraints** that follow:
  1. Every base-table PK **and every GSI PK** that request code touches
     starts with `acct_<id>#`.
  2. Cross-account lookups stay outside the scoped session, in a separate
     "directory" table read with the base role: login identity → user,
     user → accounts plus membership, address → account, invites. The
     membership check runs on the base role, then the session is minted.
  3. Dedupe keys (Message-ID, SES ID) become `acct_<id>#DEDUP#…`, which is
     per-account anyway.
  4. **Change log:** `acct_<id>#CHG` / modseq and the counter
     `acct_<id>#STATE` fit as they are. The change-feed design is
     unaffected.
- Effect on candidates: **A's** "every message and thread in its own
  partition" (`MSG#id`) and **B's** "items keyed by entity" must become
  `acct_<id>#MSG#<id>`. Distribution is unchanged, since the ID is still in
  the key. **D's** `events` partition is already per account; its `views`
  rows need the prefix.

## 3. S3

- Objects: `arn:aws:s3:::jmail-raw-prod/acct_<id>/*` (literal, or
  `${aws:PrincipalTag/jmailAccount}`). ListBucket on the bucket ARN with
  `"StringLike": {"s3:prefix": ["acct_<id>/*"]}`. The shared design
  already prefixes keys by account. [policy variables
  page, S3 examples](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_variables.html)
- **Presigned PUT/GET signed with the scoped session**: the URL can do only
  what the signer can, and it **expires when the credentials expire**,
  whatever `ExpiresIn` says. Use a session lifetime of at least the URL
  expiry, or URLs fail early.
  [presigned URLs](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html)
- **CloudFront signed cookies or URLs** don't use IAM; OAC reads S3 with
  CloudFront's identity. The equivalent control is the **custom policy's
  resource URL** (`https://files…/acct_<id>/*`) written by the signer.
  That is application code, so put the signer behind the same membership
  check and unit-test that the policy resource always comes from the
  verified account. No IAM backstop is possible here.
- Purge and Object Lock bypass, lifecycle and replication stay trusted.

## 4. S3 Vectors

Sources: [service authorization reference](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazons3vectors.html), [access management](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-access-management.html), [limits](https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-limitations.html).

- `Index` is a resource type:
  `arn:aws:s3vectors:${Region}:${Account}:bucket/${Bucket}/index/${IndexName}`.
  QueryVectors, PutVectors, GetVectors, DeleteVectors and ListVectors are
  all index-scoped.
- **QueryVectors with a metadata filter or `returnMetadata` also needs
  `s3vectors:GetVectors`**, so grant both on the account's index.
- Condition keys: only tags (`aws:ResourceTag`,
  `s3vectors:VectorBucketTag`), `sseType` and `kmsKeyArn`. **Nothing on
  filters or keys**, so a shared cross-account index can't be IAM-scoped.
  The shared design (element 7) already has one index per account, so this
  works.
- Scope with `…/index/acct-<id>` (literal or principal-tag variable), or
  with `aws:ResourceTag/jmailAccount` set when the index is created. The
  limit is 10,000 indexes per vector bucket and 10,000 buckets per Region.
- Check index naming rules (believed to be lowercase letters, digits,
  hyphens and dots, 3–63 characters; not verified today). The account ID
  format must fit them, which argues for lowercase IDs.
- The API front's search can use the scoped session. The index-worker
  (PutVectors) can too, after resolving the account. CreateIndex and
  DeleteIndex stay trusted.

## 5. Fit per candidate

| | Request-path scoping | Notes |
| --- | --- | --- |
| **A** | ❌ in practice | AppSync DynamoDB and HTTP data sources sign with the data source's service role. `DynamodbDataSourceConfig.useCallerCredentials`: "Set to TRUE to use Amazon Cognito credentials with this data source" ([API ref](https://docs.aws.amazon.com/appsync/latest/APIReference/API_DynamodbDataSourceConfig.html)). It needs clients on AWS_IAM auth with identity-pool credentials plus principal tags, which conflicts with element 9. Its behaviour with APPSYNC_JS pipelines and transactions isn't documented (low confidence). There is no equivalent for the S3 Vectors HTTP data source. **What A can do instead:** a mandatory first pipeline function that resolves membership and sets `ctx.stash.acct`, every key built by one helper from the stash, a lint or test that fails any resolver reading `ctx.args` into a key, and the `acct_` prefix design so a later move to Lambda can add IAM scoping. Lambdas in A (`api-assist` presign/cookies, `normalise`, `thread-people`) can use the scoped-session pattern. |
| **B** | ✅ | One `api` Lambda: verify membership with the base role, get scoped credentials for the account (cached), build per-request DynamoDB, S3 and S3 Vectors clients from them. Workers do the same after resolving the account from the message (FIFO group = account). This is the natural fit and could replace the `AccountScope`-in-code ⚠️ with an IAM-backed ✅ for DynamoDB, S3 and vectors. |
| **C** | ⚠️ different mechanism | IAM only authorizes `dsql:DbConnect` to a cluster. See §6. S3 and vectors scoping as in B. |
| **D** | ⚠️ split | The command Lambda and projector writes can be scoped as in B. Reads go through AppSync resolvers, as in A, so they stay convention-only. The KEK covers `events` only (review finding). |
| **Pipeline** | trusted | Step Functions, Pipes and EventBridge use fixed service roles. Step Functions' per-task `Credentials` takes a role ARN, so per-account scoping would need a role per account, which isn't practical. Keep them trusted and minimal. Lambda steps in them (intake after address → account, index-worker, purge-per-account) can mint scoped sessions. The address → account resolver and purge's Object Lock bypass remain trusted by design. |

## 6. Candidate C: is there a DSQL equivalent?

### (a) Row-level security: still not supported

The DSQL `CREATE VIEW` page: "Aurora DSQL does not currently support
row-level security, but [`security_barrier`] will still force the view's
`WHERE` conditions … to be evaluated first."
[CREATE VIEW](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/create-view.html).
A Jan 2026 hands-on test got "unsupported" for `ENABLE ROW LEVEL SECURITY`
([Classmethod](https://dev.classmethod.jp/articles/dsql-rls-unsupport/)).
**High confidence.**

### (b) Roles, grants, views and functions: an RLS approximation is possible

- `AWS IAM GRANT dbrole TO 'arn:aws:iam::…:role/X'` maps an **IAM role ARN**
  to a DB role. `dsql:DbConnect` connects as a custom role;
  `dsql:DbConnectAdmin` connects as `admin`. Normal `GRANT … ON SCHEMA /
  TABLES` work.
  [DB and IAM roles](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/using-database-and-iam-roles.html)
- **A DB role per jmail account is not practical**: the mapping is by IAM
  role ARN, and `GetScopedCredentials` keeps the same ARN, so you would
  need one IAM role per account. That's 1,000 roles by default, 10,000 at
  most ([quotas](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_iam-quotas.html)),
  each with a matching DB role.
- **Workable approximation (C1):**
  - Base tables sit in a schema owned by a `jmail_owner` role. The app's DB
    role (`jmail_api`) gets **no** grants on those tables, only on
    views in an `app` schema.
  - Each view is `WITH (security_barrier) … WHERE account_id =
    current_setting('jmail.account')::uuid WITH CASCADED CHECK OPTION`.
  - Simple single-table views are automatically updatable. `CHECK OPTION`
    blocks inserts or updates into another account.
  - Owner-rights views (the default, not `security_invoker`) let
    `jmail_api` reach base rows only through the filter.
  - Writes that need joins go through `SECURITY DEFINER` SQL functions,
    which are supported (SQL language only, no `LEAKPROOF`).
    [CREATE FUNCTION](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/create-function-syntax-support.html)
  - The API sets `SET LOCAL jmail.account = '<id>'` at the start of each
    transaction. With no setting, `current_setting` errors, so it fails
    closed. AWS's own example uses `current_setting('app.department')`,
    which suggests custom settings work. **Medium: confirm in a spike.**
  - Strength: equal to the DynamoDB scoped session against bugs (forgotten
    `WHERE`, wrong join), weaker against a compromised Lambda (it can `SET`
    any account). Cost: about a dozen views, plus migration discipline.
    Count against the 5,000 views limit is trivial.
  - DSQL now also supports PL/pgSQL triggers and procedures
    ([migration guide](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/working-with-postgresql-compatibility-unsupported-features.html)),
    which C's "triggers avoided" note predates. That's not needed here.

### (c) One DSQL cluster per jmail account (C2)

- **Standing cost: none.** Pricing is DPUs plus storage, and idle clusters
  incur no DPU charge. PITR storage and restores are billed separately per
  GB. **The free tier (100k DPU + 1 GB a month) is per AWS account**
  ("per management account" in Organizations), **not per cluster**, so
  splitting doesn't multiply it, though total DPU usage stays roughly the
  same. [pricing](https://aws.amazon.com/rds/aurora/dsql/pricing/)
  (Sydney prices not shown on the page.)
- **Quota: 20 single-Region clusters per Region by default, adjustable**
  through Service Quotas, with no published ceiling. Other limits per
  cluster: 100 connections/s, 10,000 connections, 60-minute connections.
  [quotas](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/CHAP_quotas.html)
- **IAM:** `dsql:DbConnect` takes the cluster ARN
  `arn:aws:dsql:${Region}:${Account}:cluster/${Identifier}` and the
  condition key `aws:ResourceTag/${TagKey}`.
  [service authorization reference](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonauroradsql.html).
  The identifier is generated by AWS, so a principal-tag variable can't
  build the ARN from the account ID. Instead, tag each cluster
  `jmailAccount=<id>` and use `"StringEquals":
  {"aws:ResourceTag/jmailAccount": "${aws:PrincipalTag/jmailAccount}"}`,
  or put the literal cluster ARN in the `GetScopedCredentials` policy.
  This is a real IAM boundary per account, the strongest of all options.
- **Operations:** an account → cluster endpoint map lives in the directory
  store. Each Lambda environment holds one connection per active account,
  recycled within 60 minutes. Account creation becomes a `CreateCluster`
  plus a schema bootstrap (asynchronous, seconds to minutes). **Migrations
  fan out to N clusters**: one DDL per transaction, a version table per
  cluster, a tolerated mixed-version window, and a re-runnable migrator.
  Deploys get slower and partial failure becomes a normal state.
  Cross-account ops queries need fan-out. PITR is per cluster
  (configurable 1–35 days per research 05), and restores are per account,
  which is a plus. Hard delete of an account becomes `DeleteCluster`, plus
  a wait for PITR to age out.
- Users, logins, address map and invites still need one shared store,
  either a "directory" cluster or DynamoDB.

### (d) A schema per account (C3): not viable

The hard limits are 1,000 schemas and **1,000 tables per database**, not
adjustable ([quotas](https://docs.aws.amazon.com/aurora-dsql/latest/userguide/CHAP_quotas.html)).
C has about 13 tables, so the ceiling is about 75 accounts, and it brings
the same migration fan-out as C2 without the IAM boundary.

### Recommendation for C

Use **C1 (security-barrier views + `SET LOCAL jmail.account`)** as the
default. It's cheap, works in one cluster, and is comparable to what B gets
from scoped DynamoDB sessions against bugs. Combine it with scoped sessions
for S3 and S3 Vectors.

Consider **C2 (a cluster per account)** only if the account count will stay
small (tens) and you value an IAM-enforced boundary, per-account restore
and delete-by-drop more than single-step migrations. Raise the 20-cluster
quota first.

Don't use C3.

## 7. Recommendation and minimal pattern

Practical, and worth adopting in B (and in C and D's Lambdas). Minimal
pattern:

1. The **base role** (Lambda execution role) gets: the directory table
   (logins, memberships, address map, invites) read/write;
   `sts:GetScopedCredentials`; and the data grants below, *because*
   `GetScopedCredentials` can only narrow what the caller has. With
   option 2, grant instead only `sts:AssumeRole` and `sts:TagSession` on
   `tenant-data`, which holds the data grants, so the base role cannot
   touch tenant data directly. That is stronger separation at the price of
   a second role and the role-chaining cap.
2. Per request: authenticate → check membership with the base role → get
   cached scoped credentials for `acct_<id>` → **all tenant data clients
   are built only from those credentials** (one constructor;
   lint-ban the raw SDK clients in feature packages).
3. Scope-down policy, about 1 KB, filled in with the account ID:
   - DynamoDB: Get, Query, Put, Update, Delete, BatchGet, BatchWrite and
     ConditionCheckItem on `table/jmail-*` and `table/jmail-*/index/*`,
     with `ForAllValues:StringLike LeadingKeys ["acct_<id>#*"]` and
     `Null LeadingKeys false`.
   - S3: GetObject and PutObject on `bucket/acct_<id>/*`; ListBucket with
     `s3:prefix`.
   - S3 Vectors: Query, Get, Put, Delete and List on
     `index/acct-<id>`.
4. **Spikes** (about half a day). *Superseded 2026-12-25: the first two are now
   [checks for the build](../ARCHITECTURE-CANDIDATES.md#checks-for-the-build), and
   the DSQL one is spike 8, if C is chosen.*
   - GSI `LeadingKeys` behaviour.
   - `GetScopedCredentials` in ap-southeast-2 and the Go SDK, and its p50
     latency.
   - S3 Vectors index-ARN scoping and naming.
   - For C, `SET LOCAL` with a custom setting and an updatable
     security-barrier view on DSQL.

Cost: about 10–50 ms on the first request per account per warm environment
(an estimate), $0. Code: a credential cache, one client factory, the key
prefix rule, and a directory table. Doc impact: shared element 9 should name
the directory/tenant split, and the isolation row in REVIEW.md could become
✅ (IAM-backed) for B, stay ⚠️ for A and D's reads, and read "⚠️ views plus
setting, or ✅ cluster per account" for C.
