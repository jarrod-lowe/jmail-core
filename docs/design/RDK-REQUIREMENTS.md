# What jmail needs from rdk

The requirements for extending [rdk](https://github.com/jarrod-lowe/rdk), in the order jmail needs them. It is
for whoever builds the rdk side. Written 2026-12-27 against rdk v0.1.0 (`main` at `7a5b876`), with AWS's
behaviour taken from its documentation and the Terraform provider at 6.75.0. **None of it has been tried on
AWS.**

The [implementation plan](IMPLEMENTATION-PLAN.md) says what jmail does with each one, and the numbers (R1,
4.1 and so on) are the same in both. This page is the one to follow for what each must do.

- **"Must" is a requirement.** "Take care" is what AWS or Terraform does that could catch you out.
- **How to do it is rdk's choice:** names of kinds and fields, and whether two items become one kind.
- **Before** is the jmail pull request that can't start without it.

## In order

| | What | New kind? | Before |
| --- | --- | --- | --- |
| **Goal 1** | **The base works, and is fast enough** | | |
| [R1](#r1-standard-code-checks) | Standard code checks | No, pipeline | 1.1 |
| [R2](#r2-deploy-roles-that-cant-read-data) | **Deploy roles that can't read data** | No, bootstrap | 1.1 |
| R3 | A tagged release | – | **Done:** v0.1.0 |
| [R4](#r4-http-api) | HTTP API | Yes | 1.4 |
| [R5](#r5-tests-after-a-deploy) | Tests after a deploy | No, pipeline | 1.4 |
| [R6](#r6-dynamodb-table) | DynamoDB table | Yes | 1.5 |
| [R7](#r7-lambda-plain-settings) | `lambda`: plain settings | No | 1.6 |
| [R8](#r8-lambda-limited-credentials) | `lambda`: limited credentials | No | 1.6 |
| **Goal 2** | **Log in and call the API** | | |
| [R9](#r9-user-pool) | User pool | Yes | 2.1 |
| [R11](#r11-http-api-login-tokens) | HTTP API: login tokens | No | 2.3 |
| [R12](#r12-published-address) | Published address | Yes | 2.7 |
| **Goal 3** | **A real email comes back from the API** | | |
| [R13](#r13-s3-bucket-versions-lifecycle-and-narrower-grants) | `s3-bucket`: versions, lifecycle, narrower grants | No | 3.4 |
| [R14](#r14-queue) | Queue | Yes | 3.11 |
| [R15](#r15-alarm) | Alarm | Yes | 3.11 |
| [R16](#r16-calling-another-repos-api) | Calling another repo's API | No | 3.17 |
| [R10](#r10-values-that-differ-by-environment) | Values that differ by environment | No | 3.22 |
| **Goals 4 and 5** | Nothing new | | |
| **Goal 6** | **Find things** | | |
| [R17](#r17-table-stream) | Table: stream | No | 6.1 |
| [R18](#r18-event-bus) | Event bus | Yes | 6.1 |
| [R19](#r19-table-to-bus-link) | Table-to-bus link | Yes | 6.1 |
| [R20](#r20-event-rule) | Event rule | Yes | 6.1 |
| [R21](#r21-vector-bucket) | Vector bucket | Yes | 6.2 |
| [R22](#r22-lambda-ai-models) | `lambda`: AI models | No | 6.2 |
| [R23](#r23-schedule) | Schedule | Yes | 6.5 |
| **Goal 7** | **Summaries** | | |
| [R24](#r24-queue-delay) | Queue: delay | No | 7.1 |
| [R25](#r25-queue-pausing) | Queue: pausing | No | 7.4 |
| **Goal 8** | **Never lose one** | | |
| [R26](#r26-dashboard) | Dashboard | Yes | 8.5 |
| [R27](#r27-s3-bucket-object-lock) | `s3-bucket`: Object Lock | No | 8.7 |
| [R28](#r28-table-backups-and-protection) | Table: backups and protection | No | 8.7 |
| [R29](#r29-table-using-a-restored-copy) | Table: using a restored copy | No | 8.9 |
| **Goal 9** | **Delete for good, and export** | | |
| [R30](#r30-state-machine) | State machine | Yes, if wanted | 9.2 |
| [R31](#r31-s3-bucket-deleting-locked-files) | `s3-bucket`: deleting locked files | No | 9.2 |

Goals 6 and 5 can swap, and so can 7 and 8, so their items can too. **R1 and R2 can be built at the same time
as each other, and so can R4, R6, R7 and R8.**

## For every item

1. **Narrow grants, by name.** Each kind offers grants such as "read" or "send", and a function gets only what
   it declares. A new grant is in the permissions boundary too.
2. **Later features are switched on in place.** Turning one on must never replace a table, bucket, queue or
   user pool that holds data. An rdk test should fail if a plan would.
3. **Nothing with data in it is deleted by an apply.** Removing the definition of one that isn't empty fails,
   as `s3-bucket` does today.
4. **The deploy roles can manage it, in its own project and environment only,** by name or by rdk's tags. Some
   things below can't be tagged. Say what holds those.
5. **The permissions still fit.** IAM allows 10,240 characters of inline policy on a role and 6,144 in the
   boundary.
6. **Nothing private goes in Terraform.** Plans are public.
7. **It is encrypted at rest** with AWS's own keys, unless this page says otherwise.
8. **It has been deployed live in the Sandbox,** as rdk's own rules ask, before jmail uses it.

## Goal 1: the base works, and is fast enough

### R1. Standard code checks

**Why:** every rdk project needs the same checks, and today rdk checks only that its generated files are up to
date.

**Must:**

1. Run on every pull request, and again on `main` before anything deploys. A failure stops the deploy.
2. Check formatting, lint, unit tests, known vulnerabilities in dependencies, and committed secrets.
3. Cover **every Go module in the repo.** `jmail-core` will have at least three: its own, `contract` and
   `typekit`.
4. Lint Markdown.
5. Run on a laptop with one command, using the same tools at the same versions.
6. Need no AWS credentials, and work on a pull request from a fork.
7. Leave room for a project's own checks, which `pre-build` may already give. 1.2, 2.6 and 3.1 each add one.

**Take care:** a newly published vulnerability can fail a build that hasn't changed. It should say so plainly,
as it will block an urgent fix.

**Done when:** one bad example of each kind fails, in each module.

### R2. Deploy roles that can't read data

**Why: this is the most serious item, and it comes before any bootstrap in the account that holds
`ses-mail`.** Both roles have AWS's `ReadOnlyAccess`, for the whole account, and any branch in the repo can use
the plan role before a merge. rdk's own release notes warn of it. There it reaches:

- every stored email, in S3
- Gmail's login tokens, in SSM. They are encrypted, but **the default key lets anyone in the account who may
  read the parameter decrypt it**
- later, all of jmail's own tables, files, vectors and logs.

**Must** refuse these to both roles, whatever `ReadOnlyAccess` allows now or later:

| Service | Refuse | Except |
| --- | --- | --- |
| S3 | Reading objects and their versions | This project's own Terraform state |
| DynamoDB | Reading rows (`GetItem`, `BatchGetItem`, `Query`, `Scan`, PartiQL) and stream records | – |
| SSM | Reading parameters | Published addresses ([R12](#r12-published-address)) |
| CloudWatch Logs | Reading events, and running queries | – |
| S3 Vectors | Getting, listing and querying vectors | – |
| SQS | Receiving messages | Already refused |
| Step Functions | Reading the history of a run, which holds its inputs | – |
| Cognito | Listing and reading users | – |
| Secrets Manager, KMS | Reading a secret, decrypting | Not in `ReadOnlyAccess` today. Refuse them anyway |

**Take care:**

- **Terraform must still work.** Describing a table, reading a bucket's settings and reading a function are
  needed, and hold no mail.
- **The apply role also runs the hooks.** The tests in [R5](#r5-tests-after-a-deploy) must not need any of this
  back.
- An allowlist of what each kind needs is the better end state. rdk's backlog has it. Refusing is enough to
  start.

**Done when:** in an account with another project's data, both roles are refused an object, a row, a parameter
and a log line, and a plan and an apply still succeed.

### R4. HTTP API

**Why:** it is how everything reaches core: people on `/v1/*`, other repos on `/sys/v1/*`.

**Must:**

1. Be an API Gateway HTTP API (`apigatewayv2`), not a REST API.
2. Send each route to a function. A route is a method, or any method, and a path, with `{name}` and
   `{name+}` parts. Different routes may go to different functions.
3. **Give every route a login type, with no default.** Leaving it out is an error, so nothing is public by
   accident. IAM comes first, and login tokens in [R11](#r11-http-api-login-tokens). One API has both.
4. Limit requests a second and bursts, for the whole API and for a route.
5. Grant "call" for **named methods and paths only,** on this API only.
6. Give out its URL and its ID, for [R5](#r5-tests-after-a-deploy) and [R12](#r12-published-address).
7. Refuse routes that overlap in a way AWS would settle silently, or say which wins.
8. Never log a query string, a header or a body, if it logs requests.

**Take care:**

- **`execute-api:Invoke` has no tag conditions, and the API's ID isn't known at bootstrap.** So the boundary
  can only allow calls broadly, and the exact ID has to be in each function's own policy. A test should prove
  that.
- Routes and authorizers can't be tagged. APIs and stages can.
- **HTTP APIs have no resource policy,** so a caller in another account must first assume a role in this one.
  That matters [later](#later).

**Done when:** a signed call reaches the function, an unsigned one is refused, and a role granted one route is
refused another.

### R5. Tests after a deploy

**Why:** a failing `post-apply` hook in test already holds back prod, so that is where jmail's tests run. Today
the hook gets only the environment's name, type, account and Region.

**Must:**

1. Tell the hook the addresses of the project's own resources: the API's URL now, and later the login address,
   client IDs and names. A file is better than many variables.
2. Give the tests **an identity with declared grants,** like a function's: "may call these routes", and later
   [another repo's API](#r16-calling-another-repos-api). A role rdk makes, which the hook assumes, would do it.
3. Not give that identity anything else. The apply role itself needs no right to call the API.
4. Run in every environment, prod too. The hook knows which it is in.
5. Offer the same tests from a laptop, for someone allowed to use that identity.

**Done when:** a test that fails in test stops prod's deploy, and the identity is refused a route it wasn't
given.

### R6. DynamoDB table

**Must:**

1. Have a partition and a sort key, both strings, whose names the definition sets. jmail uses `PK` and `SK`.
2. Optionally name an attribute for expiry (TTL).
3. Bill per request.
4. Grant "read" (`GetItem`, `BatchGetItem`, `Query`, `ConditionCheckItem`) and "read and write" (those, plus
   `PutItem`, `UpdateItem`, `DeleteItem`, `BatchWriteItem`). Transactions use the same permissions.
5. **Never grant `Scan` or PartiQL,** and say in the kind's documentation that this is on purpose.
6. Give the function the table's name.

**Not needed:** indexes of either kind, provisioned capacity, global tables.

**Later, and in place:** [stream](#r17-table-stream), [backups](#r28-table-backups-and-protection), and [a
restored copy](#r29-table-using-a-restored-copy). Leave room for the last when choosing how the table is named.

**Done when:** a function with "read and write" can do a transaction, and is refused a scan.

### R7. `lambda`: plain settings

**Must:**

1. Take plain names and values in the definition, given to the function as environment variables.
2. Refuse a name that clashes with one from a connection or one that Lambda reserves.
3. Say in the field's documentation that values are public.

### R8. `lambda`: limited credentials

**Why:** jmail checks who you are, then does the work with credentials limited to one account's rows, so a bug
can't reach another person's mail.

**Must:**

1. Let a function call `sts:GetScopedCredentials`, by declaring it. It isn't given to every function.
2. Allow it in the boundary.

**Take care:**

- **Limited credentials can never do more than the function's own role,** so this grant is safe to give. But a
  function that may also `sts:AssumeRole` can step round the limit. rdk should refuse both together.
- It works only on a Regional STS address, not the global one.
- The limiting policy is at most 2,048 characters, which is jmail's to fit.
- AWS doesn't document using it with DynamoDB's `LeadingKeys`. jmail's PR 1.6 tests that.

**Done when:** a function with the grant gets credentials, and one without is refused.

## Goal 2: log in and call the API

### R9. User pool

**Why:** Cognito does all of jmail's login, so every setting has to be right, and most are hard to change once
people have passkeys.

**Must** make a user pool, its login address, a resource server and its app clients:

| Setting | Value | In Terraform 6.75.0? |
| --- | --- | --- |
| Plan | Essentials | Yes |
| Login pages | Managed login version 2, with Cognito's default look | Yes. **The pages don't work until a branding resource exists for each client** |
| Sign-up | By an administrator only | Yes |
| MFA | Required, with authenticator codes. No SMS | Yes |
| Passkeys | On, user verification required, for the login page's own domain | Yes |
| **Passkeys count as MFA** | `MULTI_FACTOR_WITH_USER_VERIFICATION` | **No** |
| Account recovery | `admin_only` | Yes |
| **Issuer** | Type `UPDATED`, before anyone logs in | **No** |
| **Session tracking** | On, with the client's `SSOSession.MaxValidityMinutes` at 0 | **No** |
| Access tokens | 15 minutes | Yes |
| Refresh tokens | Rotate, with a short grace period | Yes |
| Our own scope | On a resource server | Yes |
| Deletion protection | On in prod | Yes |

**App clients.** Two sorts, each declared with its scopes:

1. **For a person:** no secret, authorization code with PKCE, a list of return addresses (`localhost` for the
   command line). Never the `aws.cognito.signin.user.admin` scope, with which a stolen token could add its own
   passkey.
2. **For a machine:** the client credentials grant, with a secret that AWS makes. The tests after a deploy use
   it ([why](#the-test-login)).

**Grants:** "manage users" (create, delete, sign out everywhere), and for the test identity "read this machine
client's secret". **Outputs:** the issuer, the login address and the client IDs.

**Take care:**

- **CloudFormation supports all three settings that Terraform lacks** (`WebAuthnFactorConfiguration` and
  `IssuerConfiguration` on the pool, and an attachment resource each for the pool's and the client's session
  settings). So the module could make the pool through `aws_cloudformation_stack` or the `awscc` provider. **I
  suggest one of those** over a script that calls the API afterwards. From the provider's source, any change to
  MFA would send the passkey setting without its factor, and Cognito would go back to counting a passkey as one
  factor.
- **If a setting can't be applied, the deploy must fail.** A pool that quietly lacks one looks the same.
- `UPDATED` changes the issuer's address, which [R11](#r11-http-api-login-tokens) must use.
- Changing how usernames work replaces the pool in Terraform, and with it every login. Refuse that.
- The login address is a name shared by everyone in the Region, so it can be taken already.
- No triggers. jmail listens to nothing in Cognito, so that other login providers can be added later.

**Done when:** a script reads every setting in the table back from AWS, and someone can add a passkey and log in
with nothing else.

#### The test login

The plan first had a function that returned a token for a made-up test user, in test only. **That can't work,
for two reasons:**

- **Tokens from Cognito's API never carry our own scope.** Only the login pages and the client credentials grant
  give one, short of adding a trigger.
- rdk makes the same resources in every environment, by its own rules, so a route can't exist only in test.

**A machine client fixes both.** Its tokens have our issuer and scope, so the API treats them like any other. It
exists everywhere, but like any login it reaches nothing until it is linked to a jmail user, and only test
links it. In prod it gets `forbidden`, which the tests there check. It costs $0.00225 for each token.

Its secret ends up in Terraform's state, which any branch can read through the plan role. That is acceptable
only because it opens nothing but test's made-up user. So **never link it to a real one.**

To check when building it: the `sub` in such a token, and that it has no login time, so the tests can't do the
three actions that need a recent login.

### R11. HTTP API: login tokens

**Must:**

1. Let a route accept tokens from a [user pool](#r9-user-pool) in the same project, naming the clients allowed.
2. **Require a scope on every such route.** Without one, API Gateway also accepts ID tokens.
3. Use the pool's real issuer address, `UPDATED` included.
4. Pass the token's claims to the function.
5. Later, in place: accept a second issuer.

**Done when:** no token, an expired one, an ID token and one without the scope are each refused.

### R12. Published address

**Why:** repos find each other's entry points through SSM, and never touch each other's storage.

**Must:**

1. Publish outputs of the project's own resources, as plain SSM parameters under `/<repo>/<env>/`, such as
   `/jmail-core/<env>/api-url`. Never a `SecureString`.
2. Accept only addresses and IDs that a kind gives out, not free text.
3. Read one that another repo published, including one that rdk didn't make, such as `ses-mail`'s.
4. **Still deploy when that one doesn't exist yet.** The function is told that it is missing, and gets no
   permission. The next deploy picks it up.
5. Map this environment to the other repo's, if the names differ.
6. Let the plan role read exactly these parameters, and no others in the account.

**Take care:**

- Terraform's data source for one parameter fails if it is missing. Listing a path should give an empty list
  instead (to check).
- An address that changes reaches its readers only when they next deploy. Say so in the documentation.

**Done when:** the reader deploys before the publisher, then again after it, and works.

## Goal 3: a real email comes back from the API

### R13. `s3-bucket`: versions, lifecycle and narrower grants

**Must:**

1. Turn on versioning, in place.
2. Take lifecycle rules by prefix and age: delete, move to a cheaper class, delete old versions after some days,
   and clear unfinished uploads.
3. **Refuse plain HTTP,** always. The kind doesn't today.
4. Offer grants narrower than today's, where `write-only` and `read-write` both include deleting:
   - "add" (put, with no delete) and "delete", apart
   - any grant limited to a prefix.

**Take care:**

- Upload and download links are signed by a function, so they can do only what that function may. No extra grant
  is needed.
- Versioning and lifecycle must come after the bucket's access control by tag, as the module's comments say.
- Access from a browser (CORS) waits for the UI.

**Done when:** a function with "add" on one prefix can't delete, or write elsewhere.

### R14. Queue

**Must:**

1. Be a standard SQS queue with **its own dead-letter queue, always.** Both keep messages for 14 days.
2. Take how many tries before a message is set aside. jmail uses 5.
3. Trigger a function, declared by the queue: how many messages at once, how long to wait for more, and the most
   functions running together.
4. Report failures one by one (`ReportBatchItemFailures`), always. `lambda` needs `SQSEventResponse` as an
   output type, which it doesn't have.
5. Set the visibility timeout itself, from the function's: at least 6 times it, plus the wait.
6. Grant "send", to the main queue only.
7. **Let something in another repo send to it, by name,** such as `ses-mail`'s EventBridge rule. The queue's
   owner says who.
8. Work with no function attached. `unrouted` is only for an operator to look at.
9. Give out its address and ARN, to publish.

**Take care:**

- **The most functions running together can't be 1.** AWS's lowest is 2.
- A queue that another account or an EventBridge rule sends to needs either a policy naming that rule, or a role
  that the rule uses. The rule may not exist yet when the queue is made.
- Keep the message's age in mind: moving to the dead-letter queue doesn't restart the 14 days.
- rdk's backlog already has most of this under "Queues: what was learned".

**Later, and in place:** [delay](#r24-queue-delay) and [pausing](#r25-queue-pausing).

**Done when:** in a batch of three where one fails, only that one comes back, and it ends in the dead-letter
queue after five tries. Any sender not named is refused.

### R15. Alarm

**Must:**

1. Watch one of these in the same project, by the resource's name:
   - how many messages a queue or its dead-letter queue holds, or the age of the oldest
   - a function's errors, throttles or time taken
   - how often a pattern appears in a function's log
   - from 6.5 on: **a number in a log line,** such as the day's or month's spending so far.
2. Take a limit and a period.
3. Say what no data means, with a sensible default for each. For errors, no data is good. For something that
   should happen every day, it is the fault.
4. Tell one topic for each environment, when it goes off and when it clears.
5. **Leave the topic's subscribers alone.** The owner adds an email address by hand, so it is never committed,
   and no deploy may remove it or replace the topic.
6. Never put log text in the alarm. It has names and numbers only.

**Take care:**

- **An alarm can't publish to a topic encrypted with SNS's default key,** and it fails quietly. Leave the topic
  unencrypted, which is fine as it holds no private data, or use a key of its own.
- A log pattern with no matching lines gives no data, unless it has a default value of 0.

**Done when:** a message in a dead-letter queue leads to an email, which still works after two more deploys.

### R16. Calling another repo's API

**Must:**

1. Let a function, or [the test identity](#r5-tests-after-a-deploy), call named methods and paths on an API
   whose address was [published](#r12-published-address).
2. **Name the exact API in the permission.** `receive` in test must be refused by prod's API, even in the same
   account.
3. Give the function its URL.
4. Work with an API that rdk didn't make, such as `ses-mail`'s, so what must be published is documented: its
   URL, and its ID and stage.
5. Let the owner know who will call. An owner outside rdk needs the calling function's role, so a function's
   role can be [published](#r12-published-address) too.

**Done when:** test's role gets an answer from test's API, and is refused by prod's and by a path it wasn't
given.

### R10. Values that differ by environment

**This replaces "only outside production",** which asked for resources that exist in some environments. rdk's
rule is the same resources everywhere, with only their values differing. That is enough for jmail, now that [the
test login](#the-test-login) has changed.

**Must:**

1. Let a setting have one value for production, and another elsewhere. jmail needs:

   | Setting | Prod | Test |
   | --- | --- | --- |
   | Deletion protection, on the table and user pool | On | Off |
   | Object Lock | 30 days | 1 day |

2. Tell every function which environment it runs in, and that environment's type.
3. Show in the generated files which value applies, and why.

It is needed before the `prod` environment is made, in 3.22.

## Goal 6: find things

### R17. Table: stream

**Must:**

1. Turn on a stream of new versions of rows (`NEW_IMAGE`), in place.
2. Offer it only to the [link](#r19-table-to-bus-link). **No function gets to read it,** as it holds content.

**Take care:** turning a stream off and on gives it a new address, and whatever read it must be made again.

### R18. Event bus

**Must:**

1. Make one named bus.
2. Grant "publish" for named event types, from a named source.
3. Give out its name, to [publish](#r12-published-address) for other repos' rules later.

### R19. Table-to-bus link

**Why:** each stored message leaves one row in the table's log. That row becomes an event, so search and
summaries hear of it without being able to lose it.

**Must:**

1. Be an EventBridge Pipe from a table's stream to a bus.
2. Take a filter on the change's type and the row's keys. jmail passes only new `LOG` rows.
3. **Pass only the fields that the definition names,** never the whole row. Leaving the list out is an error.
4. Set the event's source and type.
5. Have a dead-letter queue, and give up on a record before the stream drops it at 24 hours. Retries are endless
   unless set.
6. Start from the oldest record (`TRIM_HORIZON`), as starting from the newest can miss some.
7. Have its own role, for this stream, this bus and this queue only.

**Take care:**

- A field that is missing comes through as an empty string.
- What the dead-letter queue holds should be the record's position and not its content. Check that before
  relying on it.
- The link's own logs must not include the row.

**Done when:** adding a `LOG` row gives one event with the named fields and no others. Adding any other row
gives none.

### R20. Event rule

**Must:**

1. Send events of named types from a bus to a [queue](#r14-queue), and allow exactly that rule to send there.
2. Keep trying for 24 hours, then use a dead-letter queue, which needs its own permission.
3. Send the event as it is, or named fields of it.
4. Later: take a bus or a queue from another repo, by its published address.

### R21. Vector bucket

**Must:**

1. Make an S3 Vectors bucket.
2. Leave the indexes to the function. jmail makes one for each account, as accounts are created.
3. Grant, each apart: "make an index", "write" (put and delete vectors), "query" (which includes getting
   vectors, as filters and metadata need it), and "delete an index".

**Take care:**

- **An apply must ignore indexes it didn't make,** and must not delete the bucket while it has any.
- Terraform can't set the full-text fields that jmail's search needs. That is another reason for the function to
  make them.
- `ENHANCED` mode, which jmail needs, is the default only for buckets made since 30 September 2026.

**Done when:** a function makes an index and queries it, and the next plan shows no change.

### R22. `lambda`: AI models

**Must:**

1. Let a function use named Bedrock models, or named inference profiles, each in a named Region.
2. **For a profile, allow the model in every Region the profile may use,** and only through that profile. rdk
   can't look those Regions up, so the definition lists them.
3. Refuse `*` for the model or the Region.
4. Make a Region other than the environment's own stand out in the generated README, as it is where data leaves
   Australia.

**jmail's first uses:** Titan Text Embeddings V2 in Sydney, and Cohere Rerank 3.5 in Oregon, both through
`InvokeModel`. Then Nemotron Nano 3 30B and Nova Lite for summaries.

**Done when:** a call to a model or a Region that isn't named is refused.

### R23. Schedule

**Must:**

1. Call a function at a set time, in a named time zone, so 3 am stays 3 am when daylight saving changes.
2. Send fixed input, written in the definition.
3. Have retries and a dead-letter queue, and its own role.
4. Allow several for one function.

**Take care:** use EventBridge Scheduler. A plain EventBridge rule has no time zones. It may call twice, which
jmail allows for.

## Goal 7: summaries

### R24. Queue: delay

**Must** hold each new message for a set time, up to AWS's 15 minutes, switched on in place. jmail uses 2
minutes.

### R25. Queue: pausing

**Must:**

1. **Leave a trigger off if someone switched it off by hand,** through any number of deploys.
2. Say on each plan or deploy that it is off, so that it isn't forgotten.
3. Not let it be set in the definition as well. There is one place to look.

**Take care:** messages keep ageing while it is off, and are lost after 14 days. An [alarm](#r15-alarm) on the
oldest one's age covers that.

## Goal 8: never lose one

### R26. Dashboard

**Must:**

1. Show graphs for the project's own functions, queues, tables and API, chosen by name.
2. Show the project's [alarms](#r15-alarm), and numbers taken from logs.
3. Need no layout work. A sensible default is enough.

AWS gives three dashboards free in an account, and test and prod share one for now. So one each.

### R27. `s3-bucket`: Object Lock

**Must:**

1. Switch on a default lock in governance mode, for a number of days, **on a bucket that already has files.**
2. Need [versioning](#r13-s3-bucket-versions-lifecycle-and-narrower-grants).
3. Give no function the right to get round it, except by [R31](#r31-s3-bucket-deleting-locked-files).
4. Refuse that right to the deploy roles too.

**Take care:**

- **It can never be switched off again,** and nor can versioning. Say so before it is applied.
- Files already there aren't locked. Only new ones are.
- An upload to a locked bucket needs a checksum header. jmail's upload links already ask for one, but AWS
  doesn't say how this works with a default lock and a link, so 8.7 tests it.
- Lifecycle rules can't delete a locked version until its time is up.

### R28. Table: backups and protection

**Must** switch on, in place, point-in-time recovery for a set number of days (jmail uses 7) and [deletion
protection](#r10-values-that-differ-by-environment).

### R29. Table: using a restored copy

**Why:** AWS always restores into a **new** table with a new name. Without this, a restore can't be used,
however good the backup.

**Must:**

1. Let one environment's table be replaced by another that already exists, by a change that is reviewed and
   deployed like any other.
2. Move every grant, name, [stream](#r17-table-stream) and [link](#r19-table-to-bus-link) to it.
3. **Never delete the old table.** It is let go, and removed by hand later.
4. Put back what a restore leaves out: rdk's tags, expiry, the stream, backups and deletion protection.
5. Allow the apply role to take over that one table, which has no tags yet, and no other.
6. Work again for the next restore, from the new table's name.

**Take care:**

- Changing a table's name in Terraform deletes it and makes an empty one. This is the case where a mistake loses
  everything, so rdk should refuse a plan that would delete a table with data.
- The new stream starts empty, and the link must be made again.
- Write the steps down as a runbook, and try them in the Sandbox.

**Done when:** a table is restored, taken over and used, with the old one still there, and the next plan shows
no change.

## Goal 9: delete for good, and export

### R30. State machine

**Decide first whether to build it.** It is a lot of work for one goal. `jobs` could instead pass each next step
to itself through its queue, which needs nothing new from rdk. Decide while goal 8 is under way.

**If so, must:**

1. Be a standard Step Functions state machine, which runs each step once and can last for days.
2. Run a function in steps, with retries, waits, and a step for failure.
3. Grant "start", and "stop" apart from it.
4. Have its own role, which may call only the functions it names.
5. **Never log inputs or outputs.** AWS keeps them in the run's history for 90 days anyway, so jmail passes only
   IDs.

### R31. `s3-bucket`: deleting locked files

**Must:**

1. Be a grant of its own, apart from "delete": deleting a named version, and getting round governance mode.
2. Be limited to a prefix.
3. Stand out in the generated README and the plan, as only `jobs` should ever have it.
4. Be allowed in the boundary only in a project that uses it, if there is room to do that.

## Later

Not needed for this plan. Worth not ruling out:

- **Prod in its own AWS account.** Published addresses are then read across accounts, which needs SSM's
  advanced tier and AWS RAM. **Calls to an HTTP API from another account need a role to assume in the API's
  account,** as HTTP APIs have no resource policy. That affects `ses-mail`'s endpoint and its canary, if
  `ses-mail` stays where it is.
- **A static site** on CloudFront, for the UI, and CORS on a bucket.
- **Live updates** over AppSync Events.
- **A domain name of our own,** for the login page and API. Passkeys belong to the login page's domain, so
  choosing it early saves everyone adding theirs again.

## Not needed

- `kind: terraform`, for anything here. If an item can't be done well as a kind, say so before working round it.
- Resources that exist only in some environments.
- Deploying a pull request to test before it merges.
- Hiding AWS account numbers.
- Turning tracing off.
