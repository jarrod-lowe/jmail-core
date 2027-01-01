# jmail-core

A personal messaging service on AWS: a universal inbox that starts with email and
adds other kinds of message later. It picks up where `ses-mail`, a separate project
that receives and sends the mail, hands over.

## Status (2026-12-30)

**Goal 4 of the [implementation plan](docs/design/IMPLEMENTATION-PLAN.md) is being built,** with
[rdk](https://github.com/jarrod-lowe/rdk) and one environment, `test`. So far there is a table, a
user pool that people can log in to, and an API whose calls for clients take those logins: `GET /v1/startup`, the list of
an account's newest threads, one thread with what its messages say, links to download their files, moving threads and
marking them or some of their messages read and unread, and `GET /v1/words`, which has the words of core and of the types
in one language. Only `GET /v1/clients/{name}`, which says how a client connects, takes no login. Each account is read
with credentials that reach no other. There is one real person, and the rest is made up.
The [`jmail` command](#the-jmail-command) logs in and calls the API as that person.
A message type can register, ask which account owns an address, and store a message with its files. The operator can
make a user with an account, and claim an address for an account. It publishes the addresses of the API and the login
pages, for the other repositories to find.

- **Done:** the concept, four candidate architectures, the detailed architecture, and three spikes. The one that
  tested search and the one that chose the summary model have both been torn down. The third runs the design for
  rules, and never used AWS.
- **Decided:** search uses Amazon S3 Vectors, with broad filters split into date windows.
  [Nemotron Nano 3 30B writes the summaries](docs/design/spikes/SUMMARY-SPIKE.md#the-decision-2026-12-26),
  with Nova Lite as the backup. The owner's open concern is that they may be too long.
  The architecture is candidate B, split by repository: this one is the core, and
  `jmail-email` (not created yet) will hold what is specific to email. The UI, and every decision
  about it, is in [`jmail-web`](https://github.com/jarrod-lowe/jmail-web).
- **Next, in order:**
  1. Carry on with the [implementation plan](docs/design/IMPLEMENTATION-PLAN.md), whose decisions are all made. Its
     first goal is done: the [cold start](docs/design/COLD-START.md) is quick enough. So is the
     second: you can log in and call the API.
  2. **`ses-mail` changes too.** jmail can't receive mail until it does. The
     [list, with scope and status](docs/design/architecture/SES-MAIL-CHANGES.md), is part of 0.1.

## Reading order

1. [CLAUDE.md](CLAUDE.md): the working rules. They apply to people too.
2. [CONCEPT.md](docs/design/CONCEPT.md): what it should do, and the requirements.
3. [architecture/](docs/design/architecture/README.md): the detailed architecture. Build from
   this. Its first page says which of its other pages you need.
4. [IMPLEMENTATION-PLAN.md](docs/design/IMPLEMENTATION-PLAN.md): the order to build it in, as goals
   and small pull requests, with what each needs from rdk.
   [RDK-REQUIREMENTS.md](docs/design/RDK-REQUIREMENTS.md) has those needs in full, for whoever extends rdk.
5. [SEARCH-DESIGN.md](docs/design/SEARCH-DESIGN.md): how search works.
6. [ARCHITECTURE-CANDIDATES.md](docs/design/ARCHITECTURE-CANDIDATES.md): the four candidates
   that were compared, and why B. The detailed architecture replaces it where they differ.

For more depth:

- [docs/design/research/](docs/design/research/): the research, and a longer
  [design for each candidate](docs/design/research/designs/) with a
  [review](docs/design/research/designs/REVIEW.md). Notes at the top say where newer
  decisions replace them.
- [docs/design/spikes/](docs/design/spikes/): the search spike's
  [results](docs/design/spikes/SEARCH-SPIKE-STATUS.md),
  [plan](docs/design/spikes/SEARCH-SPIKE.md) and
  [runbook](docs/design/spikes/SEARCH-SPIKE-RUNBOOK.md), and the
  [decision, results and plan of the summary model spike](docs/design/spikes/SUMMARY-SPIKE.md).

## Code

Core itself is in Go. `go test ./...` needs no AWS access, and `rdk-managed/pipeline/code-checks.sh` runs every check
that a pull request gets.

- [rdk/](rdk/): what core has in AWS. Run `rdk apply` after a change.
- [api/openapi.yaml](api/openapi.yaml): the API's calls. The API gives anyone the same document at `GET /openapi.json`,
  without a login.
- [handlers/](handlers/): the code of each function.
- [cmd/jmail/](cmd/jmail/): the [`jmail` command](#the-jmail-command).
- [cmd/operator/](cmd/operator/): what only the operator may do, such as `make create-user`, `make claim-address` and
  [`make replace-login`](docs/design/architecture/SECURITY.md#getting-back-in-after-losing-a-passkey). It writes to AWS,
  so ask the owner first. `make reset ENV=test` deletes core's messages and search indexes in test, and
  [nearly all else](docs/design/architecture/DATA-MODEL.md#emptying-test). With `DRY_RUN=1` it only counts.
  At the end it stores the made-up message that `jmail-web`'s browser test opens.
- [internal/](internal/): what the functions share, such as the keys of rows, and the
  [commit helper](internal/kernel/commit/commit.go).
- [internal/apitest/](internal/apitest/apitest.go): checks a reply against the API's document, for tests. A new call needs
  a successful reply in its function's `apitest.EveryCall` test, or CI fails, and `fits` in its deploy test.
- [deploy-tests/](deploy-tests/): tests of the real API, which the pipeline runs after each deployment. Elsewhere they
  are skipped.
- [internal/testlogin/](internal/testlogin/testlogin.go): how `make cold-start` and `make sample` log in to test. It gives
  the test login a secret for a moment, with your AWS login, and each token costs less than a US cent.
- [tools/cold-start](tools/cold-start): `make cold-start` measures startup on new instances. It changes the deployed
  function while it runs, so ask the owner first.
- [contract/](contract/README.md): what core and a message type agree on, as JSON Schemas and Go types. A Go module of
  its own, which the type repos use.
- [typekit/](typekit/README.md): how a message type calls core. Also a Go module of its own. `make sample ENV=test`
  registers a made-up type and sends a made-up message with it, which both stay there, so ask the owner first.
- [rdk-managed/](rdk-managed/README.md): made by rdk. Never edit it.

The rest is for spikes, in Python, and none of that is a base for production. The tests need no
AWS access: `make test lint` from each folder.

- [spikes/search/](spikes/search/): the search spike, kept as the exact record of what was
  tested.
- [spikes/rules/](spikes/rules/README.md): the rules spike. It runs [the rules
  design](docs/design/architecture/RULES.md) offline, on a realistic set of rules and invented mail.
- [spikes/summary/](spikes/summary/README.md): the summary model spike, finished. It
  imports a little of the search spike's code.

## The jmail command

It logs you in to jmail from a terminal, on macOS or Linux, and calls the API as you. Install it from this folder, with Go:

```sh
go install ./cmd/jmail
```

Go puts it in `$(go env GOPATH)/bin`, which has to be in your `PATH`. Then it runs from any folder:

```sh
AWS_PROFILE=<profile> jmail login     # opens your browser. It lasts 30 days
jmail call GET /v1/startup            # prints what the API replies
jmail call GET '/threads?list=inbox'  # short for /v1/accounts/<your account>/threads?list=inbox
jmail logout                          # ends that login
```

- **Only the first login needs AWS,** to find the login pages and the API. The command saves where they are in your
  settings folder. If they move, use `jmail login -refresh-addresses`, with `AWS_PROFILE` again. If you logged in before
  there was `jmail call`, the first call needs `AWS_PROFILE` once too.
- **The login is kept in the computer's own password store,** which is Keychain on macOS and the Secret Service, such
  as GNOME Keyring, on Linux. Without one it won't log in, as it never saves a login in a file.
- **Port 8765 of your computer has to be free** while you log in, as the browser comes back there.
- `-env <environment>` is for another environment than `test`.

For `jmail call`:

- **A path that starts with `/v1/` or `/sys/` is used as it is.** Any other is short for one of your account. If you have
  several accounts, choose one with `-account <id>`.
- **`-body` takes JSON:** as text, as `@change.json` for a file, or as `@-` for the standard input.
- **Each `POST` gets an idempotency key.** If no answer comes, the command says how to repeat it with the same key, so
  that nothing is done twice.
- **On a terminal the reply is laid out,** and characters that would hide or change text show as codes, such as
  `\u202e`. In a pipe or a file it is as it came. An error from the API gives exit code 1, with its reply printed too.
