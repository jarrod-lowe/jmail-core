# contract

What core and a message type agree on. [TYPE-CONTRACT.md](../docs/design/architecture/TYPE-CONTRACT.md) explains it.
It is a Go module of its own and depends on nothing, so a type can use it without any of core's code.

| | Schema | Go type |
| --- | --- | --- |
| The envelope: what a type tells core about a message | [envelope.json](schemas/v1/envelope.json) | `Envelope` |
| `content.json`: what the message says | [content.json](schemas/v1/content.json) | `Content` |

**The schemas are the source of truth.** `ParseEnvelope`, `ParseContent` and `Validate` check a document against them,
and then against the rules in [rules.go](rules.go), which a schema can't say. An error says where and which rule, and
never the value, so it can be logged.

## Changing it

1. Within version 1, only add optional fields. A new limit, or a tighter one, breaks a type that already sends more.
2. Change the schema and the Go type together. A test fails if they differ.
3. Add a sample to [testdata](testdata/). A bad one breaks one thing, which `bad.json` beside it names. `beyondSchema`
   there means that only `rules.go`, or reading the JSON, finds it.

`go test ./...` runs the tests, here and in [schematest](schematest/), a separate module that compares this one's
small schema checker with a full one. rdk's code checks run both.

## Releasing

Another repo can use only a tagged version. A tag is `contract/v0.1.0`, on `main`.
