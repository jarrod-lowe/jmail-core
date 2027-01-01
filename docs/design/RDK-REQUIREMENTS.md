# What jmail needs from rdk

What [rdk](https://github.com/jarrod-lowe/rdk) has to make possible, in the order jmail needs it. Written
2026-12-27, against rdk v0.1.0.

**This says what, and not how.** Which AWS features to use, how definitions look, and whether two items become
one kind are rdk's to decide. [Notes](#notes-for-whoever-builds-it) at the end hold what we learned about AWS
on the way, to save time. They aren't requirements.

Numbers match the [implementation plan](IMPLEMENTATION-PLAN.md), which says what jmail does with each. **Before**
is the jmail pull request that can't start without it.

## True of everything

1. **Least access.** A function can do only what its definition says, to the things it names.
2. **Data is safe from a deploy.** No apply deletes or replaces something that holds data, and later features
   can be added to it as it stands.
3. **Nothing private is made public** by a definition, a plan or a log.
4. **Projects and environments can't touch each other's things,** even in one AWS account, unless this page says
   so.
5. **It fails loudly.** If something asked for can't be set up, the deploy fails.

## Goal 1: the base works, and is fast enough

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R1 | **Standard code checks.** Badly formatted, failing or vulnerable code, and committed secrets, can't be deployed. This covers every Go module in the repo, and Markdown. The same checks run on a laptop, and a project can add its own | A bad example of each kind is stopped | 1.1 |
| R2 | **Deploy roles that can't read data.** Nothing in the pipeline, on a branch or on `main`, can read what is stored in the account: files, rows, messages, logs, vectors, parameters, secrets or users. This includes other projects' data. Its own state and [published addresses](#goal-2-log-in-and-call-the-api) are the exceptions | It is refused each of those in an account holding another project's data, and still deploys | 1.1 |
| R3 | A tagged release | **Done:** v0.1.0 | – |
| R4 | **HTTP API.** Sends each method and path to a chosen function. AWS roles can be allowed to call some routes and not others. No route is open to the public by accident. A flood of requests is limited unless we say otherwise | A role allowed one route is refused another, and an unsigned call is refused | 1.4 |
| R5 | **Tests after a deploy.** Our tests run against what was just deployed, know its addresses, and can call it with only the access we declare. A failure in test holds back prod | A failing test stops prod's deploy | 1.4 |
| R6 | **DynamoDB table.** A partition and a sort key, rows that can expire, and no cost when idle. Functions can be given "read", or "read and write". **Neither can scan the table** | A function can do a transaction, and is refused a scan | 1.5 |
| R7 | **`lambda`: plain settings.** We can give a function our own values that aren't secret | It reads one | 1.6 |
| R8 | **`lambda`: limited credentials.** A function can get itself credentials narrower than its own, and never wider | It is refused another account's rows with them | 1.6 |

**R2 is the most serious, and comes before rdk is set up in the account that holds `ses-mail`.** Today any
branch in the repo can read all the stored email there, and Gmail's login tokens.

## Goal 2: log in and call the API

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R9 | **User pool.** People log in on Cognito's own pages, with everything in [SECURITY.md](architecture/SECURITY.md#sessions) in force. The command line can use it now, and a web app later. jmail can manage users. Other login providers can be added later | Someone can add a passkey and log in, and every setting is confirmed in AWS | 2.1 |
| R11 | **HTTP API: login tokens.** A route accepts only current access tokens from our user pool that carry jmail's own scope, and tells the function whose it is | No token, an expired one, an ID token and one without the scope are each refused | 2.3 |
| R12 | **Published address.** A repo can publish its entry points for others to find, and read theirs, whether or not rdk made them. **Either side can be deployed first** | A reader deploys before the publisher, then again after, and works | 2.7 |

### The test login

Needed before 2.2, and in rdk since v0.5.13 as a user pool's `test_logins`. The tests after a deploy have to call the API as a logged-in user, with no person there.

- They get a token that the API treats like anyone else's.
- In prod, it reaches nothing. rdk doesn't make it there at all.
- **Nothing that is left lying around can be used to log in, or to run up a bill.** That includes what a branch
  can read.

The plan's first idea, a function that hands out a token and exists only in test, can't meet this. Tokens made
that way don't carry our scope, and rdk makes the same things in every environment.

## Goal 3: a real email comes back from the API

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R13 | **`s3-bucket`: versions, lifecycle and narrower access.** Old versions are kept. Files are moved or removed by age and folder. A function can be allowed to add files without deleting any, or to use one folder only | A function that may add to one folder can't delete, or write elsewhere | 3.4 |
| R14 | **Queue.** Triggers a function, with a limit on how many run at once. One bad message doesn't hold up or repeat the others. A message that keeps failing is set aside and kept for 14 days. Another repo's named sender can be allowed to use it. It also works with no function | One bad message in a batch is set aside after five tries, alone. An unknown sender is refused | 3.11 |
| R15 | **Alarm.** Tells the owner when messages are stuck or set aside, when a function fails, or when something shows up in a log, such as a count or a cost. The owner's address is never committed, and deploys leave it alone | An email arrives, and still does two deploys later | 3.11 |
| R16 | **Calling another repo's API.** A function, or the tests, can call named routes on an API that was published. **Test can never reach prod's.** **Done (2026-12-30)** in v0.5.13, though prod's refusal can only be tried in 3.22 | Test's role gets an answer from test, and is refused by prod and by other routes | 3.17 |
| R33 | **`lambda`: limits by the account in the path** (added and **done** 2026-12-30). A function that AWS roles call can get credentials limited to the account that the call's path names. The calling role is trusted with every account, so this guards against mistakes in the function, and not against the caller. It never works for calls with a login token, as a person can type any path. The same function can have calls with no account in the path, and a limit for those that needs no value from the caller | A call for one account is refused another's rows and files. A call with no account works. A limit from the path is refused on a function that takes login tokens | 3.17 |
| R10 | **Values that differ by environment.** Such as protection from deletion, on in prod and off in test, or files locked for 30 days in prod and 1 in test. A function can tell which environment it is in | One definition gives the right value in each | 3.22 |

## Goals 4 and 5

Nothing new.

## Goal 6: find things

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R17 to R20 | **Events from the table.** When a row of a kind we choose is added, an event reaches the queues that asked for it. None is lost, even if something is down for a while. **It carries only the fields we name,** as rows hold private content. Another repo can ask for events later. **Done** in v0.5.18 (2027-01-01), but for another repo's queue, which can't ask yet ([R34](#goal-12-sending)) | The right row gives one event with those fields and no more. Other rows give none. After a failure is fixed, the events arrive or are waiting in a place with an alarm | 6.1 |
| R21 | **Vector bucket.** A function can make, fill, search and delete its own indexes, and each of those can be allowed apart. Deploys leave the indexes alone | A function makes an index and searches it, and the next plan shows no change | 6.2 |
| R22 | **`lambda`: AI models.** A function can use the models we name, in the Regions we name, and no others | Another model or Region is refused | 6.2 |
| R23 | **Schedule.** Calls a function at a set New Zealand time, summer and winter. A failure is tried again and not lost. **Done** in v0.5.18. 6.25 uses it every hour, and not at a set time | It runs at the right time on both sides of a clock change | 6.25 |

In the plan, R17 is the table's stream, R18 the bus, R19 the link between them and R20 the rule. jmail doesn't
mind how they are divided. rdk has the kind `event-bus`, and the rest are connections of a table and of a queue. Its link is
a small function of its own, the relay, and not an EventBridge Pipe.

## Goal 7: summaries

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R24 | **Queue: delay.** Messages wait before they are handled. jmail wants 2 minutes | One arrives 2 minutes later | 7.1 |
| R25 | **Queue: pausing.** The owner can stop a queue's work by hand, and **it stays stopped through deploys** until they start it. It is easy to see that it is stopped | Still stopped after two deploys, with its messages waiting | 7.5 |

## Goal 8: never lose one

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R26 | **Dashboard.** One page showing whether the project is healthy, with no layout work | It shows a failure made on purpose | 8.5 |
| R27 | **`s3-bucket`: locked files.** New files can't be deleted for a set number of days, by a function, a deploy or a mistake. It can be added to a bucket in use, and uploads by link still work | A locked file can't be deleted, and an upload by link works | 8.7 |
| R28 | **Table: backups and protection.** The table can be put back to any moment in the last 7 days, and can't be deleted by mistake | A restore works | 8.7 |
| R29 | **Table: using a restored copy.** After a restore, the project can move to the restored table through a reviewed change, with everything that used the old one following. **The old table is kept.** It can be done more than once | A restored table is in use with all its settings, the old one is still there, and the next plan shows no change | 8.9 |

R29 is where a mistake could lose everything, so it needs a runbook and a real trial.

## Goal 9: delete for good, and export

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R30 | **Long jobs in steps.** A job can run for days, wait, retry a step, and carry on after a failure. Its records hold no mail. **May not be needed:** jmail could do this with a queue. Decide during goal 8 | A job stopped halfway carries on from there | 9.2 |
| R31 | **Dropped** (the owner, 2026-12-31): the point of a lock is that nothing may delete the file. [What jmail does](architecture/DATA-MODEL.md#a-locked-file-goes-later) needs only R13. It was "`s3-bucket`: deleting locked files", by one named function | – | – |

## Goal 12: sending

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R34 | **Events to another repo's queue** (added 2027-01-02, and split from R17 to R20). A queue in one project can ask for named events from another project's bus, in the same AWS account and environment. The project that owns the bus names no consumer. The events hold only the fields that the owner named, as for its own queues, and none is lost. Test's queue can never get prod's events | `jmail-email`'s queue gets the events it named from core's bus, and no others. Either project can be deployed first. After a failure is fixed, the events arrive or are waiting in a place with an alarm | 12.10 |

## Later

| | What jmail needs | Done when | Before |
| --- | --- | --- | --- |
| R32 | **Data residency.** We can say where a project's data may be stored and processed, starting with Australia. Anything that sends data elsewhere is refused unless we allow it with a reason, and it is easy to see | A model that can run outside those Regions is refused, and an allowed exception is listed with its reason | – |

No date is set for R32, and it isn't in the implementation plan.

Worth not ruling out: prod in its own AWS account, a web app, live updates, and our own domain name.

## Not needed

- `kind: terraform`. If something here can't be done well as a kind, say so before working round it.
- Things that exist only in some environments.
- Deploying a pull request to test before it merges.
- Hiding AWS account numbers.
- Turning tracing off.

## Notes for whoever builds it

What we found in AWS's documentation, rdk's code and version 6.75.0 of the Terraform provider. None of it has
been tried. Use it or not.

| | Found |
| --- | --- |
| R2 | AWS's `ReadOnlyAccess`, on both deploy roles, includes reading S3 objects, table rows, logs, vectors and SSM parameters. The default SSM key lets anyone who may read a parameter decrypt it |
| R4, R16 | Permission to call an API can't be limited by tag, and the API's ID isn't known at bootstrap. An HTTP API can be called from another account only through a role in its own |
| R8 | The call is `sts:GetScopedCredentials`, on a Regional address. A function that may also assume roles could get round the limit |
| R9 | Terraform can't yet set three of SECURITY.md's settings: passkeys counting as MFA, the `UPDATED` issuer, and session tracking. CloudFormation can. The managed login pages don't work until branding exists for each client |
| Test login | Cognito's client credentials grant gives a token with our scope, at $0.00225 each. **AWS allows 150 a second, so a leaked secret could cost about $1,200 an hour.** A client's secret is kept in Terraform's state, but can be replaced without replacing the client |
| R11 | Without a required scope, API Gateway accepts ID tokens too |
| R12 | Terraform fails when a parameter it reads doesn't exist |
| R14 | A trigger's limit on functions running at once can't be below 2. rdk's `lambda` has no output type for reporting failures one by one |
| R15 | An alarm can't publish to a topic encrypted with SNS's default key |
| R17 to R20 | A stream keeps records for 24 hours. Turning one off and on gives it a new address |
| R21 | Terraform can't set the full-text fields jmail's search needs, so the function makes the indexes |
| R22 | A cross-Region profile needs permission for the model in every Region it may use |
| R25 | Waiting messages are lost after 14 days |
| R27 | Object Lock can never be switched off again |
| R29 | AWS restores into a new table, without its tags, expiry, stream or backups. Changing a table's name in Terraform deletes it |
