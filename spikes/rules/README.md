# Rules spike: runbook

**The question:** does the newer design for mail rules hold together when a realistic set of rules is really run? In it
the rule handler is very simple, and everything hard is in the modules that `run` calls.

**The answer:** yes, with the changes [below](#what-broke-and-what-changed). The handler is 56 lines of code and knows
nothing about mail. What is hard moved to core's carrying out of the actions, not only to the modules.

This is evidence for a design, not a product. It is all in memory, with invented mail, and uses no network and no AWS.
It tests a newer proposal than [ORGANISING.md](../../docs/design/architecture/ORGANISING.md#rules) and
[RULES-EXAMPLE.md](../../docs/design/architecture/RULES-EXAMPLE.md), which don't have it yet.

    make test lint   # offline
    make demo        # every rule's description, then every walk-through as a table
    make json        # writes rules/*.json again, after a change to rules/*.txt
    make size        # lines of code in each file

| | |
| --- | --- |
| [rules/](rules/) | The rules, as text and as the JSON that would be stored. A test checks that they match |
| [handler.py](rulespike/handler.py) | The rule handler |
| [exchange.py](rulespike/exchange.py) | How core talks to a module, and what it refuses |
| [modules.py](rulespike/modules.py) | The modules, built in and plugins |
| [core.py](rulespike/core.py) | Answers questions, notices changes, and carries out the actions |
| [check.py](rulespike/check.py) | What is refused when a rule is saved |
| [notation.py](rulespike/notation.py) | Text to JSON, and back |
| [walks.py](rulespike/walks.py) | The walk-throughs, for the demo and the tests |

## The notation

A rule has an ID, a name, an optional description and a list of steps. One line is one step.

```text
rule power-bill "Power bill"
  | Any bill from somebody in your contacts. It comes back 3 days before it is due.
  run message
  run contacts email=message.from
  if contacts.count atLeast 1
  run bill
  if bill.isBill is true
  addMessage type:next-step text="Pay the power bill"
  run dates as pay from=bill.due daysBefore=3 within=60
  moveTo place:day day=pay.day
  stop
```

| Looks like | Is | In the JSON |
| --- | --- | --- |
| `bill.due`, with a dot | A reference to a value that a `run` above gave | `{"ref": "bill.due"}` |
| `place:day`, with a colon | A constant the user picked, by kind and ID | `{"place": "day"}` |
| `"text"`, `3`, `true` | Itself | The same |
| `"a", "b"` in an `if` | Any of these | `["a", "b"]`. It is always a list, even of one |
| `moveTo place:day` | The argument with no name | `{"do": "moveTo", "with": {"value": …}}` |
| `tagThread my.parcel=order.tracking` | A tag with a key of the user's own | `"with": {"my.parcel": …}` |
| Lines that start with a bar | The description | `"description"`, beside `"name"` |

**The description** is plain text of up to 500 characters, and the handler never reads it. Those of built-in rules are
core's words, so they would be translated. The user's are not.

## What core and a module say to each other

A module has no access to core. Core calls it with the message, its arguments and the answers so far, and it replies with
questions or a result. This is `order`, reading the shop's second email about an order. Its manifest says it may ask for
`thread by order.number` and `thread by order.tracking`. Some of the message is left out here.

```text
core    {"message": {"from": "orders@shop.example", "domain": "shop.example",
                     "subject": "Order 1001 is on its way", "text": "Tracking TRK-A1."},
         "args": {}, "answers": []}
order   {"questions": [{"find": "thread", "by": "order.number", "is": "shop.example/1001"},
                       {"find": "thread", "by": "order.tracking", "is": "TRK-A1"}]}
core    the same again, with "answers": [
           {…, "answer": {"thread": {"thread": "th_2"}, "isNew": false}},
           {…, "answer": {"thread": {"thread": "new:order.tracking=TRK-A1"}, "isNew": true}}]
order   {"result": {"number": "shop.example/1001", "tracking": "TRK-A1", "status": "dispatched",
                    "thread": {"thread": "th_2"}}}
```

- **`order` could only hand back one of those two threads.** Any other refuses the whole result.
- **At commit core asks again.** If any answer has changed, all the rules run again. A module whose own answers are the
  same isn't run again. In the walk-through with two emails at once, only `order` and `thread` ran twice.
- **Built-in modules work the same way.** `thread` asks "what is decided so far?", so the handler has no special case.

**A new thread is an answer, not an empty value.** The owner wanted "null means a new thread", and joining the reference
does just that. It earns its place, but only just: when `order` crashes, the next rule can put a reply in its
conversation. If a crash looked like "new", it would split the conversation. The cost is one field, `isNew`.

## What held

- **Four verbs were enough.** Nothing needed an "else", a loop or a new verb.
- **`run` as the only source of values.** Two rules never shared a name, and a check when saving finds every mistake.
- **`message.from` only for a verified sender.** It removed every special case about forgery from the handler.
- **References only from what a module was given.** Every hostile module was stopped.
- **Core's guarantees,** with the rules, their steps and their groups shuffled, 40 times.
- **Groups in the contacts.** [A new shop](rulespike/walks.py) needs no change to any rule. The handler needed one more
  check, that a list `contains` a value.
- **`dates` as a module of its own.** Bills repeat no date sums.

## What broke, and what changed

Each has a test, most in [test_breaks.py](tests/test_breaks.py).

| Broke | Now |
| --- | --- |
| **`wholeThread` needed one sender,** so a delivered order was never archived | Every incoming message was put there by one of the user's rules, the user hasn't moved the thread or written in it, and no next step is open |
| That check would last for ever, so one move by hand would stop "Backup fine" for good | It counts only since the thread was last in the archive. It is one yes or no on the thread |
| **A rule that ends early lets a wider one below hide the mail,** as when `bill` crashes and "Newsletters" archives the bill | A rule above it, "Known senders", that only stops. A check inside each wide rule works too, but each would need it |
| **A bad date ended the bill's rule** before its `stop` | A `run` never ends a rule. The `moveTo` has no day, so it is skipped |
| **`isNot` holds when a module failed.** With the sketch's `contacts.count isNot 0`, a stranger was trusted | `atLeast 1`. In "Known senders", `isNot 0` is right, as holding is the safe way round |
| Two shops both had an order 1001 | The `order` plugin puts who issued it in the value: `shop.example/1001`. It belongs there, as only the plugin knows a number isn't unique. Tracking numbers stay as they are, so the courier still matches |
| **The courier wrote first,** so its thread kept the tracking tag, and delivery never reached the order | A tag moves when one of the user's rules put the message in its thread. A reply that only quotes an order still doesn't move it |
| "How did we do?" added "Watch for order" again after delivery | "Order placed" is a rule of its own, for the first email only |
| Spam filed by the user still held the order's tag | A tag that leads to a thread in spam leads nowhere |
| A forged email could tag its thread, and catch the real mail later | Core drops tags for a sender who isn't verified, as it does joins |
| A rule that says `summary "none"` after a module that crashed let the text reach the AI | Core keeps the text back if a module failed that such a rule uses |

### Where the handler knows more than intended

Three things, all general:

1. **Where a value came from.** It passes on `order.number` with the value, or `tagThread` couldn't know the key. It is
   the module's real name, whatever `as` says.
2. **What was collected so far** goes with each call, so that `thread` can be answered. The handler doesn't look inside.
3. **Which group a rule is in.** Core needs it, as the user's rules may do less.

## Still a danger, or not solved

- **A security alert is protected only in part.** If just a reply header put it in the thread, the thread stays. That is
  better than the older check. But if it quotes the order number, "Orders" joins it, and delivery archives it, unread.
- **Anyone in a group is trusted with the others' parcels.** A shop that quotes another's tracking number can finish that
  order, or draw the courier's later mail to its own thread. An order number can't be used this way. The mail is never
  lost, stays unread and is in every search. "You chose who is in the group" seems enough.
- **An order in two parcels** shares one thread, but the first delivery finishes it. The second parcel's mail still brings
  the thread back. Counting parcels would need a rule to remember other mail.
- **A whole domain in the Orders group** catches the shop's marketing too. It is labelled Shopping and left in `inbox`. So
  it shows too much, not too little.
- **One shop that writes from two domains** has two sets of order numbers. The contact's ID, passed as an argument, could
  say who issued it instead. Not tried.
- **A new order that arrives as a reply** to an earlier email starts a thread of its own, away from that email.
- **A pass before its failure** leaves "Fix the build" open for the user.
- **"Newsletters" doesn't check who sent it,** so forged mail that claims to be from a list is archived.

**A contact's `@shop.example` doesn't cover `mail.shop.example`.** Some hosts give subdomains to their customers, so each
is added on its own. An exact address beats its domain.

## One plugin for orders, or two?

`order` can read the couriers' mail too, or a separate `courier` plugin can. Both versions pass the same walk-throughs.

| | One plugin, [yours.txt](rules/yours.txt) | Two, [orders-two-plugins.txt](rules/orders-two-plugins.txt) |
| --- | --- | --- |
| Rules, steps | 3, 23 | 4, 32 |
| Groups | 1 | 2 |
| Needs a key of the user's own | No | Yes, `my.parcel`, and `taggedThread` to look it up |

**One plugin is simpler,** and is the version to ship. **Both kinds of key still earn their place.** A module's own key
does nearly everything. The user's own is the only way to connect two plugins that don't know of each other. It costs a
small module and one form of `tagThread`, so it can wait until there are two such plugins.

A tag is a key and a value, and a thread can hold several values for one key. A rule can't write under a module's name:
the key comes from the reference, or starts with `my.`.

## Not proven here

- **Real parsers.** These look for a few words. A real one will misread things.
- **Speed.** A module that times out is only one that raises an error. Each round of questions is another call.
- **The commit.** Whether the tags, answers and next steps fit in 100 items, and how often real mail runs rules again.
- **Cost,** above all of a plugin that runs again.
- **Not built:** labels taken off by hand, threads coming back on their day, moves that cross a message, previews, and
  rules over old mail. A preview may now differ from what happened, as `contacts` can change.

## Size

Lines of code, without blank lines, comments and docstrings:

| Handler | Modules | Exchange | Core | Check on saving | Notation |
| --- | --- | --- | --- | --- | --- |
| **56** | 131 | 58 | 250 | 60 | 118 |

**Core is the big part,** not the modules. Over a third of it decides what the actions come to, with every guarantee in it.
