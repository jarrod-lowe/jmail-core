# typekit

How a message type calls core. [TYPE-CONTRACT.md](../docs/design/architecture/TYPE-CONTRACT.md#2-intake-calls) explains
the calls behind it. It is a Go module of its own, so a type can use it without any of core's code. A type's function is
built with it. It isn't a function itself, and has nothing in AWS.

```go
client, err := typekit.New(os.Getenv("CORE_URL"), "sample", cfg) // once per cold start, with the function's own AWS config

account, found, err := client.Resolve(ctx, addresses) // who owns the first of these that anybody owns
stored, err := client.Store(ctx, account, message)    // core has it, once this returns without an error
```

**`Store` does it all, in the right order:** it checks the message against [`contract`](../contract/README.md), zips
`content.json`, hashes every file, asks core for the upload links, uploads, and commits. It works out the envelope's
`contractVersion`, `files` and `content`, so leave those out. Each file is held in memory, whole.

## When it fails

- **Each request is tried three times,** over a few seconds, if core or S3 is down, busy or doesn't answer. After a
  `conflict`, or once a link no longer works, it starts again with new links, also three times at most.
- **After that, keep the source item and try later.** Everything can be repeated, and a message is still stored only once.
- **If `typekit.Hopeless(err)` is true, don't.** The message breaks the contract, or there is no such account. Set it
  aside.
- **An error can be logged.** It never holds an address, an account, a link or anything else of the message.

## Tests

[fakecore](fakecore/fakecore.go) stands in for core and S3, in memory, so a type's tests need no AWS. It refuses what core
refuses. `Fail` makes the next requests fail, and `Messages` gives what was stored.

```go
core := fakecore.New(t)
core.Claim("account1", contract.Address{Kind: "sample", Value: "someone@sample.example"})
client, err := typekit.New(core.URL, "sample", core.Config())
```

It can't tell whether a role may call core. Only a test in AWS shows that. Core's own tests
[compare both](../internal/apitest/typekit_test.go), typekit and the fake, with
[the API's document](../api/openapi.yaml). `make sample ENV=test`, from the folder above, tries typekit for real, and so
does a test after each deployment.

## Releasing

Another repo can use only a tagged version. A tag is `typekit/v0.1.0`, on `main`. If it needs something new of
`contract`, tag that first, and raise its version in [go.mod](go.mod).
