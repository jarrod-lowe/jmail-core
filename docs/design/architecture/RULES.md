# Rules

Everything about rules is here: how one is stored and written, what it can do, and what core makes sure of.
[MODULES.md](MODULES.md) has the other half, which is where a rule's information comes from.
[ORGANISING.md](ORGANISING.md) says what labels, places and open messages mean.

**"The rules engine itself must remain very, very simple. Complexity is in crafting the rules themselves, and individual
points of complexity in plugins"** (the owner, 2026-12-31). So a feature that needs a cleverer engine is a module, an action
or a rule instead.

**The handler that runs rules is very simple. What is hard is in modules, and in core's carrying out of the actions**
(the owner, 2026-12-28). [A spike](../../../spikes/rules/README.md) has run this design on invented mail. What it
couldn't prove is [at the end](#still-open). It is all proposed, except where it names the owner.

**Built so far** (5.3, and part of 6.14): the list for a message that arrives, with eight of [its starting
rules](#the-starting-rules), and the rules [after everything](#after-everything). The engine is
`internal/kernel/rules/rules.go`, and the rules are in two data files beside it. [The modules](MODULES.md#the-registry) are
listed in `internal/kernel/modules`, and the actions are in
`internal/kernel/intake/place.go`. An account's own rules are in `internal/kernel/ownrules`.

**Each account runs its own copy of the starting rules** (the owner, 2026-12-31). This **supersedes** what the owner had
agreed earlier that day, that every account runs the rules in core's own file:

- **Core makes the copy when something first needs it:** the first message to come in, or the first change to a rule. So an
  account from before there were copies gets one too, and nothing has to be wiped or moved over.
- **`GET /rules` gives what the copy would be until then,** and writes nothing.
- **The labels that the starting rules name come with the copy** (6.21), as [below](#labels-that-come-with-the-starting-rules).
- **Clearing an account's data clears its rules,** and the next message brings the starting ones back.
- **A stored rule that can't be read is left out,** and logged with its ID. The rest still run, and the mail is stored.
- **If the rules change while a message is being stored, core starts that message again,** with the new ones.
- **Any of them can be added, changed, moved, turned off and deleted** (6.14 and 6.15), a starting rule too, with [three
  calls](#adding-changing-and-deleting-a-rule).

The owner also agreed on 2026-12-31 that until later steps need more:

- **There are all the [comparisons](#conditions),** but only the actions `joinThread`, `moveThread`, `labelThread`,
  `unlabelThread` and [`setMessage`](#setting-a-field-of-the-message), and the modules `message`, `findThread`, `thread`,
  since 5.8 [`github`](MODULES.md#github), and since 6.13 [each type's own](MODULES.md#a-message-types-own). They don't give
  `type`, `text`, `hasFile`, `arrived`, `canSummarise`, `isNew` or `hasOpen` yet. Since 6.20 there are also the action
  [`setTimer`](#timers), and the modules [`timer`](MODULES.md#timer), [`times`](MODULES.md#times) and
  [`account`](MODULES.md#account), and since 6.21 [`contacts`](MODULES.md#contacts). A step with anything unknown ends its rule, and is logged with the rule's ID. In a rule for a message, a `run` is the
  exception: with a name that nothing has, it gives nothing, as a type may have gone (6.13).
- **If the rules' code crashes, an error is logged,** and there is no alarm until step 8.5.
- **The row of a message says which rule chose its thread, `threadBy`, and which its place, `placeBy`.** Each is `core` for a
  rule after everything. If its thread stayed where it was, there is no `placeBy`.

**A rule is a list of steps, read from top to bottom,** run **when** something happens. An account starts with [some
rules](#the-starting-rules), and from then on they are like any you make. So "your rules" here means all of them. There
are four kinds of step:

| Step | Does |
| --- | --- |
| `run` | Asks a [module](MODULES.md) for [named values](#values), for the steps below it in this rule. **It never ends the rule,** even if the module fails |
| `if` | One [condition](#conditions). **If it doesn't hold, the rule ends,** and the next one starts |
| `do` | One [action](#actions), such as `moveThread` |
| `stop` | [Ends the list](#order-and-stop). No rule below it runs |

- **No else, no loops, and no rule calls another.**
- **Actions above an `if` that doesn't hold still count.** So "label it, and if it also failed, add a next step" is
  one rule.

## The stored form

**A rule is JSON. That is all core stores, and all the [API](PROTOCOL.md#calls) takes and gives** (the owner,
2026-12-29). The text that these documents use is [only for showing one to a person](#how-rules-are-shown-here).

```json
{
  "id": "orders",
  "when": "message.arrives",
  "name": "Orders",
  "description": "Keeps an order in one thread, whoever writes.",
  "steps": [
    { "run": "message", "args": { "message": { "ref": "trigger.message" } } },
    { "run": "contacts", "args": { "address": { "ref": "message.from" } } },
    { "if": ["contacts.labels", "contains", [{ "id": "lb_orders" }]] },
    { "run": "order", "args": { "message": { "ref": "trigger.message" }, "issuer": { "ref": "contacts.id" } } },
    { "if": ["order.thread", "exists"] },
    { "do": "joinThread", "args": { "message": { "ref": "trigger.message" }, "thread": { "ref": "order.thread" } } },
    { "do": "tagThread", "args": { "thread": { "ref": "joinThread.thread" }, "value": { "ref": "order.number" } } },
    { "do": "labelThread", "args": { "thread": { "ref": "joinThread.thread" }, "label": { "id": "lb_shopping" } } },
    { "stop": true }
  ]
}
```

**Every rule can have a description** (the owner, 2026-12-28), to say why it is there. It is optional, plain text of
up to 500 characters, never translated, and nothing acts on it.

**Any rule can be turned off, with `"enabled": false`** (the owner, 2026-12-29). It is optional, and a rule without it
is on. [What off means](#turning-a-rule-off).

**`from` is on a copy of a [starting rule](#when-starting-rules-change),** and says which, and its `rev`. A client can set those
two, and core works out `edited`: whether the steps differ from that version's. Nothing that runs rules reads any of it.

**Every argument is named for what it holds, and there are exactly three ways to write a value** (the owner,
2026-12-28):

| | In JSON | As shown here |
| --- | --- | --- |
| **A reference** to a value from a `run` or [`joinThread`](#joining-a-thread) above, or from [the trigger](#order-and-stop) | `{ "ref": "order.number" }` | `order.number` |
| **A constant**, the ID of something you picked | `{ "id": "lb_shopping" }` | `lb_shopping` |
| **A literal**: text, a choice that a module gives, a number, true or false | `"text"`, `"dispatched"`, `3`, `true` | The same |

A constant is written straight into the step and needs no `run`. As it is an ID, renaming the label changes no rule.
The thread `new` is a new thread.

**A constant doesn't say what kind of thing it is, as what it is written beside does:** the action's argument, or the
value that an `if` compares it with, whose kind is in [the module's manifest](MODULES.md#the-manifest). So `label`
takes only a label, and `thread.place` is compared only with places. This is checked when the rule is saved.

**Two things of different kinds could share an ID,** such as a label and a place. So these are checked when the rule
runs, too:

- **An action's ID must exist as the kind its argument takes.** `label` looks only among labels. If there is none, the
  action is skipped.
- **Each ID in a module's result** must be of the kind its manifest declares, and [one it was
  given](MODULES.md#references).

An `if` that compares IDs of different kinds is refused only when saving. The handler just compares the two IDs. What it
compares with is always a list, even of one, and any one in it is enough.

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
    "when": { "enum": ["message.arrives", "message.preSend", "message.saved", "time.comes", "thread.moved"] },
    "name": { "type": "string", "minLength": 1, "maxLength": 80 },
    "description": { "type": "string", "maxLength": 500 },
    "enabled": { "type": "boolean" },
    "from": {
      "type": "object", "required": ["id", "rev", "edited"], "additionalProperties": false,
      "properties": { "id": { "type": "string" }, "rev": { "type": "integer" }, "edited": { "type": "boolean" } }
    },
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
      "type": "object", "maxProperties": 12,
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
            { "$ref": "#/$defs/valueName" }, { "enum": ["is", "isNot", "contains", "containsNot",
                                                       "startsWith", "endsWith", "atLeast"] },
            { "type": "array", "minItems": 1, "maxItems": 20, "items": { "$ref": "#/$defs/value" } }
          ] }
      ] } }
    },
    "do": {
      "type": "object", "required": ["do", "args"], "additionalProperties": false,
      "properties": {
        "do": { "enum": ["joinThread", "tagThread", "labelThread", "unlabelThread", "moveThread", "setTimer",
                         "summariseThread", "addMessage", "finishMessages", "setMessage", "holdMessage",
                         "sendMessage", "notify", "deleteForGood"] },
        "args": { "$ref": "#/$defs/args" }
      },
      "oneOf": [
        { "properties": { "do": { "const": "joinThread" }, "args": { "required": ["message", "thread"] } } },
        { "properties": { "do": { "enum": ["setMessage", "holdMessage", "sendMessage"] },
                          "args": { "required": ["message"], "properties": { "thread": false } } } },
        { "properties": { "do": { "enum": ["tagThread", "labelThread", "unlabelThread", "moveThread", "setTimer",
                                           "summariseThread", "addMessage", "finishMessages"] },
                          "args": { "required": ["thread"], "properties": { "message": false } } } },
        { "properties": { "do": { "enum": ["notify", "deleteForGood"] },
                          "args": { "oneOf": [{ "required": ["message"] }, { "required": ["thread"] }] } } }
      ]
    },
    "stop": {
      "type": "object", "required": ["stop"], "additionalProperties": false, "properties": { "stop": { "const": true } }
    }
  }
}
```

### How rules are shown here

**Nothing reads this text, and nothing may be built to.** It has no grammar, and an example may be worded in any way
that makes it clear. This is the rule above:

```text
rule orders "Orders"
  | Keeps an order in one thread, whoever writes.
  run message message=trigger.message
  run contacts address=message.from
  if contacts.labels contains lb_orders
  run order message=trigger.message issuer=contacts.id
  if order.thread exists
  joinThread message=trigger.message thread=order.thread
  tagThread thread=joinThread.thread value=order.number
  labelThread thread=joinThread.thread label=lb_shopping
  stop
```

One line is one step. A line that starts with a bar is the description, and `as` is another name for a `run`, `"as"`
in JSON. Several values are shown as the list that they are, as in `if thread.place is ["trash", "spam"]`, though a
place is an ID, so `{ "id": "trash" }` in JSON.

## Order and stop

**Each trigger has its own list, and each rule has one trigger, its `when`** (the owner, 2026-12-29). What you see in a
list is exactly what runs. Hardly any rule would act on more than one trigger, and those that would, for the summary
and the notification, are separate choices anyway.

| `when` | Runs once for | Gives |
| --- | --- | --- |
| `message.arrives` | Each new message | `trigger.message` |
| `message.preSend` | Each draft, [when you press Send](#before-a-message-goes) and before it goes | `trigger.message` |
| `message.saved` | Each message that core has for good: a note [when you save it](#after-you-save-or-send) (11.7), and later one you send once the time to cancel is over, just **before** it goes | `trigger.message` |
| `time.comes` | Each thread whose [timer](#timers) has come | `trigger.thread` |
| `thread.moved` | Each thread, [after its place has changed](#after-a-thread-moves), whoever changed it | `trigger.thread`, and `trigger.movedBy`: `you`, `core`, or `rule:` and the rule's ID, such as `rule:its-time` |

**All five give `trigger.now` too, the moment when it happens. Nothing else is there without a `run`, and a
[module](MODULES.md) gets only its arguments** (the owner, 2026-12-29). So one that wants a thread can be used
wherever a rule has a thread to give it. That `trigger.now` is in the account's time zone is **superseded** (6.20): a moment
has none, and [`times`](MODULES.md#times) is given one.

- **You choose the order. `stop` ends that run of the list** (the owner, 2026-12-29). Nothing below it runs, except
  [after everything](#after-everything). Few rules need one: of the starting rules, only the three that send mail to
  `spam`, and "Emptying".
- **The handler only collects the actions.** Core works out what they come to and carries them out together at the
  end, in [one commit](DATA-MODEL.md#commits): join, finish messages, add messages, then tags, labels, place and timer.
- **A rule sets off others in one way:** [`thread.moved`](#after-a-thread-moves), when it moves a thread. A message it
  adds sets off none, and a [repeated delivery](TYPE-CONTRACT.md#message-id-and-duplicates) runs nothing.
- **What you did by hand [stands](#actions),** but a rule for a later message or time may move a thread that you moved.
  The thread you write in is only [what the message asks for](#after-you-save-or-send), and the rules decide.
- **Every action names what it acts on** (the owner, 2026-12-29), as `message=` or `thread=`. That may only be the
  trigger's message, the thread that message is in, or `trigger.thread`, and never another thread that the rule looked
  at. Any other is skipped.
- **A thread action needs its thread, so order matters.** In the `message` lists, a rule below one that joins has
  `message.thread`. A rule that joins has [`joinThread.thread`](#joining-a-thread). One above every join has neither, so
  its thread actions are skipped.
- **In `time.comes` and `thread.moved` there is no message,** so a rule there can only label, move, set a timer, notify
  and delete (proposed). That it can't mark anything is **superseded** (6.26): it can mark the thread, with
  [`setThread`](#marking-a-thread-seen-or-unseen). `holdMessage` is only for `message.preSend`. So far, a rule for either can run
  `thread`, `timer`, `times` and `account`, and move, label, mark and set a timer (6.20).

**A rule that ends early lets a wider one below act.** If the module that reads bills fails, "Newsletters" might archive
the bill. So a wide rule names its exceptions, with [`containsNot`](#conditions).

### After you save or send

**A rule puts a message of yours in its thread, as for mail that arrives** (the owner, 2026-12-29). The call that
creates it may ask for one, `wantedThread`. Rules read that as `message.wantedThread`, and this starting rule accepts
it:

```text
when message.saved

rule where-you-wrote-it "Where you wrote it"
  run message message=trigger.message
  if message.wantedThread exists
  joinThread message=trigger.message thread=message.wantedThread
```

It is a rule like any other, to edit, move or delete. One above it can choose another thread, on any condition. This one
puts whatever you write about a project in the project's thread, wherever you wrote it:

```text
rule harbour "Harbour project"
  run message message=trigger.message
  if message.subject startsWith "Harbour:"
  joinThread message=trigger.message thread=th_harbour
```

- **`message.wantedThread` is missing** if none was asked for. If that thread was deleted for good, `joinThread` does nothing, so the
  message is saved in another thread, and the answer says which. Once threads can be merged, it is the one it was merged into.
- **If none was asked for,** the [starting rule](#the-starting-rules) "New thread of yours" gives it a new one, in `now`. A subject
  alone never joins a message to anything. That "Join" is in this list too is **superseded** (11.7): `message.wantedThread` is the
  only new value, and nothing needs `thread.isNew`.
- **So far a rule here can run** `message`, `contacts`, `thread`, `timer`, `times` and `account`, and join, move, label and set a
  timer. None of the type's code runs, so it has no variables of its type. Nor are there rules for a message of yours that its type
  took in, such as one you sent with another program.
- **With no rule that gives it a thread or a place,** the rules [after everything](#after-everything) do. So it starts a thread in
  `inbox`, and one written in a thread in `trash` brings that to `inbox`. One in `spam` stays there.
- **An account that has its rules [doesn't get the two by itself](#when-starting-rules-change).** Its rules page offers them.
- **For a message you send, what the rules [before it went](#before-a-message-goes) chose comes first,** as if they were
  above this list.

**They run in the call that saves the message** (the owner, 2027-01-02), and one commit stores it in the thread that they chose. So the
answer has the thread, and there is never a message without one. They only read a few rows, so that takes no longer than for mail that
arrives.

- **A crash or a retry never makes two, or loses one.** The same `Idempotency-Key` gives the same message, in the one thread.
- **If the rules' code crashes,** core does as [after everything](#after-everything) does when the handler fails: a new thread in
  `inbox`.
- **[A restore](DATA-MODEL.md#backup-restore-and-export) doesn't run them.** The kept file says which thread it was in.
- **For a message you send, they run once [the time to cancel](CLIENT-NEEDS.md#cancelling-a-send) is over, and before it
  goes** (proposed, for 12.4). One commit gives it its thread and hands it to its type to send. So its thread is there before anybody
  can answer it. Until that commit it is a draft, so cancelling has nothing to undo. What the recipient is told it answers
  doesn't depend on its thread. If the rules keep failing, it goes after one minute of trying at most.

That the call stores the message with no thread, and `jobs` runs the rules a moment later, is **superseded**. It was there so that a slow
plugin never makes you wait. There are none so far. The step that brings the first has to decide whether a rule here may use one.

### Changing what goes

**A rule can ask for a change to a message that you send, such as storing an attachment for download instead of sending it**
(the owner, 2027-01-02). It changes nothing itself: **it adds the change to a list that runs after the rules.** It comes
after the first email has gone (12.12), and the action has no name yet. The rest is proposed, but for the last point:

- **The list runs once [the time to cancel](CLIENT-NEEDS.md#cancelling-a-send) is over, and before the message goes to its
  type.** So nobody waits for it, and it may be slow.
- **It works on the copy that goes, in the order that the rules asked.** The stored message is the changed one, so you can see what
  was sent.
- **Holding or cancelling drops the list,** and the draft is as you wrote it. So sending it again can't change it twice.
- **The rules that hold a message read what you wrote,** and not what a change will make of it.
- **Each change is a plugin's,** of core's or of a type's. So what is special to one type stays out of core and of the engine.
- **If a change fails, the message isn't sent, and you are told why** (the owner, 2027-01-02). Otherwise a photo could go with
  its location still in it. This differs from a [rule that breaks](#before-a-message-goes), which stops nothing.

A signature isn't one of these. A client adds it, so that you see it as you write (the owner, 2027-01-02).

### Turning a rule off

**The handler never sees a rule that is off.** It keeps its steps, its name and its place in the order.

- **It is checked when saved, like any other,** and again when you turn it on. If something it needs has gone since, it
  stays off and the reply says why.
- **What it did stays.** A timer it set still comes. `finishMessages`
  can still name it.
- **It protects nothing while it is off,** not even with `summariser=none`.

**Off by you isn't the same as stopped by jmail.** A rule that something is wrong with keeps its `enabled`, and the API
gives a `problem` beside it, which is worked out each time and never stored:

| `problem` | What the rule does meanwhile |
| --- | --- |
| `labelDeleted`: it uses a label you deleted | Nothing. It counts as [broken](#when-something-fails) (proposed), so if it says `summariser=none`, text is still kept from the model |
| `moduleOff`: it runs a plugin that is off, or was removed | It runs, and the plugin [gives nothing](MODULES.md#turning-a-plugin-off) |

**There is no `threadGone`** (the owner, 2026-12-31), for a rule that joins a thread that was deleted. That is
**superseded**: such a rule runs, [doesn't join](#joining-a-thread), and the rules below decide.

**So far there is only `labelDeleted`** (6.14). It is for any of your own labels that the rule names, in an `if` too. Such a rule
can still be added, changed and turned on, as [the checks](#checks-when-saving) don't look for the label. One that was never there
is the same.

So restoring a label brings back only the rules you hadn't turned off yourself.

### Adding, changing and deleting a rule

Agreed with the owner on 2026-12-31:

- **A new rule must say where it goes,** as the order decides so much. `position` has exactly one of `before` and `after`, with
  the ID of another rule in the list of its `when`, and `at`, which is `first` or `last`. The client picks the new rule's `id`.
- **A change can have the `name`, `description`, `enabled`, `steps` and `position`,** each on its own or together. `id` and `when`
  never change. An empty `description` removes it.
- **Deleting has no undo, but the answer has the whole rule.** To add it again, send that without `from` and `problem`, and with
  a `position`. It is then a rule like any other, and no copy of a starting rule.
- **A rule that is added or changed can say with `from` which starting rule it matches** (6.23), as [below](#when-starting-rules-change).
- **A rule for an event that doesn't run yet is refused,** as nobody would see that it does nothing.
- **A mistake is answered with its place and a code,** such as `/steps/2/args/place` and `notThere`, and all the mistakes of a
  rule at once. [The codes](PROTOCOL.md#errors) are for a client to put in its own words.
- **The rules after everything can't be changed.** To these calls, there are none of those IDs.

### What a rule can be made of

**`GET /v1/rule-parts?lang=en` gives an editor all that it can offer,** with the names to show (6.27, agreed with the owner on
2027-01-01). Core checks a rule with the same lists when it is saved. So an editor needs no list of its own, and a new module or
action appears by itself.

| | Says |
| --- | --- |
| `steps`, `trigger` | The names of `run`, `if`, `do` and `stop`, and of what the values of an event have in front |
| `events` | For each `when`, the values that it gives, and the modules and actions that its rules can use |
| `modules`, `actions` | The arguments and the values of each, with their kinds, and all the `values` of a choice. `needsAny` is for an action that needs at least one of those that aren't `needed`, as `setMessage` does |
| `comparisons` | Each, and whether it takes a list of values |
| `kinds` | For each kind of value: how it can be compared, how one is written, and which values from above fit there |
| `limits` | How much a rule can have |

- **An editor doesn't have to know any kind.** `written` says whether to offer a box for text or a number, yes and no, the choices,
  or a list of IDs. `of` says to add the account's own labels to those, or its threads. `refs` says which values from above fit.
  So `threadToJoin` is a kind of its own, with `new`. That the place to move to is one too, `placeToMoveTo`, is
  **superseded** (6.20), as a rule can move a thread to any place. `addressOrList` is one too (6.21), where a text or a list of texts
  fits, or an address that is written.
- **`takesOwn` says that a step can have arguments under names of the rule's own,** as [`setTimer`](#timers) can: how many, of
  what kind, and which names they can't have. `givesOwn` says that a module gives values under such names, as
  [`timer`](MODULES.md#timer) does (6.20). Both are of the kind `value`, which is written as text, a number, yes or no, or an ID.
  An editor can't know which values there are, so it has to let people write the name.
- **Names and explanations come from core** (the owner, 2027-01-01). They are core's own names with spaces put in, and a plain
  sentence for each event, module, action and value. Gaps are filled [as in the words](PROTOCOL.md#languages). So far they
  are only in English.
- **Only what an event lists can be used in its rules.** Anything else is refused when it is saved, as `unknownModule` or
  `unknownAction`. The engine knows nothing of this.
- **The `version` is a hash of all of it in every language,** and also the reply's `ETag`. `Cache-Control: private, no-cache` lets a
  client keep the reply if it asks each time whether that is current, and core then answers with an empty 304. A browser does this by
  itself. Startup gives the version too, for a client that keeps its own copy.
- **It is worked out for each request,** from lists in the code, which took about 0.2 ms in a benchmark, and from what the
  types of message registered with, which is one query (6.13). That it reads no table is **superseded**. Keeping it in S3
  was considered: AWS's HTTP API can't forward to a private bucket, and a type's own values are only known once the type
  registers.
- **A type's own values are one more module, in the type's own words** (6.13). A new word in any language changes the `version`, as
  a release would. If a type stops giving a value, a rule that uses it stays as it was, and finds the value missing. Core
  checks it again only when its steps change, or when it is turned on.
- **`internal/kernel/ownrules/parts.go` has the lists, and `parts.json` the phrases.** Tests fail if anything has no phrase, if a
  module or an action is for no event, or if the checks refuse what the lists offer, or take what they don't.
- **Later steps only add to it,** such as the other events.

## Values

**Every value has the name of what gave it in front: a `run`, [`trigger`](#order-and-stop), or `joinThread`** (the
owner, 2026-12-27). After `run` order there is `order.number`. `as` gives a run another name, for running a module
twice.

- **A name belongs to its rule.** So moving or deleting one rule never breaks another.
- **Each value has a kind,** which the [module's manifest](MODULES.md#the-manifest) gives: `text`, `choice`,
  `address`, `yesNo` (`true` or `false`), `number`, `time` (a moment), `type` (a message
  type), a `message`, a reference to a `thread` or `place`, `labels`, a list of them, or `addresses` or `texts`, lists too. **A
  `type` is an ID that core gives,** so it is compared with a constant, `{ "id": "email" }`.
- **When is always a moment** (the owner, 2027-01-02). That there is a `date` too, a day with no time, is **superseded**. Days,
  hours and time zones are only for [`times`](MODULES.md#times), and for a module that reads them in a message. In a rule a
  moment is only there or missing, and only a reference can give it.
- **[`timer`](MODULES.md#timer) gives values whose kind nobody knows until the rule runs,** as another rule or a person chose them.
  So they can be used anywhere that one of their kinds could be, but for `at`, `message` and `thread`. One of the wrong kind is
  found as the rule runs: the step does nothing, or the rule ends there, and it is logged.
- **A value may be missing,** as when a message has no order number, or the module failed. An action with a missing
  value for any argument is skipped, and the rule goes on.

**What an action acts on is a constant you picked, or a reference that core made.** Text from a message is never an ID,
even if it looks like one, as a stranger can write most of it. Three things from a message go further, each within
limits: a **time** may set [a timer](#timers), a value may be [stored as a tag](#tags), and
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
| `startsWith`, `endsWith` | Text starts, or ends, with one of these. For a list, one of its items does | No |
| `atLeast` | A number is this or more | No |
| `exists` | There is a value. Takes no list | No |
| `missing` | There is no value. Takes no list | **Yes** |

- **"Except" is one more `if`** (the owner, 2026-12-28):

  | Except… | |
  | --- | --- |
  | from Moana or Hana | `if message.from isNot ["moana@post.example", "hana@post.example"]` |
  | from somebody in your contacts | `if contacts.id missing` |
  | from somebody labelled Family | `if contacts.labels containsNot lb_family` |
  | to anybody labelled Family, with `run contacts address=message.to` | `if contacts.labels containsNot lb_family` |
  | with "invoice" in the subject | `if message.subject containsNot "invoice"` |

  An exception is one condition. "Except from Moana **and** about invoices" is a rule of its own above, with a `stop`.
- **`containsNot` doesn't hold for a missing value, unlike `isNot`.** Otherwise "except Family" would act on Family's
  mail whenever the contacts couldn't be read. An empty list isn't missing. It doesn't hold
  either if what it is compared with is missing or is empty text, or if the value isn't text or a list.
- **Empty text is never in a text, or at its start or end,** or such a rule would act on everything.
- **`startsWith` and `endsWith` are for text** (the owner, 2026-12-29): the kinds `text`, `choice` and `address`, and
  the lists `addresses` and `texts`. Spaces at either end are ignored, of the value and of what it is compared with. So
  `message.to endsWith "@club.example"` holds if the message goes to anybody there. Write the `@`, as `"club.example"` alone is also the end of `evilclub.example`.
- **An exception about the sender needs a verified one.** Without that, `message.from` is missing and `contacts` isn't
  called. So `contacts.id missing` and `message.from isNot` hold, even for your sister's real mail if her provider's
  checks fail. "Except Family" doesn't, and leaves that mail alone.
- **Case is ignored. Every other character counts,** so `build-bot@example.com` and `build.bot@example.com` differ.
- **No regular expressions,** as a bad one can stall intake.
- **`isNot` and `missing` also hold when a module has failed.** So use them only where holding is the
  safe way round. "`contacts.count` isNot 0" would trust a sender who isn't verified. "atLeast 1"
  wouldn't. In a rule that only stops for people you know, `isNot 0` is right.

**`message.from` is there only when the sender is verified.** So a rule that uses it can't be fooled by a forged
email. `message.claimedFrom` is what the message says, whoever sent it, for rules that are safer done than not, such
as blocking a sender, or keeping your clinic's text from the AI even if its email is badly set up. Core lets a rule
use it for anything, and [doesn't stop a risky one](#what-core-doesnt-stop).

## Actions

| Action | Acts on | Other arguments | If several rules reach one | By hand | Mail already here |
| --- | --- | --- | --- | --- | --- |
| [`joinThread`](#joining-a-thread) | `message` | `thread`: by reference, or picked, or `new` | The first that can be done decides | – | No |
| [`tagThread`](#tags) | `thread` | `value`: one that a module gave. Later, [`key`](#tags) | All are added, up to 4 | – | Yes |
| `labelThread` | `thread` | `label` | For each label, the first to put it on or take it off decides, even if that changes nothing | One you took off stays off | Yes |
| `unlabelThread` | `thread` | `label` | The same | **Takes off only one that a rule put on** | Yes |
| [`moveThread`](#when-your-rule-moves-a-thread) | `thread` | `place`. **It [cancels the thread's timer](#moving-a-thread-cancels-its-timer)** | The first that can be done decides | A rule for a later message or time can move it again | Yes, if still in `inbox` |
| [`setThread`](#marking-a-thread-seen-or-unseen) | `thread` | `seen`: `true` or `false`. Only in `time.comes` and `thread.moved` | The first decides | What you mark in the same change stands | Yes |
| [`setTimer`](#timers) | `thread` | `at`, and up to 10 of the rule's own, which [`timer`](MODULES.md#timer) gives back. **A [later move cancels it](#moving-a-thread-cancels-its-timer)** | The first that can be done decides | One set in the same change as a move stands. A rule for a later message or time can set another | Yes, with the move, or [for `thread.moved`](#making-one) |
| [`summariseThread`](#summaries) | `thread` | `summariser`. With `summariser=text`, `text` | `none` wins. Otherwise the first decides | – | Yes |
| [`addMessage`](#adding-a-message) | `thread` | `type`, `text` | Each adds its own, up to 2 | One you deleted or finished stays so | Yes, one a thread |
| [`finishMessages`](#finishing-messages) | `thread` | `rule`: this one or another | All its [open](ORGANISING.md#messages-to-be-done) ones are finished, up to 2 | One you wrote, changed or reopened stays open | No |
| [`setMessage`](#setting-a-field-of-the-message) | `message` | One or more fields | It depends on the field | It depends on the field | Yes |
| `notify` | `message` or `thread` | `phone`: `true` or `false` | The first decides | Reading it first means none is sent | No |
| [`holdMessage`](#before-a-message-goes) | `message` | `text`, and perhaps `allowSendAnyway=false`. Only in `message.preSend` | All count | You may send it anyway, if the rule checks for that | No |
| [`deleteForGood`](#deleting-for-good) | `message` or `thread` | – | Once is enough | – | No |
| `sendMessage`, only for [core's own rule](#before-a-message-goes) | `message` | – | – | – | – |

**None that you can use sends anything now,** and [that comes later](#later-sending), if at all. **Limits go by what
an action does, or where a value came from, and never by whose rule it is** (proposed).

- **"First" is from the top of the list, for each action on its own.** One rule can decide the place and a later one the
  summary.
- **What was decided is stored on the message,** with which rule decided. Background work follows that, and doesn't
  run your rules again. So changing or deleting a rule changes nothing that has already arrived, unless you apply it
  to old mail or [take a thread out of `spam`](#summaries). Only a [move that crosses a
  message](ORGANISING.md#moving-a-thread-that-has-just-changed) works out its place again.
- **`labelThread`, `unlabelThread` and `moveThread` are one mechanism underneath,** as a place is a label. They have
  their own verbs because labels add up, and moving has options and guards. A rule can't put on a tenth
  [label](ORGANISING.md#labels), nor one that you took off. It is skipped, and logged. **If the thread ends
  up in `spam`, no rule changes its labels.** When [a move runs the rules again](ORGANISING.md#moving-a-thread-that-has-just-changed),
  they decide only its place.
- **Notifications come [only while the app is open](CLIENT-NEEDS.md#phone-notifications)** (the owner, 2026-12-31). What
  `phone` and a device's settings then mean is settled in goal 13.
- **`notify phone=true` also notifies about what a rule filed elsewhere,** and about a sender that "people only"
  leaves out. A device set to nothing stays silent, and nothing is ever sent for spam or for what is already read.

### Setting a field of the message

**`setMessage` sets a detail of the message that core keeps** (the owner, 2026-12-28). A new one is a new row here,
and not a new action.

| Field | May be | If several rules set it | By hand |
| --- | --- | --- | --- |
| `seen` | `true`, or `false` | The first decides. Until 2026-12-31 it was to be only `true`, and any was enough | Marking it unseen stands |
| `senderKind` | A [kind of sender](ORGANISING.md#who-sent-it-and-what-its-about), such as `"person"` | The first decides | Can't be set by hand, only by a rule |
| `about` | [What it is about](ORGANISING.md#who-sent-it-and-what-its-about), by reference, as a module such as [`github`](MODULES.md#github) gave it. It can't be written in a rule | The first decides | The same |

- **`seen` never hides something else unseen.** A thread is unseen [if any message in it is](DATA-MODEL.md#read-state) (5.6), and
  the rule marks only its own, so a friend's unseen email in the same thread still shows.
- **One step can set one field or several,** and needs at least one. For each field, the first rule to set it decides, so a
  rule below can still set another. If a value in a step can't be, the step sets nothing and the rule ends.
- **So far** `seen` (5.4), `senderKind` and `about` (5.8) are built.
- **Set `about` in a step of its own.** If the module gave none, the whole step is skipped, and so would be a `senderKind` in it.
- **`senderKind` and `about` replace what the type said,** so a wrong guess is put right for everything from an address. The
  message and its thread have the rule's, and so do the rules below for `senderKind`, as no module gives them `about`. The [stored envelope](DATA-MODEL.md#backup-restore-and-export) keeps the
  type's.
- **When [a move runs the rules again](ORGANISING.md#moving-a-thread-that-has-just-changed), `setMessage` changes nothing.**
  They see the `senderKind` that the message has by now, so a rule above the one that set it sees that too.

### Joining a thread

**`joinThread` puts a message in a thread,** one that arrives or [one of yours](#after-you-save-or-send). Its `thread`
is one of:

| | For |
| --- | --- |
| A module's thread, such as `findThread.thread` or `order.thread` | A reply finding its conversation, or everything about one order |
| An ID, for **a thread you picked** when making the rule (the owner, 2026-12-27). Less usual, as most rules use what a module gave | Every nightly backup report in one thread |
| `message.wantedThread` | A message of yours, where you wrote it |
| `new` | Each of these in a thread of its own |

**Joining a thread that isn't there yet starts it** (the owner, 2026-12-28). When core finds no thread it still
answers with [a reference](MODULES.md#references), to a new one. That is a choice like any other. **A missing value
isn't:** the module failed or had nothing to look up, so the action is skipped and the next rule gets its turn. If the
two looked the same, a crash would split a conversation.

**It gives a value, `joinThread.thread`: the thread the message is now in** (the owner, 2026-12-29). If a rule above had
joined it already, that is the one. So the same rule can act on that thread. It is missing if the message is in none.

The first `joinThread` that can be done wins. **One that can't isn't a choice.** It can't when:

- **The thread isn't there, or is being deleted.** Then the rules below decide, down to ["No thread yet"](#after-everything)
  (the owner, 2026-12-31). If it was merged, the message goes to the one it was merged into.
- **The message is `suspect`,** whatever became of "Suspect mail". It can only start a thread of its own.
- **The thread has [20 open messages](ORGANISING.md#messages-to-be-done),** and this would be another.

**A thread in `spam` can be joined like any other** (the owner, 2026-12-31). That core refused it is superseded. "More spam"
looks at [who all its mail is from](DATA-MODEL.md#trash-spam-and-new-mail) first, and "Join" never finds one.

**For a message of yours, the one about `suspect` doesn't apply,** as it is there to keep strangers out.

**A rule may join mail to a thread without checking who sent it** (the owner, 2026-12-29), and [that has a
danger](#what-core-doesnt-stop). A careful one has `if message.from is` or `if contacts.labels contains` above its
`joinThread`, with `contacts` given `message.from`, which is missing if the sender isn't verified. `findThread` has
[safeguards of its own](TYPE-CONTRACT.md#how-core-finds-the-thread).

For a thread you picked:

- **The rule goes above "Join",** as that gives every message a thread. Below it, the rule never chooses one. Core takes a
  rule in any position (the owner, 2026-12-31).
- **An answer to you stays with its conversation,** as long as "Replies to you" is above the rule. So a rule that also moves
  the thread looks first at whether the message is in the one you picked:

  ```text
  joinThread message=trigger.message thread=aaaaaaaaaaaaaaaaaaaaaaaaaa
  run thread thread=joinThread.thread
  if thread.id is aaaaaaaaaaaaaaaaaaaaaaaaaa
  moveThread thread=thread.id place=archive
  ```

- **The message still registers its own [keys](TYPE-CONTRACT.md#how-core-finds-the-thread),** so replies to it land in
  the same thread. A key another thread already uses is left alone, and no merge is suggested.
- **The place follows the usual rules.** In an archived thread, each report would bring it back to `inbox`. So the
  same rule usually moves it to `archive` as well. Without a summary of your own, each report also leads to a paid
  summary of the whole thread.
- **There is no limit on how long a thread gets.** A commit costs the same however long it is.
- **If the thread is deleted, the rule stays,** and no longer joins anything. Nothing marks it (the owner, 2026-12-31).
- **It works for new mail only.** Moving what is already here needs [splitting and
  merging](DATA-MODEL.md#moving-merging-and-splitting), which come later.

### Tags

**A tag is a key and a value on a thread, such as `order.number` = `ct_shop/1001`,** so that later mail can find it (the
owner, 2026-12-28). Labels are for people, and tags are for rules. A thread's details give its tags as well.

- **`tagThread thread=joinThread.thread value=order.number` makes the key from where the value came from:** the
  module's real name, whatever `as` says, and the value's name. So no rule can write under a name that isn't the
  value's own.
- **A tag leads to one thread.** A thread can have several values for one key, and up to 50 tags.
- **When another thread already has that tag, it moves only if this message was joined by something other than
  `findThread.thread` or `new`.** So a reply that merely quotes an order takes nothing, but a courier who wrote before
  the shop did can be put right.
- **A tag that leads to a thread in `spam`,** or one being deleted or gone, leads nowhere. If the thread was merged,
  it leads to the one it went into.
- **Nothing is tagged for a sender who isn't verified, for `suspect` mail, or in `spam`.** Otherwise a forged email could lie in wait for
  the real one.
- **For mail already here,** a tag that another thread has is left alone.
- **The two sides are apart.** A module [asks which thread has a tag](MODULES.md#questions), and a rule says what is
  tagged. A module can't set one.
- **Keys of your own,** as in `value=order.tracking key="my.parcel"`, connect two plugins that know nothing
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
- **It is quiet.** It isn't incoming or unseen. It runs no rules, moves nothing and notifies nobody, and sits just
  after the message that caused it. If the rule also archives, it is archived too.
- **Marked as written by that rule,** on the message and in the thread's `open`. Deleting the rule leaves it there.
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
"Build failed", with `rule=build-failed`.

- **Only in this message's thread,** so the two must be [kept together](#tags).
- **Never yours.** One you wrote, changed or reopened stays open.
- **It comes before `addMessage`.** So a rule can finish its last one and add a fresh one.
- **It is recorded as done by the rule,** and you can reopen it.
- **If the named rule has been deleted,** what it left can still be finished, as each message says which rule wrote it.

### Summaries

**A rule says how a message counts towards its thread's summary** (the owner, 2026-12-27), by naming a **summariser**
(the owner, 2026-12-28). Three are built in:

| `summariser=` | The message's text | The thread shows |
| --- | --- | --- |
| `standard` | Goes to the model | One AI summary of the whole thread, as [designed](README.md#background-work) |
| `none` | **Never goes to any summary model,** even when a later message in the thread is summarised | An AI summary of the other messages. If there are none, no summary. The thread row still has its preview |
| `text`, with `text="…"` | Goes to the model only if a later message leads to an AI summary, as it is part of the conversation. **To keep it out as well, use `none`** | Your text, for as long as the newest incoming message is one the rule matched |

- **A summariser isn't a module.** It works in the background, minutes after the commit, and nothing waits for it.
- **A thread has one summary.** The rules choose for each message, and the newest incoming message that isn't `none`
  says which summariser the thread uses.
- **Your text is yours:** plain, at most 200 characters, never translated, and not marked as written by AI. It is set in
  the same commit as the message, costs nothing and goes to no model.
- **`none` is about summaries only.** The message is still [indexed for search](../SEARCH-DESIGN.md), which uses AI
  models of its own. Two of them see its text: one to index it, and one to put results in order, which runs outside
  Australia ([decision 6](README.md#decisions-for-the-owner)). No rule can change that (the owner, 2026-12-27). So
  `none` doesn't keep mail from AI.
- **A later message that doesn't match** takes your text off the thread, whatever other rules say. So "Build failed
  again" doesn't hide a person's reply. "Summarise" then has an AI summary written.
- **`none` wins wherever its rule is in the list** (proposed). If a `stop` meant that a rule which says `none` never
  ran, or it had no `thread` yet, the text is kept back too, as [when such a rule breaks](#when-something-fails).
- **A message that no rule chose a summariser for counts as `none`,** for good. So text goes to a summary model only
  if a rule says so. A summary already there stays as it is.
- **No model call is made if nothing has changed:** neither [what it would read, nor which
  summariser](DATA-MODEL.md#commits). So a message with `none` costs nothing, and nothing is summarised for ever.
- **`none` for mail already here** takes the old AI summary away at once. One is then made from what is left, if
  anything is. That costs money, and [the preview](#making-one) says how many threads would be summarised.
- **Most rules never saw mail that went to `spam`.** So if you take a thread out, the `summariseThread` steps of the
  whole list run on its messages first, before any text goes to the model.
- `summariser=standard` does nothing for a type that says it has no text worth summarising.
- **For a note, the rules for what you save decide.** A type can also say that it is never summarised, in its manifest.
- Nothing may act on a summary, whoever wrote it, and no rule can read one.

**More summarisers can be registered later,** say one for long newsletters. The rules won't change. Each new one is
the owner's own decision on its cost, model and Region, and the API gives those with it.

### When your rule moves a thread

**A rule may move a thread to any place** (the owner, 2026-12-27). [Its timer is
cancelled](#moving-a-thread-cancels-its-timer).

**It takes the thread there from any place, with everything in it** (the owner, 2026-12-29). So one message that matches
can hide or trash a whole conversation. A careful rule looks first:

```text
rule newsletters "Newsletters"
  run message message=trigger.message
  if message.domains contains "news.example"
  run thread thread=message.thread
  if thread.place isNot ["inbox", "now", "listen", "desk", "think", "day"]
  moveThread thread=message.thread place=archive
```

- **This one goes below "Join",** which gives the message its thread, and above "Back again". It moves a new thread,
  which has no place yet, or one that is filed already.
- **`thread.seen` and `thread.hasOpen`** say whether everything else in the thread is seen, and whether anything else is still
  [to be done](ORGANISING.md#messages-to-be-done).
- **The first rule to choose a place wins,** so "Answers" and "Back again" below it do nothing.
- **A later message that the rule doesn't match brings the thread back as usual,** by "Back again". If a person
  replies in a thread of notifications your rule archives, you see it.
- **The thread's place always says that a rule did it, and which.** The thread is in `all` and in every search, and
  stays unseen unless the rule also says `setMessage message=trigger.message seen=true`.

### Timers

**A thread has at most one timer:** a moment, and some values for the rules that run then. `setTimer` sets it, and so can you, by
hand. When the time comes, [the rules for `time.comes`](#when-its-time-comes) run and decide what happens (the owner, 2027-01-02).
This puts a newsletter away after a week, at the hour when your day starts:

```text
when message.arrives

rule newsletter "Newsletter"
  run message message=trigger.message
  if message.subject contains ["newsletter"]
  run account
  run times from=trigger.now plusDays=7 atHour=account.dayStartsAt timeZone=account.timeZone
  setTimer thread=message.thread at=times.time next=archive what="newsletter" extraWeek=false

when time.comes

rule old-newsletter "Newsletter's time"
  run timer thread=trigger.thread
  if timer.what is ["newsletter"]
  moveThread thread=trigger.thread place=timer.next
```

- **`at` is a moment, and nothing else** (the owner, 2027-01-02). [`times`](MODULES.md#times) works it out, with all that there is to
  know of days and time zones, and [`account`](MODULES.md#account) gives your zone and hour.
- **`setTimer` does something only with `thread` and `at`.** Any other argument is the rule's own, and [the module
  `timer`](MODULES.md#timer) gives it back later under the same name.
- **`next` is one of those, and nothing special to core.** Only the starting rule ["Its time"](#the-starting-rules) reads it, and moves
  the thread there.
- **A rule can give up to 10 of its own.** Each is text of up to 500 characters, a number, `true` or `false`, the ID of a place or
  label, or a reference to such a value. All the texts together have up to 2,500 characters, so that a page of threads fits in a
  reply. None can be named `thread`, `at` or `by`.
- **If any of them is missing when the rule runs, there is no timer,** as for [every action](#values).
- **A misspelt name isn't refused,** in `setTimer` or after `timer.`, as core can't know which names other rules use. What has that
  name is missing.
- **Setting a timer replaces the one there was.** In one run of a list, the first rule that can set it decides.
- **One that you set by hand in the same change as a move stands,** and no rule for `thread.moved` sets another.
- **It can come up to an hour late.** One that is already past comes within the hour. One more than 400 days ahead isn't
  set, and then a rule below can set one.
- **It keeps who set it,** `by`: you, or the rule.

**By hand,** [`threads:modify`](PROTOCOL.md#calls) takes the same, and every thread that core gives a client has its timer, with `by`:

```json
{ "at": "2027-01-08T18:00:00Z", "values": { "next": { "id": "archive" }, "what": "newsletter" } }
```

- **A thread in any place can have one,** as what it does is a function of the rules. Only `day`
  [needs one](ORGANISING.md#labels), and only for a move by hand. Clearing that of a thread in `day` leaves it there.
- **It is at most 400 days ahead,** or the call is refused. It can have passed, so that an undo that is late still works, and then it
  comes within the hour.
- **A client that sets one for "Its time" gives `next`.** Without it, and with only the starting rules, the thread stays where it is
  when its time comes.

**Superseded** (the owner, 2027-01-02, in 6.20): that a timer set by hand is a day, that `next` is a part of every timer and always
`now` if you set it (both 6.12), that `setTimer` takes a date, and that the module `dates` works one out.

**Putting a thread off is two steps:** move it to `day`, and set a timer to bring it back. The time may come from the
message (the owner, 2026-12-28). No module reads one from there yet, so this waits for the first [that
does](MODULES.md#plugins-from-other-repos):

```text
  run times from=bill.due plusDays=-3 atHour=account.dayStartsAt timeZone=account.timeZone
  if times.time exists
  moveThread thread=message.thread place=day
  setTimer thread=message.thread at=times.time next=now
```

- **A stranger's time needs a limit** (proposed). It isn't to be used if it has passed, or is more than 60 days ahead unless the
  rule says otherwise. `times` has no such arguments yet. They come with the first module that reads a time from a message.
- **So the `if` comes before the move.** Then a bad or missing time leaves the message where you will see it. A module
  leaves out a date it isn't sure of, such as 3/4.
- **"In two weeks"** is `from=trigger.now plusDays=14`.

#### Moving a thread cancels its timer

**This is the one thing here that happens without being asked for** (the owner, 2026-12-29). Without it, a bill put off
to Friday, that you deal with and archive on Wednesday, would pop back on Friday. In full:

- **When a thread's place changes, its timer goes, with all its values.** It makes no difference who moved it: you, a rule
  in any list, or "Its time".
- **Unless the same run of the list sets one.** Then the thread has that one, whichever step came first. By hand, the
  same goes for a timer in the same request as the move.
- **In that run, a rule below a move finds no timer,** or the one that the run has set. `time.comes` is [the
  exception](#when-its-time-comes).
- **Moving a thread to the place it is already in changes nothing,** so its timer stays.
- **A new message doesn't cancel it,** unless a rule such as "Answers" or "Back again" moves the thread. So a login
  code's thread in `now` is archived after its hour, whatever has arrived since.
- **Nor does anything else:** reading the thread, writing in it, labelling it or saying that you still want it. By
  hand, you can also clear it, or set another.
- **[`thread.moved`](#after-a-thread-moves) runs after this,** so a rule there finds no timer, or the one that came with
  the move.

#### When its time comes

**When a thread's timer comes, the `time.comes` list runs for that thread, once** (the owner, 2026-12-29). Built in 6.25 (the
owner, 2027-01-01):

- **[`timer`](MODULES.md#timer) gives the timer that came,** in the whole run, whatever a rule above has moved or set (6.20). That
  `thread.next` has the place to go to is **superseded**.
- **The function `clock` starts each hour,** and puts a message on the queue `work` for each account. The function `jobs`
  takes those. It looks for that account's threads with [a query for what is
  due](DATA-MODEL.md#account-rows-settings-log-and-jobs), the oldest first, and never a scan. What an outage left behind is
  found too.
- **Each thread is a commit of its own,** which carries out the rules and removes the timer, even if none moved the thread,
  unless one set another. So to do a job twice does nothing the second time. A thread whose timer was changed meanwhile is left alone.
- **If core fails, the thread keeps its timer.** That is when a read or the commit fails, or the rules' code crashes. The others
  are still done. The queue tries the job again a few times, and then sets it aside, with an alarm. The next hour tries again too.
- **If a rule can't go on, it is done all the same.** As for mail, a rule that has a [`problem`](#turning-a-rule-off), or a step
  that can't be read, is left out or ends there, and the other rules still count. A thread that no rule moved then stays where it
  is. That it is tried again an hour later is **superseded**, as it could be for ever. What to do when a module of a plugin fails
  is open until there are some.
- **A thread that comes back stays seen or unseen as it was,** and where its newest message puts it in the list. Its place's entry
  says by which rule it came, when and from where.
- **If a rule moved the thread, [`thread.moved`](#after-a-thread-moves) runs then,** in the same commit (6.26).

#### After a thread moves

**The `thread.moved` list runs once for a thread after its place has changed, whoever changed it:** you, a rule, or its
timer (the owner, 2026-12-29). A new thread's first place counts. **Built in 6.26** (the owner, 2027-01-01), with this starting
rule:

```text
rule archived-is-seen "Archived is seen"
  run thread thread=trigger.thread
  if thread.place is archive
  if trigger.movedBy is you
  setThread thread=trigger.thread seen=true
```

**So a rule, and not a client, decides that archiving marks as seen.** What a rule of yours archives stays unseen, as you may not
have looked at it. This other starting rule is why trash and spam are emptied. It comes with 9.1, as what it is for does:

```text
rule keep-30 "Keep for 30 days"
  run thread thread=trigger.thread
  if thread.place is ["trash", "spam"]
  if thread.timer missing
  run account
  run times from=trigger.now plusDays=30 timeZone=account.timeZone
  setTimer thread=trigger.thread at=times.time
```

- **`thread.timer` only says whether there is one.** [`timer`](MODULES.md#timer) has the rest (6.20).
- **The move has happened,** and cancelled the timer unless one was set with it. No rule here can stop it, but one may
  move the thread again.
- **It runs after the other list, and [after everything](#after-everything),** and sees only where the thread ended up.
  It is a run of its own, so the first to choose here doesn't compete with the first there. It runs only if the thread's place is
  another than before the change, however often rules moved it on the way.
- **It sees all that the change did,** so `thread.seen` counts a message that has just arrived, and `thread.labels` has what
  you put on with the move.
- **`trigger.movedBy` is who chose the place where the thread ended up.** So when new mail brings back a thread as you archive it, that is
  `rule:back-again`, and not `you`. It stays so for the whole run. If a rule here moves the thread on to `archive`, one below it
  sees that place, and still sees `you` if you made the first move.
- **If mail arrives while it runs, nothing is saved and it all starts again,** with that mail there. So no rule marks as seen
  what it didn't see.
- **What it does is in [the same commit](DATA-MODEL.md#commits) as the move,** and shares the [limits for one
  message](#checks-when-saving).
- **A `notify` here is sent whoever made the move,** also for one by hand.
- **Moves made by its own rules don't fire it again.** So nothing can loop, and a rule here that moves goes above "Keep
  for 30 days".
- **If the rules' code crashes, the move stands and nothing else happens.** So a thread in `trash` has no timer
  then, and stays. If a row can't be read, nothing is saved, as for any change, and whoever asked tries again.
- **It doesn't run in a restore, an import, or when core stores a message because [the rules
  failed](#when-something-fails)** (proposed).

**The number of days for each place is a rule, and not a setting** (the owner, 2026-12-29). Edit this one, turn it off,
or copy it for another place. This pair deletes old newsletters:

```text
when thread.moved

rule keep-newsletters "Keep newsletters for 90 days"
  run thread thread=trigger.thread
  if thread.place is archive
  if thread.labels contains lb_newsletters
  if thread.timer missing
  run account
  run times from=trigger.now plusDays=90 timeZone=account.timeZone
  setTimer thread=trigger.thread at=times.time

when time.comes

rule old-newsletters "Old newsletters"
  run thread thread=trigger.thread
  if thread.place is archive
  if thread.labels contains lb_newsletters
  deleteForGood thread=trigger.thread
  stop
```

**A new number is for threads that move from then on.** For the others, [apply the rule](#making-one).

#### Marking a thread seen or unseen

**`setThread` with `seen=true` marks the whole thread seen, and with `seen=false` marks the last message that came in unseen**
(6.26), as [by hand](DATA-MODEL.md#read-state). `seen` is the only field so far, and has to be there.

- **Only a rule with no message can use it.** One for a message that arrives [marks that message](#setting-a-field-of-the-message).
- **If you mark the thread in the same change as you move it, that stands.** So a client can undo an archiving, with the place and
  `seen` that the thread had.

#### Trash and spam

Mail in `trash` and `spam` is deleted unseen by ["Emptying"](#the-starting-rules) when its [timer](#timers) comes.
["Keep for 30 days"](#after-a-thread-moves) sets that.

- **"Emptying" leaves alone a thread that has a `next`,** and "Its time" moves it there.
- **Blocking a sender is putting the label "Blocked" on them** in [your contacts](ORGANISING.md#contacts), or on a whole
  domain (the owner, 2026-12-29). A new account starts with that label, an ordinary one, and with the rule "Blocked
  senders" (6.21). It goes by `message.claimedFrom`, as forging a blocked address shouldn't get through.
- **Somebody in a blocked domain who has a contact of their own without the label gets through,** as [the closest match
  wins](ORGANISING.md#a-contacts-addresses). If one who is blocked answers in a conversation, that answer is in `spam` in a thread
  of its own, and the conversation stays where it was.
- **With the starting rules, somebody else's message [doesn't join](DATA-MODEL.md#trash-spam-and-new-mail) a thread they put
  in `spam`.**
- **Core saves such a rule like any other.** [The preview](#making-one) gives what it matches, and when that would be
  deleted. `GET /rules` gives how many threads each rule has put there that aren't deleted yet.

#### Deleting for good

**`deleteForGood` works in every list** (the owner, 2026-12-29). The rest is proposed. **In the `message` lists it
takes only `message`, and in the other two only `thread`.** So a rule for an email can't delete a thread, though one
that moves a thread may [set off another that does](#what-core-doesnt-stop). It is hidden at once and [erased 7 days
later](DATA-MODEL.md#deleting-for-good), as when you delete something yourself.

- **A message deleted as it arrives** still joins its thread for the other actions, so "Build passed" can finish the
  next step and then delete itself. But it is never shown, indexed, summarised or notified about. If it joined no thread
  that was there already, none is made, and there is nothing else to do.
- **Other rules still act on its thread,** so "Back again" may bring an archived one back. Put `stop` after
  `deleteForGood` if nothing below should run.
- **Something you send still goes.** Your copy is deleted once its type reports that it went, and stays if it didn't.

### Before a message goes

**A rule can hold a message when you press Send** (the owner, 2026-12-29), such as one that says "see attached" and
has no file. These rules are in the list for `message.preSend`, and an account starts with these two:

```text
when message.preSend

rule forgot-file "Forgotten attachment"
  run message message=trigger.message
  if message.sendAnyway isNot true
  if message.text contains ["see attached", "is attached"]
  if message.hasFile is false
  holdMessage message=trigger.message text="You mention an attachment, but there isn't one." allowSendAnyway=true

rule blocked-people "Blocked people"
  run message message=trigger.message
  if message.sendAnyway isNot true
  run contacts address=message.to
  if contacts.labels contains lb_blocked
  holdMessage message=trigger.message text="This goes to someone you blocked."
```

The second finds the person in To, Cc or Bcc, or by their whole domain.

- **Each list runs once** (the owner, 2026-12-29). Press Send, and this one runs. If the message is held, it stays a
  draft. If not, what the rules chose is written on it. When [the time to cancel](CLIENT-NEEDS.md#cancelling-a-send)
  is over, [`message.saved`](#after-you-save-or-send) runs, and one commit does it all.
- **What was chosen when you pressed Send stands,** as the first to choose wins, and `none` wins from either list. It
  isn't checked again. A thread that is gone by then counts as not chosen, with what was chosen for it. If you cancel,
  it is all dropped.
- **A rule here can do anything a rule for `message.saved` can,** such as label the thread, choose it, or add a next
  step. A draft is in no thread, so one that acts on the thread first says
  `joinThread message=trigger.message thread=message.wantedThread`. A `stop` ends only its own list.
- **`holdMessage` works only here.** Its `text` is written in the rule, up to 200
  characters. All holds count, and the answer gives them together, each with its rule.
- **`message.text` is only what you wrote,** and not what is quoted below it. [`message.to` and
  `message.toCount`](MODULES.md#who-a-message-is-to) say who it goes to, Bcc included.
- **The rule decides whether you can send it anyway** (the owner, 2026-12-29). `message.sendAnyway` is true when the
  draft is sent with `sendAnyway`, and editing the draft clears it. A rule that gives way checks it above its hold, as
  here. A firm one doesn't. Core never skips a hold.
- **`allowSendAnyway` only tells the client whether sending it anyway may help,** and is `true` if left out. It may if
  every hold says `true`. So a firm rule says `false`. Core passes it on, and never compares it with the steps. A rule
  that says `true` and doesn't check just holds the message again, which does no harm.
- **The sent message keeps that it was sent anyway.**
- **A rule or module that breaks holds nothing,** as a mistake mustn't stop your mail. So a hold doesn't count if its
  rule broke, even afterwards, or used a module that failed or is off. Otherwise `if order.number missing` would hold
  every message while `order` was down. **The same goes for `deleteForGood`, in every list** (proposed).
- **It runs only for types that send,** so never for a private message, such as a note. Rules for those go in
  `message.saved`. To look at the thread that the draft [asks for](#after-you-save-or-send), a rule here says
  `run thread thread=message.wantedThread`.

**No rule here changes the message itself.** It can [ask for a change](#changing-what-goes), which is made later.

After this list, core runs one fixed rule. It isn't in your list, as deleting it would mean mail that silently never
goes. The fixed ones that give [a thread and a place](#after-everything) come only after `message.saved`:

```text
rule send "Send it"
  run message message=trigger.message
  if message.held missing
  sendMessage message=trigger.message
```

**`message.held` is there once a rule has held it.** If even "Send it" can't run, the message stays a draft, and the
answer is an error. What happens [between the client and core](CLIENT-NEEDS.md#when-a-message-is-held) is on another
page.

## What core makes sure of

No step is needed for these. **No list of rules weakens any of them,** whatever is broken, missing, off or out of order:

- The message is stored. One that a rule deletes is kept, hidden, for 7 days.
- **It is in a thread, the thread has a place, and new mail isn't left in `trash`** unless a rule chose that. One of
  yours is there [as soon as its rules have run](#after-you-save-or-send). That is
  ["after everything"](#after-everything).
- [What may join a thread](#joining-a-thread), and what may be [tagged](#tags). So `suspect` mail joins nothing and
  sets no tag.
- A thread has [one timer](#timers) at most, and it is never more than 400 days ahead.
- A message you send goes, unless [a rule holds it](#before-a-message-goes), and then the answer says which.
- Text goes to a summary model only if [a rule says so, and none says `none`](#summaries).
- For mail whose thread ends up in `spam`, only the summary your rules chose counts. Nothing they say labels it, adds
  to it or notifies you. This goes by where the thread is after [`thread.moved`](#after-a-thread-moves). If that list
  takes it out again, nothing refused is given back.
- What you did by hand [stands](#actions).

### What core doesn't stop

**Core carries out the rules you have, and never asks "are you sure?".** It gives a client the facts, mostly in [the
preview](#making-one), and what a client does with them is [its own affair](README.md#invariants). So nothing in core
stops these:

- **A rule that deletes mail nobody has seen,** itself, or by way of `trash` or `spam`.
- **A rule that moves a thread without [looking first](#when-your-rule-moves-a-thread).** A conversation with mail you
  haven't seen goes to `archive`, `trash` or `spam`, or loses [the timer you gave
  it](#moving-a-thread-cancels-its-timer).
- **A timer that comes when things have changed.** A login code's thread is archived after its hour, even if somebody
  has since answered in it, as in `now` a new message moves nothing. A rule can check `thread.seen` first.
- **A thread in `day` that no timer brings back,** as when its date was more than 400 days ahead. It waits until
  something arrives.
- **A rule for `thread.moved` that deletes.** If another moves whole threads for an email, that email deletes a thread.
- **A rule that joins mail to a thread without [checking who sent it](#joining-a-thread).** Anybody who writes what it
  looks for is then in that thread, beside the real mail, and whatever else the rule says is done to it. **If the thread is in
  `spam`, so is that mail, and you may never see it** (the owner, 2026-12-31).
- **A rule that deletes by place, below "Its time".** It would delete what was just moved to `trash`, as `next` is
  gone by then. So "Emptying" goes first (the owner, 2026-12-29).
- **Turning off, deleting or moving a rule that others need,** as with ["Blocked senders"](#the-starting-rules).
- **A rule that trusts `message.claimedFrom`** for something that matters.
- **A new starting rule that closes a hole, and that nobody has taken.** [Core only lists it](#when-starting-rules-change).
- **Spending money on mail already here,** on summaries or plugin runs.

### After everything

**Four last rules always run for a message that arrives, or that you save or send, whatever the others did** (the
owner, 2026-12-28 and, for the fourth, 2026-12-31; the third is proposed). They are core's own, and the only rules you can't change:

```text
rule no-thread "No thread yet"
  run message message=trigger.message
  if message.thread missing
  joinThread message=trigger.message thread=new

rule no-place "No place yet"
  run message message=trigger.message
  run thread thread=message.thread
  if thread.place missing
  moveThread thread=message.thread place=inbox

rule not-left-in-trash "Not left in Trash"
  run message message=trigger.message
  run thread thread=message.thread
  if thread.place is trash
  moveThread thread=message.thread place=inbox

rule new-mail-is-unseen "New mail is unseen"
  run message message=trigger.message
  if message.incoming is true
  setMessage message=trigger.message seen=false
```

- **They are real rules, and this is exactly what runs.** `message.thread` is there once a rule has joined the
  message to a thread, and `thread.place` once the thread has a place. Both [say how things are
  now](MODULES.md#built-in-modules), whatever an earlier rule was given.
- **Core runs them on their own, after the list,** and before [`thread.moved`](#after-a-thread-moves). So no `stop`
  skips them, and they run even if the rules above broke the handler. They aren't in your list, and the API gives them
  apart from it.
- **"Not left in Trash" is for a message that no rule decided about,** as when "Back again" is off, or when you write
  in a thread that is in `trash`. A rule that chose `trash` for this message still wins, as the first to choose. Mail
  brought out this way sends no notification.
- **Below them is a safety net in core's code.** If the handler itself fails, core stores the message in a new thread,
  in `inbox`, unseen.
- **They run again, with the starting rules, for mail that somebody missed when they [moved its
  thread](ORGANISING.md#moving-a-thread-that-has-just-changed).** Then only a place that they choose counts.

## When something fails

| | What happens |
| --- | --- |
| [A module fails](MODULES.md#when-a-module-fails) or is slow | It gives no values. The rule goes on, and an `if` on one doesn't hold, unless it is `isNot` or `missing` |
| A rule breaks, as with a step that isn't one | **It ends there, and the next rule runs.** What it had asked for still counts, except [a hold or a delete](#before-a-message-goes). Its `stop` doesn't, as it never got there |
| The actions can't be carried out | None of them count. [Core itself](#after-everything) stores the message, in a new thread in `inbox`, with no summary and no notification. An alarm. The same if the handler itself fails |
| The commit has to start again | The rules run again, as they are by then. [What modules gave is kept](MODULES.md#keeping-results) while it is still true |
| Something might have said `summariser=none` | **The text is kept from the summary model.** That is when a rule that says it, or has a step that can't be read, broke, used a module that failed, had no `thread` yet or was below a `stop`. One you [turned off](#turning-a-rule-off) doesn't count. It holds whichever summariser another rule picked. `summariser=text` is dropped too, as [it would let the text through later](#summaries) |
| "Suspect mail" or ["Spam check"](#spam-check) breaks | The mail is in `inbox`, where you see it. Suspect mail still [joins nothing](#joining-a-thread) and sets no tag. Spam is then like any other mail, and could join a thread by a reply header |

Each is logged with the rule's ID and the module, and never the message. `GET /rules` says which rules have a module
that keeps failing.

## Checks when saving

**They are about whether a rule is written correctly, and not about whether it makes sense:** "if the user wants to do something
dumb, they can" (the owner, 2026-12-31). So a rule may act before its first `if`, have steps after a `stop`, do something twice
where only the first counts, compare with empty text, or name a label that isn't there. Those were to be refused before.

The handler relies on none of these to be safe. They catch mistakes. A rule is refused, on or
[off](#turning-a-rule-off), if:

- it doesn't fit [the schema](#the-stored-form)
- its ID is `you` or `core`, as [a label](ORGANISING.md#labels) says one of those, or a rule, put it there, or `true`
  or `false`, or that of a rule [after everything](#after-everything)
- a value is given neither by a `run` or `joinThread` above it, in the same rule, nor by [its trigger](#order-and-stop)
- a module isn't there. One that [is off](MODULES.md#turning-a-plugin-off) is no reason to refuse
- a `run` or an action has an argument it doesn't take, lacks one it needs, or is given the wrong kind
- an ID isn't of the kind that is wanted there, such as a rule's ID in `label`. A moment goes only in `at`,
  or in a module's argument of that kind
- an action's `message` or `thread` is anything but [what it may act on](#order-and-stop), where that can be told
- it gives `setTimer` [more of its own](#timers) than it can have, or under a name that isn't written as one or means something
  else (6.20). That a rule can't move a thread to `day` without setting a timer is **superseded**: that isn't a mistake in how it
  is written
- a list is compared with anything but `contains`, `containsNot`, `exists`, `missing`, `startsWith` or `endsWith`, or
  `atLeast` is given anything but a number
- `startsWith` or `endsWith` is given a value that isn't text, a choice, an address or a list of addresses or texts, or is
  compared with anything but text
- its action or its module [isn't for its trigger](#what-a-rule-can-be-made-of)
- a tag's [`key`](#tags) isn't text written in the rule, starting with `my.`
- its `text` isn't a literal, or has `{` or `}` in it, which are kept for [filling in values
  later](MODULES.md#later-patterns-of-your-own)
- `addMessage` names a type that [sends, that others can see](#adding-a-message), or that core doesn't know.

**So far** (6.14), these are checked, but for what isn't there to be used yet. `internal/kernel/ownrules/checks.go` has them,
with a table in `parts.go` of what each action takes and gives. A step that adds one adds it there, and a test fails until it does. What each
module takes and gives is in [its manifest](MODULES.md#the-registry). That it is in that table too is **superseded** (5.8).
Until later steps:

- `when` can only be `message.arrives`, `time.comes` (6.25) or `thread.moved` (6.26), and [`as`](#values) isn't known.
- `setMessage` with nothing to set is `missing`, at the step's `args` (5.8).
- `message.senderKind` is the first `choice` (5.8). One that is written has to be one of those that there are, or it is
  `notThere`. It is compared only as a whole: with `is` and `isNot`, or `exists` and `missing`, though `startsWith` and
  `endsWith` are to take a choice too.
- an `about` can only be a reference to one that a module gave. Comparing one with anything is `wrongKind` (5.8).
- the ID of a thread only has to be written as one is, wherever a thread can go: in `joinThread`, which also takes `new`, in
  the other actions, in `run thread` and in an `if` (6.18). It isn't checked that the thread is there.
- `moveThread` takes any place, by its ID or by reference (6.20). That it takes any but `day` is **superseded**.
- `label` takes `flagged` or the ID of a label of your own. It isn't checked that it is there: if not, the rule has the `problem`
  [`labelDeleted`](#turning-a-rule-off).
- every value in an `if` has to be of the kind that it is compared with, such as a number with a number.
- a rule has at most 10,000 bytes as JSON, as each message that comes in reads them all.
- the checks for tags, adding and finishing messages, summaries, notifying, deleting and holding come with those.

**A change that has no steps isn't checked again, but for its name and size,** unless it turns the rule on.

**Limits:** 200 rules for an account, in all its lists; 20 steps in a rule; 20 values in an `if`; for one message,
with the `thread.moved` list that follows, 10 different modules in each list that runs, 2 [threads looked
at](MODULES.md#looking-at-a-thread) besides its own and the one that `findThread` found, and in all, 4 tags asked about or set, 2 messages added and 2
finished. Tags that were only asked about before sending don't count. All but the modules keep [the
commit](DATA-MODEL.md#commits) within its limit.

**Past a limit for one message, the first ones count and the rest are skipped,** and logged. A module that would be
the eleventh, would ask about a fifth tag or would look at a third thread, counts as
[failed](MODULES.md#when-a-module-fails). A message that isn't finished stays open.

## Making one

A client can make a rule from nothing, or from the details that a message really has: [`GET
/v1/rule-parts`](#what-a-rule-can-be-made-of) lists the values there are, and the message gives its own.

**The preview comes with a UI editor for rules,** and after the calls that change them (the owner, 2026-12-31).

`POST /rules:preview` takes a rule that isn't saved, or a change to one that is: an edit, a new place in its list,
turning it on or off, or deleting it (the change is proposed). It returns:

- **the threads it matches**, with what each action would have done, and any that an earlier rule would have decided
- **near misses:** messages for which exactly one condition fails, and which. They show whether a rule is too narrow
- **for `joinThread`,** how the messages would be grouped, which couldn't join, and why
- **for `setTimer`,** when each would come, and which had none that could be used
- **for a change,** the messages that would have ended differently, and how (proposed)
- **for a rule that moves,** what the account's [`thread.moved`](#after-a-thread-moves) rules would then do, such as
  when that mail would be deleted
- **for `time.comes` and `thread.moved`,** how many threads it would match as they are now, and what it would do
  (proposed)
- **for mail already here,** how many threads would be summarised, and
- **how many messages would need a plugin run,** and what that would cost. A preview calls no plugin. It uses what is
  kept, and says which messages it can't answer for.

**It answers from what is true now.** Contacts and tags may have changed since a message came, so it can differ from
what happened then.

It reads one address's messages if the rule has a `message.from` that `is` something, and otherwise the newest.
It examines at most 2,000, and says how far back it got.

**Saving a rule affects new mail.** For mail already here, `POST /rules/{id}:apply` names each action on its own, done
as a job that can be undone, since what it changed keeps the job's ID and what was there before:

- **Labels, tags, summaries, read state and kind of sender** change for every message that matches.
- **[A message is added](#adding-a-message)** once to each thread.
- **Threads move** with more care. Only those still in `inbox` in which **every** incoming message matches. Each is
  checked again in the commit that moves it. Undoing puts back only the threads still where the job left them.
- **A rule for `thread.moved`** runs for every thread, as if each had just moved to where it is, moves aside (proposed).
  A timer that this same rule set counts as missing, so a new number of days reaches it. The days count from now.
- **A rule for `time.comes` can't be applied** (proposed), as it needs a timer. Apply the rule that sets one.

## The starting rules

**A new account's rules are a copy of one data file, and that is all "starting" means** (the owner, 2026-12-29). From
then on each is a rule like any other, to edit, move, turn off or delete. Names and descriptions are copied in the
account's language (proposed), and are yours from then on. Core's code knows none of them by name.

**When a message arrives,** in this order. The call that adds a rule says where it goes. To be short, these tables
leave out `message=trigger.message`, which every `run` or action that takes a message has. They too are [only for
reading](#how-rules-are-shown-here):

| Rule | Steps |
| --- | --- |
| Suspect mail | `run` message; `if` `message.suspect` is true; `joinThread thread=new`; `moveThread thread=joinThread.thread place=spam`; `stop` |
| GitHub (5.8) | `run` message; `if` `message.from` is `"notifications@github.com"`; `setMessage senderKind=notification`; `run` [github](MODULES.md#github); `setMessage about=github.about` |
| Blocked senders (6.21) | `run` message; `run` contacts, `address=message.claimedFrom`; `if` `contacts.labels` contains Blocked; `joinThread thread=new`; `moveThread thread=joinThread.thread place=spam`; `stop` |
| [Spam check](#spam-check), later | `run` message; `if` `message.type` is email; `run` contacts, `address=message.from`; `if` `contacts.id` missing; `run` spam; `if` `spam.score` atLeast 90; `joinThread thread=new`; `moveThread thread=joinThread.thread place=spam`; `stop` |
| Replies to you | `run` findThread; `if` `findThread.youWrote` is true; `joinThread thread=findThread.thread` |
| More spam | `run` message; `run` findThread; `run` thread, `thread=findThread.inSpam`; `if` `thread.onlyFrom` is `message.from`; `joinThread thread=findThread.inSpam` |
| Join | `run` findThread; `if` `findThread.thread` exists; `joinThread thread=findThread.thread` |
| Answers | `run` message; `run` thread, `thread=message.thread`; `if` `thread.place` is `["listen", "desk", "think", "day"]`; `if` `message.automatic` isNot true; `moveThread thread=message.thread place=now` |
| Back again | `run` message; `run` thread, `thread=message.thread`; `if` `thread.place` is `["archive", "trash"]`; `moveThread thread=message.thread place=inbox` |
| Summarise | `run` message; `run` thread, `thread=message.thread`; `if` `message.canSummarise` is true; `if` `thread.place` isNot spam; `summariseThread thread=message.thread summariser=standard` |
| Notify | `run` message; `run` thread, `thread=message.thread`; `if` `thread.place` isNot `["archive", "listen", "desk", "think", "day", "spam", "trash"]`; `notify phone=true` |

**The other lists:**

| When | Rule | Steps |
| --- | --- | --- |
| `message.preSend` | Forgotten attachment | [Above](#before-a-message-goes), with words to look for in the account's language |
| | Blocked people | [Above](#before-a-message-goes) |
| `message.saved` | Where you wrote it | [Above](#after-you-save-or-send) |
| | Out of Spam (proposed) | `run` message; `run` thread, `thread=message.thread`; `if` `message.type` is email; `if` `thread.place` is spam; `moveThread thread=message.thread place=inbox` |
| | New thread of yours | `run` message; `if` `message.thread` missing; `joinThread thread=new`; `moveThread thread=joinThread.thread place=now` |
| | Summarise what you write, with goal 7 | As "Summarise" |
| `time.comes` | Emptying | `run` thread, `thread=trigger.thread`; `if` `thread.place` is `["trash", "spam"]`; `run` timer, `thread=trigger.thread`; `if` `timer.next` missing; [`deleteForGood thread=trigger.thread`](#deleting-for-good); `stop` |
| | Its time | `run` timer, `thread=trigger.thread`; `if` `timer.next` exists; `moveThread thread=trigger.thread place=timer.next` |
| | Notify when it's back | `run` thread, `thread=trigger.thread`; `if` `thread.place` is now; `notify thread=trigger.thread phone=true` |
| `thread.moved` | Archived is seen (6.26) | [Above](#after-a-thread-moves) |
| | Keep for 30 days | [Above](#after-a-thread-moves) |

- **`isNot` also holds when there is no place yet,** or no thread. "Notify" names the places that are quiet, so it
  tells you about that one too, as it is about to go to `inbox`. A client's choices [for each
  device](CLIENT-NEEDS.md#phone-notifications) come after it.

**Without one of them, what it does isn't done,** and [core doesn't stop you](#what-core-doesnt-stop). Not so plain:

- **"Back again" or "Answers":** new mail in a thread that is in `archive` or a waiting place stays there, and notifies
  nobody.
- **"Join":** each message that no other rule joins gets [a thread of its own](#after-everything), in `inbox`. It is
  in none until the list is over, so a rule that acts on `message.thread` does nothing for it. It isn't summarised,
  but still notifies.
- **"More spam":** more mail in a thread that you put in `spam` starts one of its own, in `inbox`.
- **"Suspect mail":** forged mail is in `inbox`, and is summarised like the rest. It still [joins
  nothing](#joining-a-thread).
- **"GitHub":** its mail is whatever [the type](EMAIL.md#who-an-email-is-from) said, and about nothing.
- **"Spam check":** spam may join a real thread by a reply header.
- **"Emptying" or "Keep for 30 days":** nothing in `trash` or `spam` is deleted.
- **"Where you wrote it":** each reply and note you write starts a thread of its own.
- **"Its time":** a thread in `day`, or any with a timer, stays where it is, and the timer goes. An account from before 6.25 that
  has its own copy of the rules doesn't have this rule until somebody [adds it](#when-starting-rules-change). One that has it from before 6.20 has a copy
  that reads `thread.next`, which isn't there any more. So nothing comes back until that copy is changed for the new one.
- **"Blocked senders":** mail from somebody you blocked arrives like any other. As for "Its time", an account from before 6.21 that
  has its own copy of the rules has to [add it](#when-starting-rules-change), and that brings the label "Blocked" too.
- **"Archived is seen":** a thread that you archive stays unseen, if it was. As for "Its time", an account from before 6.26 has
  to add it.
- **"Out of Spam":** when you answer something in `spam`, the thread stays there, and is deleted with your answer in it.

**The order matters too,** and core refuses none of these: a rule that joins above "Blocked senders"
or "Spam check", as spam can then take a real thread to `spam` with it; a `stop` above "Back again", as an answer can
then stay unannounced in `archive` or a waiting place; a rule that moves, below "Notify", or below "Keep for 30 days";
a rule that acts on `message.thread`, above "Join"; a `stop` above a rule that says `summariser=none`, as nothing it
stops is summarised; and one above "Where you wrote it", unless its rule chooses a thread.

### Labels that come with the starting rules

A starting rule can name a label, as "Blocked senders" does. Those labels are in a data file of their own,
`internal/kernel/ownlabels/starting.json`, each with a name and an ID that is the same in every account (6.21).

- **An account gets one in the same commit as the first rule that needs it:** with its copy of the starting rules, or when
  somebody saves a rule with a `from` that names the label. So an account from before the label was there takes the rule with one
  call.
- **From then on it is like any label of your own.** It can be renamed, deleted and restored, and put on threads and contacts. Core
  never brings one back that the account has had, so if it is deleted, the rule [stops](#turning-a-rule-off) until it is restored.
- **If another label has the name, the new one gets a number,** as in "Blocked 2".
- **If the account has as many labels as it can, a rule that needs one is refused** with `overQuota`. But a copy is made without the
  label, and its rule doesn't run, so that mail always arrives. To ask for the label again, send the rule's `from`.
- **Until there is a copy, `GET /rules` gives such a rule no `problem`,** as its label would come with it. `GET /labels` doesn't have
  the label before then.

### When starting rules change

**A release may change a starting rule or add one. Nothing in an account changes by itself** (the owner, 2026-12-29). **Core
lists the starting rules as they are now, with a version for all of them and one for each, and a client decides what to do about
it** (the owner, 2026-12-31). Built in 6.23. The API calls them the default rules.

- **`GET /v1/default-rules` gives them all,** in the order that a new account has them. They are the same for everyone, so any
  login may ask.
- **The `version` of them all is a hash,** so it changes with anything about them. Startup gives it too, so a client knows when to
  look again.
- **Each has a `rev`, which goes up only when its steps change,** and not for another name or description. A test fails if the
  steps change and it doesn't.
- **A client compares them with the account's own rules,** by the `id` and `rev` in `from`. One that no rule is `from` is new, or
  was deleted. One with a higher `rev` has changed.
- **It answers with the calls that [add and change rules](#adding-changing-and-deleting-a-rule),** which take a `from` with the
  `id` and `rev`:

| To | Send |
| --- | --- |
| Take a new version | A change with its steps and `from`. It keeps its place, and stays off if it was |
| Keep your steps | A change with only `from`. If they aren't those of the new version, it is `edited` from then on |
| Add one, or put one back that you deleted | A new rule with its steps, `from` and a `position`. Its own ID can be another, if a rule of yours has that one |

- **Core refuses a `rev` that isn't the one there is now,** with `notCurrent`, as somebody may be looking at an old list. It checks
  nothing else about `from`, but that there is such a starting rule.
- **`edited` is worked out from the steps,** so it goes away if they are put back. Core keeps no old versions, so if a rule
  that is `from` one of those gets other steps, it is `edited`.
- **Core doesn't remember which new ones you didn't want.** A client can, in [its own
  settings](PROTOCOL.md#settings-for-each-app), but another app then offers them again.
- **If a release drops a starting rule, your copy stays.**

**This supersedes what was proposed here before** (the owner, 2026-12-31): the call `rules:starting`, the answers `take` and
`leave` for each rule, the IDs that an account had been given or had answered, a line on what each version changed, the old
version beside the new one, and `security: true`.

### Doubtful mail

SES scans each email for spam and viruses, and sometimes can't tell, or can't scan it. `ses-mail` lets that mail
through.

- **A rule decides what becomes of it, not the email code** (the owner, 2026-12-30), which only [says what SES
  found](EMAIL.md#what-email-supplies), in `email.scan`.
- **No starting rule is about it** (the owner, 2027-01-01). SES was unsure of none of 9,337 real emails in three months. So such
  mail arrives like any other. That a new account has a rule "Doubtful mail", turned off, is **superseded**.
- **Anybody can write such a rule** (6.13): `run` email; `if` `email.scan` is `["unsure", "unchecked"]`; `joinThread thread=new`;
  `moveThread thread=joinThread.thread place=spam`; `stop`. It belongs above every rule that joins. A test has it.

### Spam check

- **It skips your [contacts](ORGANISING.md#contacts)** (the owner, 2026-12-28), so your sister's mail can't be lost to
  a bad score. That everybody you have written to is one is **superseded** (the owner, 2027-01-02), as contacts are only [those
  that you added](ORGANISING.md#contacts). Whether the check skips the others, and how it knows them, is still to be decided. `message.from` is there only for a verified sender, so mail
  forged in your sister's name has no `contacts.id`, and is scored.
- **If the contacts can't be read, everybody is scored.** But that is core's own read of its table, so the commit would
  most likely fail too, and all of it starts again.
- **"Suspect mail" comes first and asks nothing about who you know.** So a forgery it catches still goes to spam.
- **If her account is stolen,** the spam really is from her address, and gets through to where you see it.
- **It is above every rule that joins,** because spam that joined a real thread would either hide it or be hidden in
  it. So a slow module misses its chance.
- **How strict it is, is the 90 in its step.** Other rules can use `spam.score` as well, at a lower level, say to label.
  The module doesn't run again.
- **A score that comes late will be a trigger of its own,** with its own list and one starting rule. Core lets a rule
  there move the thread to `spam` only if the message started it, nothing else has joined, and you haven't read it,
  moved it or added anything. Otherwise the thread stays, and the message has its score.

## Later: sending

**No rule of yours can send anything now. The design leaves room for it** (the owner, 2026-12-28), such as an
automatic reply. It would need no new action: `addMessage` with a type that sends, such as `type=email`, which then
goes through the usual [draft](CLIENT-NEEDS.md#drafts) and [send](CLIENT-NEEDS.md#cancelling-a-send), with the same
delay in which to undo. Until then such a type is refused, by [its own manifest](TYPE-CONTRACT.md#1-registration).

A mistake would reach strangers in your name, so it needs all of this first:

- **Who it goes to is an address reference that core gave,** and never text from a message or a module.
- **Only to a verified sender,** and never in answer to `automatic`, bulk or suspect mail.
- **At most one to an address in a set time,** a week say. Two systems that answer each other would otherwise never
  stop.
- **Marked as automatic,** in the way each type has, so that others don't answer it.
- **Never on a replay, after a restore or for old mail.**
- **It goes through [the rules before sending](#before-a-message-goes) too,** and stays a draft if one holds it.
- **A first, safer form that only leaves a draft,** with a next step to look at it. You send it.

## Considered, and left out

| | Why not |
| --- | --- |
| **Counting,** such as "the third failure this week" | A rule would need a memory of other mail. Two deliveries at once, a restore or a run over old mail would each count differently. Which parcels of an order have come [can be known from tags](MODULES.md#questions) |
| **Quiet hours** | They are about a device, not a message. They belong with [its notification settings](CLIENT-NEEDS.md#phone-notifications) |
| **Nested rules, "or" between conditions, and "else"** | A list in an `if` covers several values, and two rules cover the rest. The spike's rules needed none |
| **"Doesn't start with" and "doesn't end with"** | Nothing has needed them. A rule above with a `stop` does the same |
| **A special "no thread" thread** | [After everything](#after-everything) does it more simply |
| **"When to ask 'Still want this?'"** as a rule | It would need a timer and a commit for each thread. A client can work it out from the place's `at` and `keptAt`, and how long to wait is [its own setting](PROTOCOL.md#settings-for-each-app) |

## Still open

From [the spike](../../../spikes/rules/README.md), which has more on each:

- **Anyone with the label a rule goes by is trusted with the others' parcels.** A shop that quotes another's
  tracking number can draw the courier's later mail to its own thread. The mail stays unseen and in every search.
- **A new order that arrives as a reply** to an earlier email starts a thread of its own, away from that email.
- **A rule that doesn't check the sender can be fooled,** as "Newsletters" can, into archiving forged mail.
- **Not tried at all:** real parsers, how long a call takes, how often real mail makes rules run again, and what a
  plugin costs. Nor were labels taken off by hand, days that come, moves that cross a message, previews or old mail.
