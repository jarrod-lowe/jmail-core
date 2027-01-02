# The client protocol

JSON over HTTPS at `/v1`, served only by core's `api` Lambda. The contract is an OpenAPI 3.1
document, [api/openapi.yaml](../../../api/openapi.yaml), which gains each call as it is built, and will be tested by a
separately written TypeScript client. Internal callers use `/sys/v1`, described in
[TYPE-CONTRACT.md](TYPE-CONTRACT.md).

## Calls

All under `/v1/accounts/{acct}` except the first five.

| Call | Does |
| --- | --- |
| `GET /v1/clients/{name}` | [How that client connects](#how-a-client-connects). **It needs no login,** and only `GET /openapi.json`, the API's own document, is like it |
| `GET /v1/startup` | User, accounts and [their addresses](CLIENT-NEEDS.md#your-own-addresses), [totals for each place](CLIENT-NEEDS.md#totals-for-each-place), [this app's settings](#settings-for-each-app), message types, features, limits, [labels](ORGANISING.md#labels) with what each says about itself, first inbox page, this month's list for the inbox, live-update channel, protocol range |
| `GET /v1/words?lang=` | Every phrase from core and the types, [in one language](#languages) |
| `POST /v1/invites:accept` | First login only: takes the invite code |
| `PATCH`, `DELETE /v1/app-settings` | Changes some of [this app's settings](#settings-for-each-app), or clears them all |
| `GET /threads?list=&before=&at=&fields=` | A page of any [label](ORGANISING.md#labels), places included, newest first. `at` is a date or a position |
| `GET /threads/{id}?before=&fields=&content=` | The thread and its messages, newest first, 50 at a time. `content=auto` includes the bodies of the latest message and the newest unseen ones, up to 5 in all. On an older page that is only unseen ones |
| `GET /messages/{id}/content/{version}` | One body. A version never changes, so a client fetches it once. Only the one that the message has now is there |
| `POST /threads:modify` | Labels to put on and take off, [`timer`](RULES.md#timers), with `at` and `values`, or `clearTimer`, `seen`, "still wanted", ["later"](CLIENT-NEEDS.md#left-for-later) on up to 100 threads. **Putting on a place is a move,** and says [what the client knew of](ORGANISING.md#moving-a-thread-that-has-just-changed), in `arrived`. **[It cancels the thread's timer](RULES.md#moving-a-thread-cancels-its-timer), unless the same call sets one.** So an undo sends back both the place and the timer. Moving to `day` needs one in the same call. A result for each |
| `POST /messages:modify` | [Read state](DATA-MODEL.md#read-state) of single messages of one thread, up to 100. **So far** (5.6) that is all it does. Later also [`done`](ORGANISING.md#messages-to-be-done) on one of a type with `untilDone`. Core records who and when, and a message comes back with `done` as `by`, which is `you` or a rule's ID, and `at` |
| `POST /threads:delete` | [Delete for good](DATA-MODEL.md#deleting-for-good) |
| `POST /search` | See [below](#search) |
| `POST /sync` | Takes labels, places included, a start month and the fingerprints held. Returns the list of each month that differs or is new. [How](DATA-MODEL.md#sync) |
| `POST /threads:get` | Up to 100 threads by ID, with the fields asked for. Used after a nudge or a sync |
| `POST /files:link` | Download links for up to 50 files, or [small copies](CLIENT-NEEDS.md#small-pictures) of pictures |
| `POST /uploads` | A checked upload link |
| `GET`, `POST /labels`, `PATCH`, `DELETE /labels/{id}` | [Your own labels](ORGANISING.md#labels). `GET` also gives how many threads each is on, and how many of those are unseen |
| `POST /labels:restore` | [Undoes deleting a label](CLIENT-NEEDS.md#undoing-a-deleted-label). Its `id` is in the body, as AWS can't have `{id}:restore` in a path |
| `GET`, `POST`, `PATCH`, `DELETE /rules` | [Rules](RULES.md#the-stored-form), with their steps and descriptions, in one list for [each trigger](RULES.md#order-and-stop). Each gives [`enabled`](RULES.md#turning-a-rule-off), a `problem` if something it needs has gone, and how many threads it put in `trash` or `spam` that are still there. With them, but not in a list, come [those that run after everything](RULES.md#after-everything). `POST /rules/{id}:apply` runs [the actions you name](RULES.md#making-one) over mail already here. **So far** (6.14), `GET`, `POST`, `PATCH /rules/{id}` and `DELETE /rules/{id}` [are built](RULES.md#adding-changing-and-deleting-a-rule), without the number of threads, and `:apply` isn't |
| `GET /v1/default-rules` | [The starting rules](RULES.md#when-starting-rules-change) as they are now, with a version for all of them and a `rev` for each. The same for everyone, also with no account. Startup gives the version, as `"defaultRules": { "version": "…" }`. It supersedes `rules:starting`, which was never built |
| `GET /v1/rule-parts?lang=` | [What a rule can be made of](RULES.md#what-a-rule-can-be-made-of): events, modules, actions, comparisons and kinds of value, with names in one language, and a version (6.27). The same for everyone, also with no account. Startup gives the version, as `"ruleParts": { "version": "…" }`. It **supersedes** `GET /modules`, which was never built |
| `POST /rules:preview` | [What a new or changed rule would do](RULES.md#making-one): what it matches, its near misses, how many threads would be deleted or summarised, and later how many plugin runs it needs |
| `GET`, `POST /contacts`, `PATCH`, `DELETE /contacts/{id}` | [Your contacts](ORGANISING.md#contacts) (6.21): all of them in one reply, and adding, changing or deleting one. `PATCH` changes what is given: `name`, which an empty text removes, and `addresses` and `labels`, each a whole new list. `DELETE` gives the contact as it was |
| `POST /contacts:find` | The contact that an `address` belongs to, by [the closest match](ORGANISING.md#a-contacts-addresses), or no `contact` if there is none. It changes nothing. The address is in the body, as URLs end up in logs |
| Calls for everybody who mailed you | Later (6.9 and 12.2), with a name that is still to be chosen. Here they were `GET /people` and `GET /people/{id}`, with `starting=` to [find them as you type](CLIENT-NEEDS.md#finding-people-as-you-type). That `POST` and `PATCH /people` are for contacts is **superseded** |
| `PATCH /settings` | The account's own settings: its language, time zone, and [when a day starts](ORGANISING.md#when-a-day-starts) |
| `GET`, `PUT /types/{type}/settings` | A type's settings |
| `GET`, `POST /drafts`, `PATCH`, `DELETE /drafts/{id}` | 0.3: common fields, with [`wantedThread`](CLIENT-NEEDS.md#which-thread-a-message-of-yours-goes-in), the thread it asks for, and `answers`, the message it answers. Also `typeOptions` that core doesn't read. [How drafts work](CLIENT-NEEDS.md#drafts) |
| `POST /messages` | Saves a message of a type that [only saves](TYPE-CONTRACT.md#types-that-only-save), such as a note or a [next step](ORGANISING.md#messages-to-be-done). It may ask for a thread, [`wantedThread`](CLIENT-NEEDS.md#which-thread-a-message-of-yours-goes-in), and the answer has its ID, the `version` of its content, and its thread as it is now. `fields` has what was written in the [form](TYPE-CONTRACT.md#a-form-to-create-one): `subject` if the form has it, and `text`, with its `format`. Built (11.1) |
| `PATCH /messages/{id}` | [Changes what a message of such a type says](CLIENT-NEEDS.md#changing-and-deleting-a-note), with `fields` as for a new one, and the `version` that the change started from. The answer is the same as for a new one. Built (11.2). `POST /messages:delete` and `POST /messages:restore` are **superseded** (the owner, 2027-01-02): a single message can't be removed |
| `POST /messages/{id}/actions/{name}` | 0.3: send, [cancel a send](CLIENT-NEEDS.md#cancelling-a-send), [unsubscribe](CLIENT-NEEDS.md#unsubscribing). Send carries the draft's `rev`, and `sendAnyway` if the client asks for that. If a rule holds the message, the answer is `conflict` with [`held`](CLIENT-NEEDS.md#when-a-message-is-held) |
| `PUT`, `DELETE /devices/{id}` | **Superseded**, as [no push service is used](CLIENT-NEEDS.md#phone-notifications) (2026-12-31) |
| `POST /exports`, `GET /exports/{id}` | Start an export, and get its link when ready. Both need a [recent login](SECURITY.md#recent-login) |
| `POST /account:close` | Close the account. Needs a [recent login](SECURITY.md#recent-login) |

- **Fields:** `fields` picks what comes back. Asking for an unknown field is an error.
- **Repeats:** any `POST` that changes something takes an `Idempotency-Key`, remembered 24 hours. For `threads:modify`, the
  first with one (5.1), the owner decided on 2026-12-31:
  - A request with no key is a 400. The key can be up to 255 letters, digits and signs.
  - A key is for one account, and for all of its calls. With another request it is a 409 that names the header.
  - **A repeat changes nothing, and gets the threads as they are now,** not the first reply again. So it can't undo what
    came between, and core keeps no copy of subjects and names.
  - After an error in the 500s, or no answer, the change may have been made. The client sends it again with the same key.
    For many threads **some may be changed and others not** (5.5), also after a 409 with no `fields`. The same request then
    does the rest, changes nothing twice, and gives a result for every thread.
  - **`POST /labels` is the same** (5.5). A repeat gets the label that the first made, as it is now, with `deleted` if it was
    deleted since. A request that was refused isn't remembered.
  - **So is `POST /contacts`** (6.21), but a contact is deleted for good. So a repeat after that gets a 404, as for a rule.
  - **`labels:restore` takes no key,** as it does nothing to a label that isn't deleted. `PATCH` and `DELETE` take none either.
    So a repeat that comes late, after another change, can undo that.
- **Undo** is the client sending the opposite change. Results include the previous labels and state
  to make that possible.
- **Startup gives the places,** with the words, icon, tab and order of each. So a client can handle one it has never
  heard of, and a new place needs no client release.
- **After a change,** the reply gives each thread's new state and `rev`, so the client needn't sync to
  see its own edit.
- **Lists and long threads come a page at a time** (5.7), 50 on each. If there are `more`, the page has `next`, which the client
  gives back as `before`. It says where the last thread or message on the page was, so what comes or goes meanwhile makes
  nothing after it come twice or be missed. A thread that gets a message goes to the front, where the first page has it. A
  page can have fewer than 50, or none, and `more` still be true. A `before` that core couldn't have made is a 400, and one
  from another list only says where to start.
- **So far**, `GET /threads` takes `list`, which has to be a place, `flagged`, `all`, `unseen` or the ID of a label of
  your own (5.5), and `before`. A label of your own that isn't there or is deleted is a 404, and any other list a 400.
  `at` comes when a client needs to go to a date, and `fields` when one needs that (the owner, 2026-12-30).
  `GET /threads/{id}` takes `content` and `before`. Startup gives who the caller is, by ID and name (2.4), and each
  account's name, language, [how many threads](CLIENT-NEEDS.md#totals-for-each-place) each place has and how many of
  them are unseen (10.4), and the first page of its inbox. It also gives [the types](#message-types) and which
  [words](#languages) there are (3.9), and [the places](ORGANISING.md#places) (5.2). Of each account's own labels it
  gives the `id` and `name` (5.5), in the order of their names, and no counts, as those take a query for each label.
- **So far** (5.5), `threads:modify` takes up to 100 threads, each once, with at least one of `place`, to move it,
  `seen`, `putOn` and `takeOff`. A place has a field of its own, as a thread that core gives has, so nobody can ask
  for two or for none (the owner, 2026-12-31). `putOn` and `takeOff` are lists of labels, by ID: your own, or
  `flagged`. One twice, one in both, one that isn't there, one of core's that nobody can put on, and a deleted one in
  `putOn` are each a 400 that names it, and nothing changes. **The change to one thread is saved whole or not at
  all,** but many threads are saved [in several pieces](DATA-MODEL.md#commits). This replaces "all or none", which 5.2
  had for its 10. A thread that isn't there has the `problem` `notFound` in its result, and one that [a newer
  message](ORGANISING.md#moving-a-thread-that-has-just-changed) kept from moving has `conflict`. One that would have
  more than 9 of your own labels has `tooManyLabels`. Neither is changed in any way. For each of the others the reply
  has all that a list shows, as it may have changed in other ways since the client looked. If other changes keep
  getting in the way, or there is no time for all the threads, it is a 409 with no `fields`.
- **So far** (5.6), `messages:modify` takes `thread`, `messages`, a list of 1 to 100 of its messages, each once, and `seen`. The
  reply has the `thread` as it is now, in the same form as a list does. It is all or none, as it is one transaction. A
  thread or a message that isn't there, or a message that isn't in that thread, is a 404. One of your own, or one twice, is a 400
  that names it. `threads:modify` marks a whole thread, and [says which messages that is](DATA-MODEL.md#read-state).
- **A thread can have the ID of a label that a client doesn't know,** such as one that is deleted, or a new one of
  core's. The client leaves it out.
- **Live updates name the threads of each piece as it is saved,** so other devices can hear of a call of many threads more than once.
- **Getting a thread doesn't mark it as seen.** Only a client knows whether somebody has looked at it.
- **A thread that isn't there, and one in an account that isn't yours, get the same `notFound`.** So do messages, and any
  version of a body but the one that the message has now.
- **A thread's messages say what they have, and a body what was written.** `participants`, `deliveredTo` and `files` are the
  first 100 of each, with a count of all the participants and files. Nothing lists the rest of the files yet, but
  [a link](#files) to one works. A body has the text, the safe HTML and the type's `detail`, but not the version of the text
  for search and summaries.
- **A reply has to fit in what AWS lets a function send,** which is 6 MB, counted after the reply is written twice as JSON. A
  thread takes at most 3 MB of that, so that it is quick at 256 MB of memory (about a third of a second to build, estimated
  from a measurement on another machine, 2026-12-31). A body that there is no room for is marked `leftOut`, and a client asks
  for it by itself. If even the messages alone don't fit, there are fewer, and `more` is true. A single body may take the
  whole 6 MB. The largest that core stores can take more, if it is nearly all characters such as `<`. Then the HTML goes, and
  after it the end of the text, and `cut` is true. The 50 threads of a list take at most 4.6 MB, if all that strangers wrote
  in them is as long as it can be, and such characters.
- **A list gives each thread as it is now.** If one changes while core reads the list, it is in its new position, or
  left out if it has gone from the list. So a page can have fewer than 50 while there are more.
- **A generic client can handle any type** from the common fields and `display`. A client that knows
  the type also uses `detail`.

## How a client connects

A client has to know one address: that of core's API in its environment. `GET /v1/clients/{name}` gives the rest (the
owner, 2026-12-30). So a client needn't be in core's AWS account, or use AWS at all.

```json
{ "client": "web",
  "api": "https://…",
  "login": { "issuer": "https://…", "pages": "https://…", "clientId": "…", "scopes": ["…"] },
  "files": ["https://…"],
  "live": { "url": "wss://…", "host": "…" } }
```

- **`name` is one Cognito app client,** such as `web` or `cli`, from core's configuration. Each has its own answer, so
  another client can be added later, even with its login in another pool. An unknown name gets `notFound`.
- **`api` is the address that the call was made to,** which core takes from the request's `Host` (the owner, 2026-12-31). So it is
  right in every environment, and still is when the API gets a name of its own. rdk gives a function no other way to know it.
  AWS answers only for the API's own names. `Host` is an optional parameter in core's API document for this alone, and a
  client does nothing for it.
- **It isn't the [app ID](#settings-for-each-app).** Several clients can be one app.
- **`files` is where links to files point,** as a web page must say beforehand which addresses it uses.
- **`live` is where to listen to [live updates](#live-updates),** and the host that goes with the token. A web page must
  allow that address too.
- **It needs no login, as it is what a client needs in order to log in.** So it holds only addresses and IDs that a
  client shows to anyone who looks, and never anything about a person or an account. It reads only core's own configuration.
- **It has a low limit on requests, of its own,** 1 a second and 10 at one moment, so a flood of them can't use up the limit for everyone else.
- **Fields may be added, and none changes its meaning.** When an address changes, the old one keeps working until clients
  have moved, as one may have saved the answer.
- **The API's address mustn't change,** so it is to be a name under our own domain. Until 10.10 it is the one that AWS gave,
  while the owner is the only user (the owner, 2026-12-31).
- **At first there is no `files`.** The first web app doesn't need it, as it has to allow pictures from any
  address.

## Message types

Startup lists the [public parts](TYPE-CONTRACT.md#what-the-fields-say) of each type's manifest once, in the order of
their names:

```json
{ "types": [{ "type": "email", "icon": "envelope", "tone": "plain", "audience": "participants", "addressKinds": ["email"] }] }
```

**A type that a user can create also has its form,** [`compose`](TYPE-CONTRACT.md#a-form-to-create-one), and each account says
whether it can create one (11.8):

```json
{ "types": [{ "type": "email", "…": "…", "compose": { "finish": "send", "attachments": true, "fields": ["…"], "addressFormats": { "email": "email" } } }],
  "accounts": [{ "id": "…", "types": [{ "type": "email", "create": false, "why": "notYet" }] }] }
```

- **The form has every limit,** as core puts in its own where the manifest has none. `attachments` and each `required` are always
  there too. So a client needs to know none of them.
- **`types` of an account has only those with a form.** It is a list, which supersedes the object that was here.

- `addressKinds` is left out for a type with no addresses.
- **`create` is true if the type saves.** If it sends, it is false, with the `why` `notYet`, until core can send (12.4). From
  then on it is true if the account holds an address of one of the type's `addressKinds`, and otherwise false with `noAddress`.
- **`why` is a code,** and core has the phrase `why.<code>`. There may be new ones.
- A thread gives how many messages of each type it holds, as `types`, so a list can say "Email" or
  "Note" without fetching messages. It is a list, with a `type` and a `count` in each.
- A message whose type isn't in the list still has its common fields, and counts as private.

## Settings for each app

Settings live in one of three places:

| What it affects | Kept | Example |
| --- | --- | --- |
| What core does | On the account, with `PATCH /settings` | Language, time zone, when a day starts |
| How one app looks and works, on all your devices | Here | Shortcuts, tips dismissed |
| One device | On the device, never sent | Text size, dark or light |

**Each app has a store of its own,** as another client may have quite different options (the owner, 2026-12-27).
Core keeps the values and never reads them, so an app can add a setting with no change here.

- **The app is known from the login, not from what the client says.** Every access token carries the Cognito
  `client_id` it was issued to, and core's configuration maps each one to an app ID, such as `jmail-web`. No call takes
  an app ID, so an app can't read or change another's settings.
- **Several `client_id`s can be one app,** such as the web app and a wrapped copy of it for phones.
- **They belong to the person,** not the account, so they are the same in each account they use.
- **Each setting is its own row,** so two devices changing different ones don't undo each other. For the same
  one, the last change wins.
- Startup returns the calling app's settings. An app that is already open gets a change the next time it calls startup.
- At most 100 settings an app, 4 KB each and 64 KB in all. The value is any JSON.
- **Nothing private goes in them:** no mail, addresses, searches or passwords. Core can't check, so it is a rule for
  whoever writes an app. Anything about a thread belongs on the thread.
- An unknown `client_id` can't log in at all, so **a client someone else writes needs the operator to add it.** What it
  may then do with your mail is a separate decision, not made here.

## Languages

`GET /v1/words?lang=mi` returns every phrase core and the types have, in that one language, with
[gaps filled](TYPE-CONTRACT.md#words-and-languages):

```json
{ "lang": "mi", "version": "…",
  "core": { "error.overQuota": "…", "label.inbox": "…", "field.to": "…", "why.notYet": "…" },
  "types": { "email": { "name": "…", "finish": "…" } } }
```

So far core's own are `error.` and each [kind of error](#errors), `label.` and each list that `GET /threads` takes, and
`tab.` and each tab that startup gives a place. Also `field.` and each [field of a form](TYPE-CONTRACT.md#a-form-to-create-one),
which a type can have its own phrase for, and `why.` and each code for why [a type can't be created](#message-types).

- **`lang` is any tag of BCP 47,** and has to be there. The reply repeats it as it was written. Capital letters make no
  difference. A language that there are no words in gives English, and isn't an error. What isn't a tag is a 400.
- **Any login may ask, also one with no account,** as the first screen needs words too. Nothing in them is private.
- **Core's other replies hold codes and data, never sentences,** but for [`GET
  /v1/rule-parts`](RULES.md#what-a-rule-can-be-made-of), which has a language of its own (the owner, 2027-01-01). The client looks
  up a code in the words it holds. A client must expect a code that has no phrase.
- **Startup gives the `version` of the words and the languages there are,** as `"words": { "version": "…",
  "languages": ["en", "mi"] }`. A client asks again only if the version or the language has changed, and keeps the last
  set, so it works offline.
- **The version is a hash of every phrase in every language.** So it changes when any of them does or a type is added, and
  a new icon leaves it as it was. Only compare it.
- **A language is listed if core or any type has a word in it,** so some may have only a few.
- **Dates are UTC timestamps and counts are numbers.** Formatting them is the client's work.
- **An account has a `language`,** chosen by its owner, and set at first to the one the client was using. A client may
  ask for words in another.
- **Mail stays in its own language and direction,** whatever the language of the screen.

### The language of summaries

**Summaries are written in the account's language,** whatever the thread's (the owner, 2026-12-27).

- Each summary records the language it is in, so a client can mark it for screen readers, and who wrote it: `ai`, or a
  rule. [Text from your own rule](RULES.md#summaries) has no language recorded, and is never translated.
- After a change of language, a thread keeps its old summary until its next message. Rewriting
  them all would cost about as much as an import.
- **Only English has been tested.** Nano is listed for English, Spanish, French, German, Japanese and
  Italian. Any other language, Māori included, needs a test first, and perhaps another
  model. Until a language has passed one, its summaries are in English.

## Errors

A fixed set: `invalidRequest`, `unauthenticated`, `loginTooOld`, `forbidden`, `notFound`, `conflict`,
`overQuota`, `rateLimited`, `unsupportedVersion`, `serverFail`. Each has
an HTTP status, and appears on each item in a bulk reply. An account the caller doesn't belong to
gives `notFound`.

The body has one shape, as `application/json`. `kind` is always there. Some errors have more beside it, such as
[`held`](CLIENT-NEEDS.md#when-a-message-is-held), or `fields`, which gives the places that were wrong. It has codes
and data, and never sentences:

```json
{ "error": { "kind": "invalidRequest", "fields": [{ "in": "query", "name": "limit" }] } }
```

`in` is `path`, `query`, `header` or `body`. In a body, `name` is the place, such as `/labels/0`, and is
empty for the whole body.

**`why` says what is wrong there, as a code,** where the place alone doesn't. So far only the calls that save a rule or a contact, or find
one, give it, for each mistake at once: `{ "in": "body", "name": "/steps/2/args/place", "why": "notThere" }`. It isn't there if the
request is of another form than the API document says. New codes may come, so a client needs something to say for one that it
doesn't know.

| `why` | |
| --- | --- |
| `missing`, `empty` | It has to be there, or there has to be something in it. `missing` at a step's `args` is for an action that needs at least one of several |
| `malformed` | It isn't in one of the forms that there are, or isn't written as an ID of that kind, or a name, is |
| `tooLong`, `tooMany` | It is over a limit |
| `reserved`, `taken` | The ID means something else to core, or the name of [an argument of the rule's own](RULES.md#timers) does, or another rule has the ID, or another contact the address. `taken` is a 409, and for an address it has `contact`, the ID of the one that has it |
| `repeated` | The list has it already, further up |
| `unknownEvent` | No rules run on that event yet |
| `unknownModule`, `unknownAction`, `unknownComparison` | There is none of that name, or [rules for that event](RULES.md#what-a-rule-can-be-made-of) can't use it |
| `unknownArgument` | The module or the action doesn't take it |
| `unknownValue` | No step above gives a value of that name, and nor does the event |
| `wrongKind` | A value of that kind can't be there, or can't be compared like that |
| `notThere` | It is the ID of nothing that can be there, or a choice that there isn't, such as a `senderKind`. For a `position`, no other rule of the list has it. For a `from`, no starting rule has it |
| `notCurrent` | The starting rule has another version now |
| `needsReference` | It is the ID of a message, and has to be a value that a step above or the event gives |

The statuses so far:

| Status | `kind` |
| --- | --- |
| 400 | `invalidRequest` |
| 403 | `forbidden` |
| 404 | `notFound` |
| 409 | `conflict`, or `overQuota` if the account has as many of something as it can |
| 429 | `rateLimited`, if a person has used something as often as [its limit](SECURITY.md#limits) allows. `Retry-After` says in how many seconds they can try again. So far only search gives it |
| 500 | `serverFail` |

**AWS answers some requests itself,** before they reach core: 401 if there is no login token or it has expired, 403 if
the token lacks jmail's scope, 404 if there is no such route, and 429 if there are too many. For the calls that other
functions sign, it is 403 if the request is unsigned or not allowed. Those have another shape, `{"message": "..."}`, so a client goes
by the status when there is no `error`. AWS's 429 has no `Retry-After`.

**A field that core doesn't know is a 400,** so that a mistake in a name shows (the owner, 2026-12-30). `name` is the
place that has the field. The exception is [the envelope](TYPE-CONTRACT.md#compatibility), where core ignores it.

## Versions

`/v1` only gains optional things, never a new error kind. So a client ignores a field of a reply that it doesn't know,
and doesn't send a new field before core takes it. A breaking change is `/v2`, with `/v1`
kept as a translating package until logs show nobody uses it. Clients send `Client-Version`, and
startup says the oldest version supported.

## Caching

Bodies: `no-store`, as the app keeps them itself, by version, where
[logging out can wipe them](SECURITY.md#sessions). A thread is `no-store` as well (4.1), since it may have bodies in it.
**The rest isn't built.** Lists: `private, no-cache` with an
`ETag` made from `rev`, so an unchanged screen costs a `304`. Nothing private is cached at an
edge.

## Login

Cognito Essentials with its managed login pages, passkeys or an authenticator app, and no trigger
Lambdas. The HTTP API's JWT check rejects bad tokens
before any code runs. Every `/v1` route requires the app's own scope, as otherwise an ID token would be
accepted in place of an access token.

1. `api` maps the token's issuer and `sub` to a jmail user. Accounts belong to the user, never to
   the `sub`, so a second login method can be added later.
2. On the first login, startup refuses with a reason, and the client sends its one-time invite code
   to `invites:accept`. (Matching by email address wouldn't work: it isn't in the access token.)
   Setup is two repeatable steps. The base role claims the invite and writes the user, membership
   and account ID as [directory rows](DATA-MODEL.md#directory-rows), in one transaction,
   and refuses a login that already belongs to a user. Then an
   ordinary commit creates the account, and emits `account.created`. The next call
   finishes an interrupted setup.
3. `enrich` creates the account's vector index [with its first message](../SEARCH-DESIGN.md#the-index). Until then a search
   finds nothing. That `jobs` creates it, and that search says "not ready", is superseded (2027-01-01).
4. Every request checks membership of the account in its path. That is cached for 60 seconds.

The rest is Cognito's, and [works for federated logins too](SECURITY.md#sessions).

**So far there are no invites** (2.4). The operator adds a person to the user pool, and `make create-user` makes the user and
the account, with their names. Until then startup refuses their login with `forbidden`, as it refuses a user with no account.

Claiming an address for an account is an operator command in 0.1.

## Files

- **Download:** `POST /files:link` takes up to 50 files, each by its message and its ID there. `api` checks that the message
  still exists and has the file, then signs an S3 link with the account's scoped credentials. **There is a result for each,
  in the same order:** a `url`, or a `problem` that is `notFound`. The rest still get their links.
- **A link lasts 10 minutes,** or less if the credentials that signed it end sooner, as it dies with them. rdk renews those
  only a minute before they end, so go by the reply's `expiresAt`. Links differ each time, so clients cache files by
  message and file ID.
- **PNG, JPEG, GIF, WebP and PDF may open in place. Everything else is forced to download,** SVG and HTML too, as they can
  run scripts (the owner, 2026-12-31). A picture in a page shows either way. A file with no name is called by its ID.
- **Any file of a message can be linked to,** the original and those past the 100 that the message lists too. Only
  `content.json` can't, as [its own call](#calls) gives what is for clients.
- **Upload:** `api` checks quota and returns a presigned PUT, or parts for a large file, into
  `staging`, with the size and checksum signed. The file is copied to `files` when a message uses
  it.

## Live updates

Done in test (step 10.3). One AppSync Events channel for each account. After each commit core
publishes the IDs of the threads that changed, and nothing else: `{"threads":["…"]}`.

- **With no threads, `{"threads":[]}`, something else that startup gives has changed** (5.5): so far, the account's own
  labels. A client asks for startup again. Its contacts are the same (6.21), though startup doesn't give them, so a client that
  shows those asks for them too. The web app does already, as it takes such a message to mean that core can't say
  which threads changed.
- **A commit that changes threads and labels sends both messages** (6.21), such as the one for an account's first message, which
  [brings a label](RULES.md#labels-that-come-with-the-starting-rules).
- **Startup gives each account's `liveChannel`,** the whole name to listen to. A client uses it as it is, and takes it from
  each new startup, as it can change. [`getClient`](#how-a-client-connects) gives where to connect, and
  [openapi.yaml](../../../api/openapi.yaml) says how.
- **Who may listen:** `may-listen` allows only the accounts of the caller's own login, when they start to listen. The token
  needs core's scope. No channel with a wildcard is allowed, and only core may publish.
- **A message can be lost, come twice or come out of order.** So it is only a nudge: a client fetches the threads named, and
  fetches what it shows again each time that it has connected and listens. It will call `sync` for that (10.2). Until then it
  can ask for startup again.
- **Core sends after the transaction has gone through, and before it answers the call.** Sent earlier, a client could fetch
  the thread before it had changed. Sent after the answer, AWS could stop the function first. It waits a second at most,
  so that is the most it can add to a call. An error is logged, without an account or a thread, and the change stands.
- **Nothing is sent** for a repeat or anything else that changes nothing, for a change that wasn't saved, or when no answer said whether it was. Nor is it for
  what no client shows: a change of only [thread keys](TYPE-CONTRACT.md#how-core-finds-the-thread), the made-up rows, and the
  operator's commands.
- **Someone who loses access can hear thread IDs for up to 24 hours,** as an open connection isn't checked again. Accepted
  for now (the owner, 2026-12-31): the IDs are random, and lead to nothing without access. **Before accounts can be shared,
  losing access must change the channel's name.**

## Search

**So far** (6.6) `POST /v1/accounts/{acct}/search` takes `text`, of up to 1,000 characters, and `filters`. It gives up to 50 threads, the best
first, with no second page. [What was agreed](../SEARCH-DESIGN.md#in-production) says why.

- Each result has the `thread`, as in a list, the IDs of up to 10 `messages` of it that fit, and `foundBy`: `words`, `meaning` or
  both.
- `searchedByMeaning` is false if the search by meaning didn't work, and only words were looked for.
- `reranked` (6.11) is true if the best 50 messages are in the order of [the second model](../SEARCH-DESIGN.md#6-rerank), and false if that was slow
  or down. Then the same threads are there, in the order from before it. It is left out if nothing was to be reranked: for a code, an address or
  a phrase in quotes, with no `text`, or with fewer than two messages.
- Threads in trash and spam are left out, unless `places` names those.
- `filters` (6.8) has `from`, up to 10 addresses, and `since` and `before`, for a message's `sortAt`. For its thread as it is now, it has
  `places`, of which it is in one, `labels`, the account's own, all of which it has, and `unseen` and `flagged`, which can only be true. A
  message has to fit all that are given. [How they work](../SEARCH-DESIGN.md#filters).
- With `from`, the `text` can be left out. Then the senders' threads are listed, newest first, with an empty `foundBy`.
- `completeBackTo` is there if the search didn't look at everything that fits the filters: from then on, it did. To go on from there,
  search again with it as `before`. This was to be called `meaningBackTo`, and is for a list too.
- `incomplete` is true if over 500 messages, fewer if they are long, or very many threads, fit the filters about threads. Then some that fit may be missing, and
  there is no `completeBackTo`. With `from` (6.9), it is true only if the senders also have too many: over 500 messages that fit, fewer if they
  are long, or about 1,000 in the time, whether they fit or not.

The rest is for later: `POST /search` with text, filters, `as` (threads or messages), `sort` (relevance or date) and
`fields`.

- **No text:** listed from DynamoDB: a label (places, unseen and flagged are labels too), a sender or person, dates or type.
- **With text:** as [SEARCH-DESIGN.md](../SEARCH-DESIGN.md), in ordinary Go, at most 16 queries at
  once. Your own labels are [part of the search](ORGANISING.md#labels-are-in-the-search-index). Afterwards
  core checks every label, trash and spam, read state and deletion against DynamoDB, groups by thread,
  and marks matches.
- **Filter counts:** by date from the daily rows, by sender or person from their address rows.
- **The reply says what was left out:** `completeBackTo`, as above,
  `reranked: false`, as above, and `incomplete`, as above, or when a label is still being indexed (6.29).
- **Reranking runs in Oregon for every account** (the owner, 2026-12-26). Lookups are never sent.

## Speed

Targets from the concept, and estimates to check:

| | Target | How |
| --- | --- | --- |
| Startup | 1 s | Reads run side by side: membership, labels, inbox rows then 50 threads |
| Open a thread | 1 s | One query, one batch read, up to 5 bodies from S3 at once |
| Other calls | 300 ms | One or two reads, or one commit |
| Search | 2 s | About 0.7 to 0.9 s for its two slowest parts |

`api` loads no Bedrock or S3 Vectors client until a search needs one, to keep its start short.

## The web app's edge (0.2)

**The app calls the HTTP API directly** (the owner, 2026-12-30). So the API allows calls from the addresses of the clients
we name (CORS), and from no other site's pages, and says how long a browser may remember that. This replaces the earlier
design, where the app's CloudFront passed `/v1/*` to the API so that both had one origin.

How the app itself is served is
[`jmail-web`'s](https://github.com/jarrod-lowe/jmail-web/blob/main/docs/ARCHITECTURE.md) to decide.
