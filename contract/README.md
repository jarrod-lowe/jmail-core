# contract

What core and a message type agree on. [TYPE-CONTRACT.md](../docs/design/architecture/TYPE-CONTRACT.md) explains it.
It is a Go module of its own, so a type can use it without any of core's code.

| | Schema | Go type |
| --- | --- | --- |
| The envelope: what a type tells core about a message | [envelope.json](schemas/v1/envelope.json) | `Envelope` |
| `content.json`: what the message says | [content.json](schemas/v1/content.json) | `Content` |
| The manifest: what a type says of itself | [manifest.json](schemas/v1/manifest.json) | `Manifest` |

**The schemas are the source of truth.** `ParseEnvelope`, `ParseContent`, `ParseManifest` and `Validate` check a
document against them, and then against the rules in [rules.go](rules.go), which a schema can't say. An error says where
and which rule, and never the value, so it can be logged.

**Unknown fields are ignored in a message, and refused in a manifest,** where one is probably a typing mistake.

**It depends on two libraries, and only for the words in a manifest:**
[icumsg](https://github.com/romshark/icumsg) reads ICU MessageFormat. [cldr](https://github.com/romshark/cldr), which
icumsg needs anyway, knows language tags and which plurals a language has. Add no others lightly, as every type gets them
too.

## Checking a manifest in a type's CI

A type builds its manifest into its function, and a test reads the same file, so a pull request with a bad one fails:

```go
//go:embed manifest.json
var manifest []byte

func TestManifest(t *testing.T) {
    if _, err := contract.ParseManifest(manifest); err != nil {
        t.Error(err)
    }
}
```

Core checks it again when the type registers. Only core can see that `audience` has changed.

**A type with `compose` can be created by a person.** It says what the form has, in codes, and [compose.go](compose.go) has the Go
types and the rules. [A form to create one](../docs/design/architecture/TYPE-CONTRACT.md#a-form-to-create-one) explains it.

`Phrases` lists the phrases that a type must have in `en`, with those of its `variables` and its form, and their placeholders. `CheckPhrase` checks one phrase that
is in no manifest, such as core's own, by the same rules, which are in [phrase.go](phrase.go).

## Changing it

1. Within version 1, only add optional fields. A new limit, or a tighter one, breaks a type that already sends more.
   So does a new phrase that `en` must have, unless it comes with a new field, as those of `variables` and `compose` do. Core must know a new field of the manifest before a type sends it.
2. Change the schema and the Go type together. A test fails if they differ.
3. Add a sample to [testdata](testdata/). A bad one breaks one thing, which `bad.json` beside it names. `beyondSchema`
   there means that only Go finds it, and the schema doesn't.

`go test ./...` runs the tests, here and in [schematest](schematest/), a separate module that compares this one's
small schema checker with a full one. rdk's code checks run both.

## Releasing

Another repo can use only a tagged version. A tag is `contract/v0.1.0`, on `main`.
