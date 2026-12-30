# typekit

How a message type calls core. [TYPE-CONTRACT.md](../docs/design/architecture/TYPE-CONTRACT.md) explains the
[registration](../docs/design/architecture/TYPE-CONTRACT.md#1-registration) and the
[calls](../docs/design/architecture/TYPE-CONTRACT.md#2-intake-calls) behind it. It is a Go module of its own, so a type
can use it without any of core's code. A type's function is built with it. It isn't a function itself, and has nothing
in AWS.

```go
client, err := typekit.New(os.Getenv("CORE_URL"), "sample", cfg) // once per cold start, with the function's own AWS config

if err := client.Register(ctx, manifest); err != nil { // also once per cold start, before anything else
	slog.Error("core didn't take the manifest", "error", err) // with an alarm on it, and carry on
}

account, found, err := client.Resolve(ctx, addresses) // who owns the first of these that anybody owns
stored, err := client.Store(ctx, account, message)    // core has it, once this returns without an error
```

**`Store` does it all, in the right order:** it checks the message against [`contract`](../contract/README.md), zips
`content.json`, hashes every file, asks core for the upload links, uploads, and commits. It works out the envelope's
`contractVersion`, `files` and `content`, so leave those out. Each file is held in memory, whole.

## Registering

**Core takes no messages of a type that hasn't registered,** so each copy of a function that stores messages calls
`Register` when it starts. The manifest is built into the function, and `contract.ParseManifest` reads it. The same one
again changes nothing.

**If it fails, log the error and carry on.** If core refused the manifest, the last good one stays in use, and messages
are still stored. If core turns out not to know the type at all, `Store` registers it, with the manifest that `Register`
was given last, and tries again. So nothing has to be deployed after a wipe, or after core was down when the function
started. If that fails too, `Store` gives its error, and the message has to wait in the queue. `Hopeless` is false for
it, whatever is wrong with the manifest.

## When it fails

- **Each request is tried three times,** over a few seconds, if core or S3 is down, busy or doesn't answer. After a
  `conflict`, or once a link no longer works, it starts again with new links, also three times at most. That includes
  the tries after registering.
- **After that, keep the source item and try later.** Everything can be repeated, and a message is still stored only once.
- **If `typekit.Hopeless(err)` is true, don't.** The message breaks the contract, or there is no such account. Set it
  aside.
- **An error can be logged.** It never holds an address, an account, a link or anything else of the message.

## Tests

[fakecore](fakecore/fakecore.go) stands in for core and S3, in memory, so a type's tests need no AWS. It refuses what core
refuses. It knows no type until that registers. `Fail` makes the next requests fail, `Messages` gives what was stored,
and `Manifest` what a type registered with.

```go
core := fakecore.New(t)
core.Claim("account1", contract.Address{Kind: "sample", Value: "someone@sample.example"})
client, err := typekit.New(core.URL, "sample", core.Config())
err = client.Register(t.Context(), manifest)
```

It can't tell whether a role may call core. Only a test in AWS shows that. Core's own tests
[compare both](../internal/apitest/typekit_test.go), typekit and the fake, with
[the API's document](../api/openapi.yaml). `make sample ENV=test`, from the folder above, tries typekit for real, and so
does a test after each deployment.

## Releasing

Another repo can use only a tagged version. A tag is `typekit/v0.1.0`, on `main`. If it needs something new of
`contract`, tag that first, and raise its version in [go.mod](go.mod).
