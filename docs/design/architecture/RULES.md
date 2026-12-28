# Rules

Everything about rules is here: how one is stored and written, what it can do, and what core makes sure of.
[MODULES.md](MODULES.md) has the other half, which is where a rule's information comes from.
[ORGANISING.md](ORGANISING.md) says what labels, places and open messages mean.

**The handler that runs rules is very simple. What is hard is in modules, and in core's carrying out of the actions**
(the owner, 2026-12-28). [A spike](../../../spikes/rules/README.md) has run this design on invented mail. What it
couldn't prove is [at the end](#still-open). It is all proposed, except where it names the owner.

**A rule is a list of steps, read from top to bottom,** run **when** something happens. [Default
rules](#the-default-rules) and your own are written the same way, run by the same code and shown in the same list.
There are four kinds of step:

| Step | Does |
| --- | --- |
| `run` | Asks a [module](MODULES.md) for [named values](#values), for the steps below it in this rule. **It never ends the rule,** even if the module fails |
| `if` | One [condition](#conditions). **If it doesn't hold, the rule ends,** and the next one starts |
| `do` | One [action](#actions), such as `moveThread` |
| `stop` | Ends more than this rule. [How much](#order-and-stop) |

- **No else, no loops, and no rule calls another.**
- **Actions above an `if` that doesn't hold still count.** So "label it, and if it also failed, add a next step" is
  one rule.

## The stored form

JSON is what is stored and what the [API](PROTOCOL.md#calls) takes. [The notation](#the-notation) is only for people to
read, one line for each step.

```json
{
  "id": "orders",
  "when": "message.arrives",
  "name": "Orders",
  "description": "Keeps an order in one thread, whoever writes.",
  "steps": [
    { "run": "message" },
    { "run": "contacts", "args": { "email": { "ref": "message.from" } } },
    { "if": ["contacts.labels", "contains", [{ "id": "lb_orders" }]] },
    { "run": "order", "args": { "issuer": { "ref": "contacts.id" } } },
    { "do": "joinThread", "args": { "thread": { "ref": "order.thread" } } },
    { "do": "tagThread", "args": { "value": { "ref": "order.number" } } },
    { "do": "labelThread", "args": { "label": { "id": "lb_shopping" } } },
    { "stop": true }
  ]
}
```

**Every rule can have a description** (the owner, 2026-12-28), to say why it is there. It is optional, plain text of
up to 500 characters, and nothing acts on it. Those of default rules are core's words, and
[translated](PROTOCOL.md#languages). Yours never are.

**Every rule but [the two that always run](#after-everything) can be turned off, with `"enabled": false`** (the owner,
2026-12-29). It is optional, and a rule without it is on. [What off means](#turning-a-rule-off).

**Every argument is named for what it holds, and there are exactly three ways to write a value** (the owner,
2026-12-28):

| | In JSON | In the notation |
| --- | --- | --- |
| **A reference** to a value that a `run` above gave | `{ "ref": "order.number" }` | `order.number`, with a dot |
| **A constant**, the ID of something you picked | `{ "id": "lb_shopping" }` | `lb_shopping`, a bare word |
| **A literal**: text, a number, true or false | `"text"`, `3`, `true` | The same, with text in quotes |

A constant is written straight into the step and needs no `run`. As it is an ID, renaming the label changes no rule.
The thread `new` is a new thread.

**A constant doesn't say what kind of thing it is, as what it is written beside does:** the action's argument, or the
value that an `if` compares it with, whose kind is in [the module's manifest](MODULES.md#the-manifest). So `label=`
takes only a label, and `currentThread.place is` only places. This is checked when the rule is saved.

**Two things of different kinds could share an ID,** such as a label and a place. So these are checked when the rule
runs, too:

- **An action's ID must exist as the kind its argument takes.** `label=` looks only among labels. If there is none, the
  action is skipped.
- **Each ID in a module's result** must be of the kind its manifest declares, and [one it was
  given](MODULES.md#references).

An `if` that compares IDs of different kinds is refused only when saving. The handler just compares the two IDs.

The schema. [Checks when saving](#checks-when-saving) are on top of it.

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "rule/1",
  "type": "object",
  "required": ["id", "when", "name", "steps"],
  "additionalProperties": false,
  "properties": {
    "id": { "type": "string", "pattern": "^[a-z][a-z0-9_-]{0,39}$" },
    "when": { "enum": ["message.arrives", "message.saved", "day.comes", "delay.over", "daily"] },
    "name": { "type": "string", "minLength": 1, "maxLength": 80 },
    "description": { "type": "string", "maxLength": 500 },
    "enabled": { "type": "boolean" },
    "steps": { "type": "array", "minItems": 1, "maxItems": 20, "items": { "oneOf": [
      { "$ref": "#/$defs/run" }, { "$ref": "#/$defs/if" }, { "$ref": "#/$defs/do" }, { "$ref": "#/$defs/stop" }
    ] } }
  },
  "$defs": {
    "moduleName": { "type": "string", "pattern": "^[a-z][A-Za-z0-9-]{0,39}$" },
    "valueName": { "type": "string", "pattern": "^[a-z][A-Za-z0-9-]{0,39}\\.[a-z][A-Za-z0-9]{0,39}$" },
    "ref": {
      "type": "object", "required": ["ref"], "additionalProperties": false,
      "properties": { "ref": { "$ref": "#/$defs/valueName" } }
    },
    "constant": {
      "type": "object", "required": ["id"], "additionalProperties": false,
      "properties": { "id": { "type": "string", "pattern": "^[A-Za-z][A-Za-z0-9_-]{0,99}$",
                              "not": { "enum": ["true", "false"] } } }
    },
    "value": { "oneOf": [
      { "type": "string", "maxLength": 500 }, { "type": "number" }, { "type": "boolean" },
      { "$ref": "#/$defs/ref" }, { "$ref": "#/$defs/constant" }
    ] },
    "args": {
      "type": "object", "maxProperties": 10,
      "propertyNames": { "pattern": "^[a-z][A-Za-z0-9]{0,39}$" },
      "additionalProperties": { "$ref": "#/$defs/value" }
    },
    "run": {
      "type": "object", "required": ["run"], "additionalProperties": false,
      "properties": {
        "run": { "$ref": "#/$defs/moduleName" },
        "as": { "$ref": "#/$defs/moduleName" },
        "args": { "$ref": "#/$defs/args" }
      }
    },
    "if": {
      "type": "object", "required": ["if"], "additionalProperties": false,
      "properties": { "if": { "oneOf": [
        { "type": "array", "minItems": 2, "maxItems": 2,
          "prefixItems": [{ "$ref": "#/$defs/valueName" }, { "enum": ["exists", "missing"] }] },
        { "type": "array", "minItems": 3, "maxItems": 3,
          "prefixItems": [
            { "$ref": "#/$defs/valueName" }, { "enum": ["is", "isNot", "contains", "containsNot", "atLeast"] },
            { "type": "array", "minItems": 1, "maxItems": 20, "items": { "$ref": "#/$defs/value" } }
          ] }
      ] } }
    },
    "do": {
      "type": "object", "required": ["do"], "additionalProperties": false,
      "properties": {
        "do": { "enum": ["joinThread", "tagThread", "labelThread", "unlabelThread", "moveThread", "moveThreadLater",
                         "summariseThread", "addMessage", "finishMessages", "setMessage", "notify", "deleteForGood"] },
        "args": { "$ref": "#/$defs/args" }
      }
    },
    "stop": {
      "type": "object", "required": ["stop"], "additionalProperties": false, "properties": { "stop": { "const": true } }
    }
  }
}
```

### The notation

It says exactly what the JSON says, in both directions. This is the rule above:

```text
rule orders "Orders"
  | Keeps an order in one thread, whoever writes.
  run message
  run contacts email=message.from
  if contacts.labels contains lb_orders
  run order issuer=contacts.id
  joinThread thread=order.thread
  tagThread value=order.number
  labelThread label=lb_shopping
  stop
```

- **Each argument is `name=value`,** and the name says what the value is: `thread`, `label`, `place`, `summariser`.
- **A dot means a reference, quotes mean text, and a bare word is an ID.** An ID starts with a letter, has no dot, and
  is never `true` or `false`, so it can't be taken for anything else. A choice that a module gives, such as
  `"dispatched"`, is text.
- `run dates as pay from=bill.due` gives this run another name: `"as": "pay"`.
- In an `if`, `"a", "b"` means any of these. In JSON it is always a list, even of one.
- A rule that is off says so at the end of its first line: `rule orders "Orders" off`. One that is on says nothing.
- Lines that start with a bar are the description. `when` is given once, above the list.

## Order and stop

**Each kind of event has its own list,** run once from the top. Yours sit between default rules that go **first** and
ones that go **last**. After the list, [two more always run](#after-everything).

- **You choose the order of yours, and can't put them above the first defaults.** Spam must be stopped before any rule
  can join it to a real thread.
- **`stop` in a default rule ends the list. In one of yours it skips the rest of yours,** and the defaults below still
  run. Otherwise a rule that only labels and stops would leave a reply unseen in the archive, or a thread with no
  summary.
- **The handler only collects the actions.** Core works out what they come to and carries them out together at the
  end, in [one commit](DATA-MODEL.md#commits): join, finish messages, add messages, then tags, labels, place and
  delay. So a rule can say where a thread goes before any rule has said which thread it is.
- **An account stores only its own rules and their order,** and for a default, only `enabled` and the few values it
  changed. So a release can improve a default or add one, and no account's order needs changing.
- **Each event runs its list once, and a rule can't set off another,** not even by adding a message.
- **A repeated delivery runs nothing,** as its message is already there.
- **Your rules never see a private message,** such as a note.

**A rule that ends early lets a wider one below act.** If the module that reads bills fails, "Newsletters" might
archive the bill. So put a rule above the wide ones that only stops for people you know, as [the spike
does](../../../spikes/rules/rules/yours.txt). A client offers it when you save a wide rule that archives.

### Turning a rule off

**It is one setting, `enabled`, the same for your rules and [the defaults](#the-default-rules)** (the owner,
2026-12-29). Only [the two that always run](#after-everything) refuse it.

- **The handler never sees a rule that is off.** It keeps its steps, its name and its place in the order.
- **It is checked when saved, like any other,** and again when you turn it on. If something it needs has gone since, it
  stays off and the reply says why.
- **What it did stays, and what it asked for later still happens:** a thread it gave a day or a delay still moves then.
  That is done by "Its day" and "Its delay", which are [rules of their own](#turning-a-default-off).
- **`finishMessages` can still name it,** to finish what it added.
- **It protects nothing while it is off.** One that says `summariser=none` no longer keeps text from the summary model,
  and one with a `stop` no longer shields mail from the rules below. The client says so when you turn it off.

**Off by you isn't the same as stopped by jmail.** A rule that something is wrong with keeps its `enabled`, and the API
gives a `problem` beside it, which is worked out each time and never stored:

| `problem` | What the rule does meanwhile |
| --- | --- |
| `labelDeleted`: it uses a label you deleted | Nothing. It counts as [broken](#when-something-fails) (proposed), so if it says `summariser=none`, text is still kept from the model |
| `moduleOff`: it runs a plugin that is off | It runs, and the plugin [gives nothing](MODULES.md#approving-a-plugin) |
| `threadGone`: it joins a thread that was deleted | It runs, but [doesn't join](#joining-a-thread) |

So restoring a label brings back only the rules you hadn't turned off yourself.

## Values

**`run` is the only way to get a value, and its name goes in front of each one** (the owner, 2026-12-27). After `run`
order there is `order.number`. `as` gives a run another name, for running a module twice.

- **A name belongs to its rule.** So moving or deleting one rule never breaks another.
- **Each value has a kind,** which the [module's manifest](MODULES.md#the-manifest) gives: `text`, `choice`,
  `address`, `yesNo` (`true` or `false`), `number`, `date` (a day with no time), `type` (a message type), a
  reference to a `thread` or `place`, or `labels`, a list of them. **A `type` is an ID that core gives,** so it is
  written bare, as in `message.type is email`.
- **A value may be missing,** as when a message has no order number, or the module failed. An action with a missing
  value for any argument is skipped, and the rule goes on.

**What an action acts on is a constant you picked, or a reference that core made.** Text from a message is never an ID,
even if it looks like one, as a stranger can write most of it. Three things from a message go further, each within
limits: a **date** may say when a thread [comes back](#days-and-delays), a value may be [stored as a tag](#tags), and
any may decide whether an `if` holds.

### Conditions

An `if` names a value, a way to compare, and a list in which **any one** is enough. For "and", use another `if`. Nothing
nests.

| | Holds when | If the value is missing |
| --- | --- | --- |
| `is` | It equals one of these | No |
| `isNot` | It equals none of these | **Yes** |
| `contains` | Text has one of these in it, or a list holds one | No |
| `containsNot` | Text has none of these in it, or a list holds none of them | **No** |
| `atLeast` | A number is this or more | No |
| `exists` | There is a value. Takes no list | No |
| `missing` | There is no value. Takes no list | **Yes** |

- **"Except" is one more `if`** (the owner, 2026-12-28). A client may show these as exceptions:

  | Except… | |
  | --- | --- |
  | from Moana or Hana | `if message.from isNot "moana@post.example", "hana@post.example"` |
  | from somebody in your contacts | `if contacts.count is 0` |
  | from somebody labelled Family | `if contacts.labels containsNot lb_family` |
  | with "invoice" in the subject | `if message.subject containsNot "invoice"` |

  An exception is one condition. "Except from Moana **and** about invoices" is a rule of its own above, with a `stop`.
- **`containsNot` doesn't hold for a missing value, unlike `isNot`.** Otherwise "except Family" would act on Family's
  mail whenever the contacts couldn't be read. `contacts.count is 0` is as safe. An empty list isn't missing. It doesn't hold
  either if what it is compared with is missing, or if the value isn't text or a list.
- **An exception about the sender needs a verified one.** Mail that only claims to be from your sister counts as from
  nobody you know, so "except Family" acts on it, and on her real mail if her provider's checks fail.
- **Case is ignored. Every other character counts,** so `build-bot@example.com` and `build.bot@example.com` differ.
- **No regular expressions,** as they are hard to read and a bad one can stall intake.
- **`isNot` and `missing` also hold when a module has failed.** So use them only where holding is the
  safe way round. "`contacts.count` isNot 0" would trust a stranger if the contacts couldn't be read. "atLeast 1"
  wouldn't. In a rule that only stops for people you know, `isNot 0` is right. A client offers the safe one.

**`message.from` is there only when the sender is verified.** So a rule that uses it can't be fooled by a forged
email. `message.claimedFrom` is what the message says, whoever sent it, for rules that are safer done than not, such
as blocking a sender, or keeping your clinic's text from the AI even if its email is badly set up. A client warns when
such a rule does anything else.

## Actions

| Action | Arguments | If several rules reach one | By hand | Mail already here |
| --- | --- | --- | --- | --- |
| [`joinThread`](#joining-a-thread) | `thread`: by reference, or picked, or `new` | The first that can be done decides | – | No |
| [`tagThread`](#tags) | `value`: one that a module gave. Later, [`key`](#tags) | All are added, up to 4 | – | Yes |
| `labelThread` | `label` | For each label, the first to put it on or take it off decides | One you took off stays off | Yes |
| `unlabelThread` | `label` | The same | **Takes off only one that a rule put on** | Yes |
| [`moveThread`](#when-your-rule-moves-a-thread) | `place`. With `place=day`, `date`. With `place=archive`, perhaps `wholeThread=true` | The first that can be done decides | Where you put a thread stands | Yes, if still in `inbox` |
| [`moveThreadLater`](#days-and-delays) | `place`: `archive` or `trash`. `hours` | The first decides | Moving, keeping or writing in the thread cancels it | No |
| [`summariseThread`](#summaries) | `summariser`. With `summariser=text`, `text` | The first decides | – | Yes |
| [`addMessage`](#adding-a-message) | `type`, `text` | Each adds its own, up to 2 | One you deleted or finished stays so | Yes, one a thread |
| [`finishMessages`](#finishing-messages) | `rule`: this one or another | All its [open](ORGANISING.md#messages-to-be-done) ones are finished, up to 2 | One you wrote, changed or reopened stays open | No |
| [`setMessage`](#setting-a-field-of-the-message) | One or more fields | It depends on the field | It depends on the field | Yes |
| `notify` | `phone`: `true` or `false` | The first decides | Reading it first means none is sent | No |
| `deleteForGood`, only core's rules | – | – | – | – |

**None of them sends anything now,** and [sending comes later](#later-sending), if at all.

- **"First" is from the top of the list, for each action on its own.** One rule can decide the place and a later one the
  summary. It is decided even if [the thread then stays where it is](#when-your-rule-moves-a-thread).
- **What was decided is stored on the message,** with which rule decided. Background work follows that, and doesn't
  run your rules again. So changing or deleting a rule changes nothing that has already arrived, unless you apply it
  to old mail or [take a thread out of `spam`](#summaries). What the defaults said about place is kept apart from
  what yours did, as a [move that crosses a message](ORGANISING.md#moving-a-thread-that-has-just-changed) works that
  part out again.
- **`labelThread`, `unlabelThread` and `moveThread` are one mechanism underneath,** as a place is a label. They have
  their own verbs because labels add up, and moving has options and guards. A rule can't put on a tenth
  [label](ORGANISING.md#labels). It is skipped, and logged.
- **`notify phone=true` also notifies about what a rule filed elsewhere,** and about a sender that "people only"
  leaves out. A device set to nothing stays silent, and nothing is ever sent for spam or for what is already read.

### Setting a field of the message

**`setMessage` sets a detail of the message that core keeps** (the owner, 2026-12-28). A new one is a new row here,
and not a new action.

| Field | May be | If several rules set it | By hand |
| --- | --- | --- | --- |
| `read` | `true` | Any is enough | Marking it unread stands |
| `senderKind` | A [kind of sender](ORGANISING.md#who-sent-it-and-what-its-about), such as `"person"` | The first decides | Can't be set by hand. The client makes a rule |

- **`read` never hides something else unread.** A thread's read state [passes over](DATA-MODEL.md#read-state) a
  message that a rule marked read, so a friend's unread email in the same thread still shows.
- **`senderKind` replaces the type's guess,** so a wrong one is put right for everything from an address.

### Joining a thread

**`joinThread` puts the message in a thread.** It is given one of:

| | For |
| --- | --- |
| A module's thread, such as `findThread.thread` or `order.thread` | A reply finding its conversation, or everything about one order |
| An ID, `th_…`, for **a thread you picked** when making the rule (the owner, 2026-12-27) | Every nightly backup report in one thread |
| `new` | Each of these in a thread of its own |

**Joining a thread that isn't there yet starts it** (the owner, 2026-12-28). When core finds no thread it still
answers with [a reference](MODULES.md#references), to a new one. That is a choice like any other. **A missing value
isn't:** the module failed or had nothing to look up, so the action is skipped and the next rule gets its turn. If the
two looked the same, a crash would split a conversation.

The first `joinThread` that can be done wins. **One that can't isn't a choice.** It can't when:

- **The thread you picked is being deleted, or gone.** If it was merged, the message goes to the one it was merged into.
- **The thread is in `spam`,** unless [everything in it is from this same verified
  sender](DATA-MODEL.md#trash-spam-and-new-mail).
- **The message is `suspect`,** whichever rule asks, even if "Suspect mail" is off or has broken. It can only
  start a thread of its own.
- **It is your rule, and the sender isn't verified.** Otherwise a stranger could forge their way in.

**A rule of yours with a `joinThread` must check who sent the message,** in an `if` **above** it: `message.from` or
`message.domain` with `is`, or `contacts.labels` with `contains`, **where `contacts` was given `message.from`.** With a
fixed address it would say nothing about the sender. Otherwise the rule can't be saved. Below would be too
late, as [actions above an `if` still count](#rules). `isNot` and `containsNot` aren't such checks.

For a thread you picked:

- **An answer to you stays with its conversation.** "Replies to you" is above your rules, so it goes first,
  unless you turn it off.
- **The message still registers its own [keys](TYPE-CONTRACT.md#how-core-finds-the-thread),** so replies to it land in
  the same thread. A key another thread already uses is left alone, and no merge is suggested.
- **The place follows the usual rules.** In an archived thread, each report would bring it back to `inbox`. So the
  same rule usually says `moveThread place=archive` as well. The client offers that, and a summary of your own, as
  otherwise each report is a paid summary of the whole thread.
- **There is no limit on how long a thread gets.** A commit costs the same however long it is, a client gets [a page of
  messages at a time](PROTOCOL.md#calls), and a summary reads a limited amount.
- **If the thread is deleted, the rule stays,** [marked](#turning-a-rule-off) as having nowhere to send mail.
- **It works for new mail only.** Moving what is already here needs [splitting and
  merging](DATA-MODEL.md#moving-merging-and-splitting), which come later. A mistake until then is a message in the wrong
  thread, visible, with nothing lost.

### Tags

**A tag is a key and a value on a thread, such as `order.number` = `ct_shop/1001`,** so that later mail can find it (the
owner, 2026-12-28). People see labels, and never need to see tags. A client may show them under a thread's details.

- **`tagThread value=order.number` makes the key from where the value came from:** the module's real name, whatever
  `as` says, and the value's name. So no rule can write under a name that isn't the value's own.
- **A tag leads to one thread.** A thread can have several values for one key, and up to 50 tags.
- **When another thread already has that tag, it moves only if one of your rules chose this message's thread.** So a
  reply that merely quotes an order takes nothing, but a courier who wrote before the shop did can be put right.
- **A tag that leads to a thread in `spam`,** or one being deleted or gone, leads nowhere. If the thread was merged,
  it leads to the one it went into.
- **Nothing is tagged for a sender who isn't verified, for `suspect` mail, or in `spam`.** Otherwise a forged email could lie in wait for
  the real one.
- **For mail already here,** a tag that another thread has is left alone.
- **The two sides are apart.** A module [asks which thread has a tag](MODULES.md#questions), and a rule says what is
  tagged. A module can't set one.
- **Keys of your own,** as in `tagThread value=order.tracking key="my.parcel"`, connect two plugins that know nothing
  of each other. A key is text written in the rule, never a reference, or a stranger's text could choose it. A small module,
  `taggedThread`, looks them up. **They can wait** until there are two such plugins.

**Two that arrive at once:** one commit goes through. The other finds that its answer has changed, runs again, and
joins the first one's thread.

### Adding a message

**A rule can add a message of its own to the thread** (the owner, 2026-12-27), such as a next step, "Fix the
pipeline", when one fails.

- **Only types that core saves and that are private, for now.** That goes by [the type's
  manifest](TYPE-CONTRACT.md#private-types), and is checked when the rule is saved and again when it runs. A type that
  core doesn't know is refused.
- **It is quiet.** It isn't incoming or unread. It runs no rules, moves nothing and notifies nobody, and sits just
  after the message that caused it. If the rule also archives, it is archived too.
- **Marked as written by that rule,** on the message and on the card. Deleting the rule leaves it there.
- **Once for each message and rule, however often delivered.** Its ID comes from those two. So a rule that says
  `addMessage` twice adds only the first.
- **A chatty sender can't fill a thread.** A rule adds nothing while its last one in the thread is still
  [open](ORGANISING.md#messages-to-be-done). For a type without `untilDone`, such as a note, it adds one to a thread,
  ever. The thread row remembers the last one from each rule, for up to 20 rules, and any more are skipped.
- **Nothing is added to a thread in `spam` or `trash`,** or one that is about to start there.
- **It is saved in the same commit as the message that caused it,** which [has room](DATA-MODEL.md#commits). So no
  client sees one without the other, and nothing can be lost between them.
- **Text** is plain, at most 500 characters, never translated.
- **For mail already here,** it adds one to each thread, for the newest message that matches, and none where the rule
  has added one before. Undoing removes those you haven't changed or finished.

### Finishing messages

**`finishMessages` marks done the [open messages](ORGANISING.md#messages-to-be-done) that a rule added** (the owner,
2026-12-28), whatever their type: this rule's own, or those of the rule it names. So "Build passed" can clear up after
"Build failed", with `finishMessages rule=build-failed`.

- **Only in this message's thread,** so the two must be [kept together](#tags).
- **Never yours.** One you wrote, changed or reopened stays open.
- **It comes before `addMessage`.** So a rule can finish its last one and add a fresh one.
- **It is recorded as done by the rule,** and you can reopen it.
- **If the named rule has been deleted,** what it left can still be finished, as each message says which rule wrote it.
- If the pass arrives before the failure, the message stays open, and you finish it.

### Summaries

**A rule says how a message counts towards its thread's summary** (the owner, 2026-12-27), by naming a **summariser**
(the owner, 2026-12-28). Three are built in:

| `summariser=` | The message's text | The thread shows |
| --- | --- | --- |
| `standard` | Goes to the model | One AI summary of the whole thread, as [designed](README.md#background-work) |
| `none` | **Never goes to any summary model,** even when a later message in the thread is summarised | An AI summary of the other messages. If there are none, no summary, and the client shows the preview |
| `text`, with `text="…"` | Goes to the model only if a later message leads to an AI summary, as it is part of the conversation. **To keep it out as well, use `none`** | Your text, for as long as the newest incoming message is one the rule matched |

- **A summariser isn't a module.** It works in the background, minutes after the commit, and nothing waits for it.
- **A thread has one summary.** The rules choose for each message, and the newest incoming message that isn't `none`
  says which summariser the thread uses.
- **Your text is yours:** plain, at most 200 characters, never translated, and not marked as written by AI. It is set in
  the same commit as the message, costs nothing and goes to no model.
- **`none` is about summaries only.** The message is still [indexed for search](../SEARCH-DESIGN.md), which uses AI
  models of its own. Two of them see its text: one to index it, and one to put results in order, which runs outside
  Australia ([decision 6](README.md#decisions-for-the-owner)). No rule can change that (the owner, 2026-12-27), and a
  client mustn't describe `none` as keeping mail from AI.
- **A later message that doesn't match** takes your text off the thread, whatever other rules say. So "Build failed
  again" doesn't hide a person's reply. "Summarise", if it is on, then has an AI summary written.
- **A message that no rule chose a summariser for counts as `none`.** So with ["Summarise"](#the-default-rules) off, no
  text goes to a summary model unless a rule of yours says so. A summary already there stays as it is.
- **No model call is made if nothing has changed:** neither [what it would read, nor which
  summariser](DATA-MODEL.md#commits). So a message with `none` costs nothing, and nothing is summarised for ever.
- **`none` for mail already here** takes the old AI summary away at once. One is then made from what is left, if
  anything is. The client says first how many threads would be summarised, as that costs money.
- **Your rules never saw mail that was in `spam`.** So if you take a thread out, their `summariseThread` steps run on
  its messages first, before any text goes to the model. Then "Summarise" does, if it is on.
- `summariser=standard` does nothing for a type that says it has no text worth summarising.
- **Your rules never match a private message, so none of this changes notes.** Whether they are summarised is for their
  type to say, in its manifest.
- Nothing may act on a summary, whoever wrote it, and no rule can read one.

**More summarisers can be registered later,** say one for long newsletters. The rules won't change. Each new one is the
owner's own decision on its cost, model and Region, and is shown with those when you pick it.

### When your rule moves a thread

**A rule may archive, or move to any other place** (the owner, 2026-12-27). `place=day` needs [a day](#days-and-delays).
[Trash and spam](#trash-and-spam) have limits of their own.

The danger is hiding something the user hasn't seen. So **a rule decides about the message that matched, not about
the rest of its thread:**

| The thread is | Your rule moves to `archive` or a waiting place | Your rule moves to `inbox` or `now` |
| --- | --- | --- |
| New | It starts there | It starts there |
| In `archive` or `trash` | It goes there. So an archived thread stays archived, and what a rule files is never left in the trash to be deleted | It goes there |
| In `inbox` or `now` | It stays, as other mail in it may be unseen, unless the rule says [`wholeThread`](#the-whole-thread) | It stays |
| In a waiting place | It stays, with the same exception. This message doesn't bring it back | With "Answers" on, this isn't a choice of place, and "Answers" applies as usual. With it off, it goes there |

- **It takes the place of "Answers" and "Back again" for that message.**
- **A later message that the rule doesn't match brings the thread back as usual,** by "Back again". If a person
  replies in a thread of notifications your rule archives, you see it.
- **A client always shows that a rule did it, and which.** The thread is in `all` and in every search, and stays unread
  unless the rule also says `setMessage read=true`.
- No [phone notification](CLIENT-NEEDS.md#phone-notifications) is sent for a message that a rule files anywhere but
  `inbox` or `now`, unless a rule says `notify`.

#### The whole thread

A rule that archives can say **`wholeThread=true`**, to archive the thread even from `inbox`, `now` or a waiting place
(the owner, 2026-12-28). It must be asked for on the rule, and the client says what it does. **It works only if, since
the thread was last in the archive:**

- **every incoming message was put there by one of your rules,** and not by a reply header. Several senders are fine,
  as an order has a shop and a courier
- **you haven't moved the thread or written in it,** or changed or reopened something a rule added, and
- **no message in it is [open](ORGANISING.md#messages-to-be-done),** after `finishMessages`. So a rule that
  forgets to clear up hides nothing.

The thread row holds the first two as [one yes or no](DATA-MODEL.md#account-rows-threads-and-messages), so a long thread
costs no more to check.

**What is left is a real danger:** a security alert that quotes the order number is joined by the same rule, and is
archived with the rest. It would still be unread, in every search, and marked as archived by that rule.

#### Days and delays

**`moveThread place=day` needs a date,** which may come from the message (the owner, 2026-12-28). A built-in module,
`dates`, does the sums:

```text
run dates as pay from=bill.due daysBefore=3 within=60
moveThread place=day date=pay.day
```

- **A date may be a stranger's, so it is limited.** `dates` gives nothing for a day that isn't after today, or is more
  than `within` days ahead: 60 unless the rule says otherwise. Core refuses more than 400, whatever a module says.
- **A bad or missing date isn't a choice of place,** so the message stays where you will see it. A module leaves out a
  date it isn't sure of, such as 3/4.
- **"In two weeks"** is `from=message.arrived daysAfter=14`.
- **A date is all it needs.** The thread comes back [when that day starts](ORGANISING.md#when-a-day-starts), at 7 am in
  the account's time zone unless you change it. If the same rule put the thread in `day` already, a newer date replaces the
  old one.

**`moveThreadLater` moves a thread after a delay,** such as archiving a login code after an hour. The thread first goes
wherever the other rules say.

- **Only to `archive` or `trash`,** after 1 hour to 30 days, in whole hours. It can be up to an hour late.
- **Read or unread makes no difference.** A rule may already archive at once, and this is gentler.
- **It is set only if the thread ends up in `inbox` or `now`,** and is new, or could be [archived
  whole](#the-whole-thread).
- **Any of these cancels it:** you move the thread, say you still want it, or write in it; or another message arrives,
  though that one's own rule can set it again.
- **It is kept in the entry for the thread's place,** which goes when the thread moves. A thread has one due row at
  most, for its day, its delay or its emptying.

#### Trash and spam

**Your rules may move to `trash` and `spam` too** (the owner, 2026-12-27). "Block this sender" is a button that makes
a rule moving their mail to `spam`. While ["Emptying"](#turning-a-default-off) is on, mail there is deleted after 30
days, unseen, so these moves do less than the others:

- **They only decide where a new thread starts.** In a thread already here, the message just doesn't bring it back,
  wherever the thread is. Otherwise one matching message could send a whole conversation to be deleted.
- **They can't delete for good.** That is only for you, and "Emptying".
- **Blocking goes by `message.claimedFrom`,** as forging a blocked address shouldn't get through.
- **A thread they put in `spam` has the same [protections](DATA-MODEL.md#trash-spam-and-new-mail)** as any other:
  somebody else's message can't join it.
- **The client says, before such a rule is saved,** that what it matches will be deleted after so many days, or kept
  out of sight if "Emptying" is off, and shows the matches. The rules list shows how many threads each has put there
  that aren't deleted yet.

## What core makes sure of

No step is needed for these. **No rule that is broken, missing or turned off weakens any of them:**

- The message is stored.
- **It is in a thread, and the thread has a place.** That is ["after everything"](#after-everything).
- [What may join a thread](#joining-a-thread), whichever rule asks, and what may be [tagged](#tags). So `suspect` mail
  joins nothing and sets no tag, even with "Suspect mail" off.
- A day must be [a date that can be used](#days-and-delays), and only what is in `trash` or `spam` can be deleted.
- Text goes to a summary model only if [a rule says so](#summaries).
- Mail that stays in `trash` has [its full number of days](DATA-MODEL.md#trash-spam-and-new-mail) there.
- In a thread that is in `spam`, only the summary your rules chose counts. Nothing they say moves it, labels it, adds
  to it or notifies you.
- What you did by hand [stands](#actions).
- **How things are done safely:** exactly one place, [`seen`](ORGANISING.md#moving-a-thread-that-has-just-changed) on
  every move by hand, and [the order things are erased in](DATA-MODEL.md#deleting-for-good).

These may look like rules, and aren't, as each is a fact with one right answer: which account a message is for;
whether it is a copy of one already here; whether the sender is who they say, which the type finds out; who can see a
private message; and `unread`, `sent`, `drafts` and `all`, which are worked out.

### After everything

**Two last rules always run, whatever the others did** (the owner, 2026-12-28). They are the only ones that can't be
turned off, as every message must be in a thread, and every thread in a place (the owner, 2026-12-29):

```text
rule no-thread "No thread yet"
  run message
  if message.thread missing
  joinThread thread=new

rule no-place "No place yet"
  run currentThread
  if currentThread.place missing
  moveThread place=inbox
```

- **They are real rules, and this is exactly what runs.** `message.thread` is there once a rule has joined the
  message to a thread, and `currentThread.place` once the thread has a place. Both [say how things are
  now](MODULES.md#built-in-modules), whatever an earlier rule was given.
- **Core runs them on their own, after the list.** So no `stop` skips them, and they run even if the rules above broke
  the handler. A client shows them last, and they can't be changed.
- **"No place yet" is how new mail gets to `inbox`.** No default does it.
- There are two because a rule ends at an `if` that doesn't hold, and a message may need only the second.
- **Below them is a safety net in core's code.** If the handler doesn't work at all, or the actions can't be carried
  out, core itself stores the message in a new thread, in `inbox`.
- When "No thread yet" chose the thread, the message says so like for any rule, and a client can too.

## When something fails

| | What happens |
| --- | --- |
| [A module fails](MODULES.md#when-a-module-fails) or is slow | It gives no values. The rule goes on, and an `if` on one doesn't hold, unless it is `isNot` or `missing` |
| A rule breaks, as with a step that isn't one | **It ends there, and the next rule runs.** What it had asked for still counts. Its `stop` doesn't, as it never got there |
| The actions can't be carried out | None of them count. [Core itself](#after-everything) stores the message, in a new thread in `inbox`, with no summary and no notification. An alarm. The same if the handler itself fails |
| The commit has to start again | The rules run again, as they are by then. [What modules gave is kept](MODULES.md#keeping-results) while it is still true |
| Something might have said `summariser=none` | **The text is kept from the summary model.** That is when a rule that says it, or has a step that can't be read, either broke or used a module that failed. One you [turned off](#turning-a-rule-off) doesn't count. It holds whichever summariser another rule picked. `summariser=text` is dropped too, as [it would let the text through later](#summaries) |
| "Suspect mail" or ["Spam check"](#spam-check) breaks, or is off | The mail is in `inbox`, where you see it. Suspect mail still [joins nothing](#joining-a-thread) and sets no tag. Spam is then like any other mail, and could join a thread by a reply header |

Each is logged with the rule's ID and the module, and never the message. The rules list shows a rule whose modules keep
failing.

## Checks when saving

The handler relies on none of these to be safe. They catch mistakes. A rule is refused, on or
[off](#turning-a-rule-off), if:

- it doesn't fit [the schema](#the-stored-form), or has anything after a `stop`
- its ID is `you` or `core`, as [a label](ORGANISING.md#labels) says one of those, or a rule, put it there, or `true`
  or `false`
- a value has no `run` for it above, in the same rule, or its module doesn't give it
- a module isn't there, or [isn't turned on](MODULES.md#approving-a-plugin) for this account
- a `run` or an action has an argument it doesn't take, lacks one it needs, or is given the wrong kind
- an ID isn't of the kind that is wanted there, such as a rule's ID in `label`. A `thread` goes only in `joinThread`,
  and a `date` only in `date`, or either in a module's argument of that kind
- a list is compared with anything but `contains`, `containsNot`, `exists` or `missing`, or `atLeast` is given anything but a number
- it is yours, and has [`joinThread` with no check of the sender above it](#joining-a-thread), an action before its
  first `if`, or an action that is only core's
- it has two of an action where only the first counts
- a tag's [`key`](#tags) isn't text written in the rule
- its `text` isn't a literal, or has `{` or `}` in it, which are kept for [filling in values
  later](MODULES.md#later-patterns-of-your-own)
- `addMessage` names a type that [sends, that others can see](#adding-a-message), or that core doesn't know.

**Limits:** 200 rules for an account; 20 steps in a rule; 20 values in an `if`; for one message, 10 different modules,
4 tags asked about or set, 2 messages added and 2 finished. The last three keep [the commit](DATA-MODEL.md#commits)
within its limit.

**Past a limit for one message, the first ones count and the rest are skipped,** and logged. A module that would be
the eleventh, or would ask about a fifth tag, counts as [failed](MODULES.md#when-a-module-fails). A message that
isn't finished stays open, and so keeps its thread from being [archived whole](#the-whole-thread).

## Making one

The client starts from a message, shows the details it really has, and the user picks which matter and how each must
match. Nothing is picked for them. **The form can stay "if this, do that".** It adds the `run` steps itself, and
needn't show them.

`POST /rules:preview` takes an unsaved rule, and returns:

- **the threads it matches**, with what each action would have done, and any that an earlier rule would have decided
- **near misses:** messages for which exactly one condition fails, and which. They show whether a rule is too narrow
- **for `joinThread`,** how the messages would be grouped, which couldn't join, and why
- **for a day,** the date each would come back, and which had none that could be used, and
- **how many messages would need a plugin run,** and what that would cost. A preview calls no plugin. It uses what is
  kept, and says which messages it can't answer for.

**It answers from what is true now.** Contacts and tags may have changed since a message came, so it can differ from
what happened then.

It reads one address's messages if the rule has a `message.from` that `is` something, and otherwise the newest.
It examines at most 2,000, and says how far back it got.

**Saving a rule affects new mail.** For mail already here you choose each action on its own, done as a job that can be
undone, since what it changed keeps the job's ID and what was there before:

- **Labels, tags, summaries, read state and kind of sender** change for every message that matches.
- **[A message is added](#adding-a-message)** once to each thread.
- **Threads move** with more care. Only those still in `inbox` in which **every** incoming message matches. Each is
  checked again in the commit that moves it. Undoing puts back only the threads still where the job left them.

## The default rules

**Every account starts with these on, and you can turn any of them off, and on again** (the owner, 2026-12-29). They
are in one data file. Core's code knows none of them by name but "Emptying", for [when it is turned on
again](#turning-a-default-off).

- **Some have a value to change. Their steps can't be edited** (proposed). To make one do something else, turn it off
  and write your own. So a release can still improve them, and an edited one never needs the checks that yours do.
- **Their order is fixed** (proposed), some before your rules and some after.
- **Yours can only run when a message arrives, for now.** So there is nothing to put in place of a default in [the other
  lists](#the-other-lists).

**When a message arrives:**

| | Rule | Steps | You can change | When it is off |
| --- | --- | --- | --- | --- |
| **First** | Suspect mail | `run` message; `if` `message.suspect` is true; `moveThread place=spam`; `stop` | – | It goes where other mail does, still marked as suspect. Your rules and plugins see it, and its text reaches the summary model. It still can't join a thread or set a tag |
| | [Spam check](#spam-check), later | [Below](#spam-check) | The level | Nothing is scored, so nothing is paid for it, unless a rule of yours does. Spam is then like any other mail: your rules, plugins and the summary model see it, and it can join a real thread by a reply header |
| | Replies to you | `run` findThread; `if` `findThread.youWrote` is true; `joinThread thread=findThread.thread` | – | "Join" still does it, but a rule of yours can put the answer in another thread first |
| **Yours** | Your own rules | In the order you choose | Everything | – |
| **Last** | Join | `run` findThread; `joinThread thread=findThread.thread` | – | Each message starts its own thread, unless it answers you or a rule of yours joins it |
| | Answers | `run` message; `run` currentThread; `if` `currentThread.place` is listen, desk, think or day; `if` `message.automatic` isNot true; `moveThread place=now` | Which of these places | A reply stays in the waiting place, unread, with no notification. A thread in `day` still comes back on its day |
| | Back again | `run` currentThread; `if` `currentThread.place` is archive or trash; `moveThread place=inbox` | – | New mail stays in `archive`, unread, with no notification. In `trash` too, where the thread is deleted [the full number of days after that mail](DATA-MODEL.md#trash-spam-and-new-mail) |
| | Summarise | `run` message; `run` currentThread; `if` `message.canSummarise` is true; `if` `currentThread.place` isNot spam; `summariseThread summariser=standard` | – | No summary unless a rule of yours asks for one, and no text goes to a summary model |
| | Notify | `run` currentThread; `if` `currentThread.place` isNot archive, listen, desk, think, day, spam, trash; `notify phone=true` ([on your phone](CLIENT-NEEDS.md#phone-notifications)) | For each device: nothing, people only, or everything | No notification, for new mail or a thread that comes back, unless a rule of yours says `notify` |

**Then [the two that always run](#after-everything),** "No thread yet" and "No place yet". They aren't defaults, and
nobody can turn them off or change them: `"enabled": false` is refused.

### The other lists

They hold only default rules for now:

| When | Rule | Steps | You can change | When it is off |
| --- | --- | --- | --- | --- |
| `message.saved`, or sent, by you | New thread of yours | `run` currentThread; `if` `currentThread.isNew` is true; `moveThread place=now` | – | It starts in `inbox` |
| | Summarise | As above, and the same switch | – | As above |
| `day.comes` | Its day | `run` currentThread; `if` `currentThread.place` is day; `if` `currentThread.isDue` is true; `moveThread place=now` | – | The thread stays in `day`, past its day, until you move it or "Answers" does |
| `delay.over` | Its delay | `run` currentThread; `if` `currentThread.isDue` is true; `moveThread place=currentThread.next`, the place [your rule chose](#days-and-delays) | – | `moveThreadLater` does nothing. The thread stays where it is |
| `daily`, for threads that are due | Emptying | `run` currentThread; `if` `currentThread.place` is trash or spam; `if` `currentThread.isDue` is true; `deleteForGood` | How many days a thread is given, 30 unless you choose, from 7 to 90 | Nothing is deleted until you do it |

- **What you chose yourself counts as the first choice:** the thread you write in, and the place you gave a new one.
- **Suspect mail starts a thread of its own,** as "Suspect mail" stops before any rule joins it to one. It isn't
  labelled, summarised or notified about, and your rules don't see it.
- **"Notify" names the places that are quiet.** A thread nobody has placed yet is about to go to `inbox`, so you are
  told about that one.
- **New mail goes to one place, `inbox`,** which a client shows as Sweep. There is no second label for it.

### Turning a default off

**It works as for [any rule](#turning-a-rule-off):** it changes what happens next, and not mail already here. For "Its
day", "Its delay" and "Emptying", a thread that is already waiting counts as "next", whoever set its day or delay, as
they do the moving and the deleting.

**[What core makes sure of](#what-core-makes-sure-of) stays the same.** The rest follows from the steps, and from these
(proposed):

- **"Its day", "Its delay" or "Emptying" off:** the job passes over that account's due rows, which stay. Your own
  deletions still happen, [of a thread](DATA-MODEL.md#deleting-for-good) or [of one
  message](CLIENT-NEEDS.md#changing-and-deleting-a-note).
- **"Its day" or "Its delay" on again:** every thread whose time has passed moves within the hour.
- **"Emptying" on again:** nothing is deleted by date until the full number of days after that. Otherwise a year of mail
  could go that night.

**The client must warn before turning one off that could hide mail, lose it or keep it for ever,** in plain words:

| Rule | Such as |
| --- | --- |
| Suspect mail, Spam check | "Forged mail and spam will be among your real mail, and AI will summarise it" |
| Join | "Replies won't be kept with the conversation they answer" |
| Answers | "If somebody answers in a thread you put aside, it will stay there. You won't be told" |
| Back again | "New mail in an archived thread will stay in the archive. In a thread in Trash, it will be deleted after 30 days. You won't be told" |
| Its day | "Threads you put off won't come back by themselves", and how many are waiting |
| Its delay | "Your rules that archive or delete later will do nothing", and which |
| Emptying | "Trash and spam will be kept until you delete them" |

### Spam check

```text
run message
if message.type is email
run contacts email=message.from
if contacts.count is 0
run spam
if spam.score atLeast 90
moveThread place=spam
stop
```

- **It skips your [contacts](ORGANISING.md#contacts)** (the owner, 2026-12-28), so your sister's mail can't be lost to
  a bad score. Everybody you have written to is one. `message.from` is there only for a verified sender, so mail
  forged in your sister's name has no contact, and is scored.
- **If the contacts can't be read, nothing is scored,** as `is 0` doesn't hold. That shows too much, and hides nothing.
- **"Suspect mail" comes first and asks nothing about who you know.** While it is on, a forgery it catches still goes
  to spam.
- **If her account is stolen,** the spam really is from her address, and gets through to where you see it.
- **It is above every rule that joins,** because spam that joined a real thread would either hide it or be hidden in
  it. So a slow module misses its chance.
- **Your own rules can use `spam.score` as well,** at a lower level, say to label. The module doesn't run again.
- **A score that comes late is an event of its own,** with its own list. It moves the thread to `spam` only if the
  message started it, nothing else has joined, and you haven't read it, moved it or added anything. Otherwise the
  client only shows a warning. With "Spam check" off, it moves nothing.

## Later: sending

**No rule can send anything now. The design leaves room for it** (the owner, 2026-12-28), such as an automatic reply.
It would need no new action: `addMessage` with a type that sends, such as `type=email`, which then goes through the
usual [draft](CLIENT-NEEDS.md#drafts) and [send](CLIENT-NEEDS.md#cancelling-a-send), with the same delay in which to
undo. Until then such a type is refused, by [its own manifest](TYPE-CONTRACT.md#1-registration).

A mistake would reach strangers in your name, so it needs all of this first:

- **Who it goes to is an address reference that core gave,** and never text from a message or a module.
- **Only to a verified sender,** and never in answer to `automatic`, bulk or suspect mail.
- **At most one to an address in a set time,** a week say. Two systems that answer each other would otherwise never
  stop.
- **Marked as automatic,** in the way each type has, so that others don't answer it.
- **Never on a replay, after a restore or for old mail.**
- **A first, safer form that only leaves a draft,** with a next step to look at it. You send it.

## Considered, and left out

| | Why not |
| --- | --- |
| **Counting,** such as "the third failure this week" | A rule would need a memory of other mail. Two deliveries at once, a restore or a run over old mail would each count differently. Which parcels of an order have come [can be known from tags](MODULES.md#questions) |
| **Quiet hours** | They are about a device, not a message. They belong with [its notification settings](CLIENT-NEEDS.md#phone-notifications) |
| **Nested rules, "or" between conditions, and "else"** | A list in an `if` covers several values, and two rules cover the rest. The spike's rules needed none |
| **A special "no thread" thread** | [After everything](#after-everything) does it more simply |
| **"When to ask 'Still want this?'"** as a rule | It would need a timer and a commit for each thread. The client works it out from the place's `at` and `keptAt`, and how long to wait is [its own setting](PROTOCOL.md#settings-for-each-app) |

## Still open

From [the spike](../../../spikes/rules/README.md), which has more on each:

- **Anyone with the label a rule goes by is trusted with the others' parcels.** A shop that quotes another's
  tracking number can draw the courier's later mail to its own thread. The mail stays unread and in every search.
- **A security alert** that a rule of yours joined [can be archived with the rest](#the-whole-thread).
- **A new order that arrives as a reply** to an earlier email starts a thread of its own, away from that email.
- **A rule that doesn't check the sender can be fooled,** as "Newsletters" can, into archiving forged mail.
- **Not tried at all:** real parsers, how long a call takes, how often real mail makes rules run again, and what a
  plugin costs. Nor were labels taken off by hand, days that come, moves that cross a message, previews or old mail.
