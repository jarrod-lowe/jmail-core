# jmail-email

Everything that is true only of email. Move this page to the `jmail-email` repo when that exists.
It relies on the [contract](TYPE-CONTRACT.md) and nothing else of core's.

**In 0.1 it has no database.** It is a queue and one Lambda, because `ses-mail` holds the raw email and
the queue holds the delivery until core has both. Its one table arrives in
0.3, to track what is being sent.

## Receiving

`ses-mail`'s bus → a rule → the `jmail-email-<env>-received` queue (standard, kept 14 days) →
the function `receive`. The queue belongs to `jmail-email`. Their names differ because rdk doesn't let two things in a
project share one.

1. **Find the accounts.** For each recipient, ask core for the exact address, then the one with its
   `+tag` removed, then `*@domain`. The first match ends the search, even if that account is closed,
   when the delivery is counted and dropped. Group recipients by account. Recipients nobody owns
   go to the queue [`unrouted`](#addresses-nobody-owns), and don't hold up the others.
2. **Fetch the raw email.** Ask `ses-mail`'s endpoint for a short-lived link, then download it into
   memory, as `typekit` takes files whole. This repo has no permission on `ses-mail`'s bucket. Read headers from the
   email, not from the event, which can cut them short.
3. **Parse** (below), once, whatever the number of accounts.
4. **For each account:** `prepare`, upload to the links it returns, `commit`.
5. Acknowledge only when every account has succeeded. Report failures by `messageId`: the old
   deliverer used `receiptHandle`, which only worked because it took one message at a time.

### Addresses nobody owns

The owner agreed on 2026-12-30 that:

- **`receive` handles `unrouted` too,** and looks the addresses up again on each try. So claiming an address within about 80
  minutes is enough. After that the message is set aside with an alarm, and AWS's redrive can try it again. A queue that only
  holds messages would have neither.
- **If others own some of the recipients, theirs is stored first.** Only then does a copy with the rest go to `unrouted`, so
  that trying again doesn't send it twice.

### Emails that can't be parsed

An email that can't be parsed is still stored: the raw file, whatever headers can be read, and the
`lossy` hint. Losing mail is worse than showing it badly.

**A fault of our own is different** (the owner, 2026-12-30). If the code crashes on an email, or makes something that core
refuses, nothing is stored. The email is set aside with an alarm, and can be sent through again after the fix, within 14
days. A bare copy wouldn't do: once core has a message, a better try doesn't replace it.

## What email supplies

| Contract field | Rule |
| --- | --- |
| `dedupeKey` | `Message-ID` plus a hash of the whole body with attachments, `From`, `Subject` and `Date`. Without a `Message-ID`, a hash of the whole raw email. The body is included so that someone reusing a known ID can't hide a real email. An email marked `suspect` adds a marker to the hash, so a forged copy is never taken for the real one. All of it is one SHA-256, as a `Message-ID` can be longer than a key. **How it is made can't change,** or every email sent again would be stored twice |
| `deliveryId` | The SES message ID |
| `sortAt` | When SES received it |
| `senderVerified` | From SES's own DMARC result in the event: pass is `yes`, fail is `no`, anything else `unknown`. Also `unknown` unless there is exactly one `From` header with one address, as SES and our parser could pick different ones. **Never from an `Authentication-Results` header in the email**, which a sender can forge |
| `threading.own` | `id:` and this `Message-ID`, exactly as written. Left out if there is none |
| `threading.joins` | The same form: `In-Reply-To`, then `References` from last to first. At most 10: the newest 9, and the oldest |
| `threading.weak` | `subject:` and the subject in lower case, without tags such as `[club]` at the start or words such as `Re:` and `Fwd:`, on every email that has one. `search` is set only for a reply, not a forward, that has neither header. 30 days, with a shared participant. The words are a short list of our own, as the Go libraries know only English ones. It can grow, and needn't be complete (the owner, 2026-12-31) |
| `domains`, on `from` | From the part after the `@`, by `contract`'s list of public suffixes and shared hosts |
| Address value | Lowercased, with an internationalised domain in its ASCII form. The `+tag` is kept |
| `senderKind` | [A guess from the headers and the address](#who-an-email-is-from): `bulk`, `organisation`, `person` or `unknown`. **Never `notification`** (the owner, 2026-12-31). **To check** how often it is right, by counts only |
| `about` | **Always left out** (the owner, 2026-12-31). [A rule sets it](ORGANISING.md#who-sent-it-and-what-its-about), with a module for that service |
| `variables.automatic` | Always `true` for `Auto-Submitted: auto-replied`. For any other value but `no`, `true` unless `senderKind` is `bulk` (the owner, 2026-12-31) |
| `variables.list` | The `List-Id`, if the email has one (6.13). `variables.reason`, from a table of services that say why they wrote, is **superseded**: only the module [`github`](MODULES.md#github) knows a service, and gives what its emails are about (the owner, 2027-01-01) |
| `variables.scan` | What SES's spam and virus checks say together. `virus` or `spam` if either failed, `virus` first. Otherwise `unchecked` if SES couldn't scan it, `unsure` if SES couldn't tell, or `clean`. [A rule of yours](RULES.md#doubtful-mail) can read it (the owner, 2026-12-30). That a starting rule, "Doubtful mail", does is **superseded** (the owner, 2027-01-01) |
| `variables.suspect` | **`true` when DMARC failed and the sender's policy is `quarantine`** (the owner, 2026-12-26), **or for what `ses-mail` [should have dropped](SES-MAIL-CHANGES.md#what-doesnt-change)** (the owner, 2026-12-30): spam, a virus, or a DMARC failure when the policy is `reject`. Whatever the `From` header holds, so a strange one is no way round it. The starting rule "Suspect mail" then puts it in spam, and core [ignores its thread keys](TYPE-CONTRACT.md#how-core-finds-the-thread), so it can't pull a real thread into spam |
| `detail` (`email/1`) | The message IDs, the sender's date, `Sender`, `Reply-To`, the mailing list, unsubscribe links and SES's results, as [its schema](https://github.com/jarrod-lowe/jmail-email/blob/main/internal/message/schemas/email-1.json) says. The MIME structure and calendar parts wait until something needs them (the owner, 2026-12-30) |

### Who an email is from

The owner agreed on 2026-12-31 that `senderKind` is the first of these that fits:

| | When |
| --- | --- |
| `bulk` | It has `List-Unsubscribe` or `List-Id`, or its `Precedence` is `bulk` or `list`. With `Auto-Submitted: auto-replied`, `Precedence` alone isn't enough, as Gmail's holiday replies have both |
| `organisation` | The address is one such as `no-reply@`, `info@` or `orders@` |
| `person` | Any other address at a provider of personal mail |
| `unknown` | Anything else |

**Email knows about no service in particular.** What is a `notification`, and what it is `about`, is for [a rule with a module
for that service](ORGANISING.md#who-sent-it-and-what-its-about), and there is one for [GitHub](MODULES.md#github). That email has a table of services for these is
**superseded**, and so is guessing from a sender's name.

**If SES's DMARC, spam or virus result is missing from the event,** the email is set aside, and not guessed at.

**Files:** `raw` (the original, `message/rfc822`), each attachment and inline image, any body too
long for `content.json`, and `content.json` itself.

**An email that is too long for `content.json`** loses its HTML from it first, which goes in the file `html`, still
sanitised, and clients show the text. If the text alone is too long, it is cut, and the file `text` has all of it. Either
way the message is marked `truncated` (the owner, 2026-12-30).

## Parsing

- MIME tree, every charset with a fallback, encoded headers, address lists and dates. **Libraries with a good
  reputation do the parsing** (the owner, 2026-12-30), and our code only sets limits, chooses and tidies. Bodies
  use [enmime](https://github.com/jhillyerd/enmime), and HTML [goquery](https://github.com/PuerkitoBio/goquery).
- **Where an email has both HTML and plain text, the text comes from the HTML,** as that is what mail programs
  show. The plain text is used if the HTML shows none.
- **HTML for display:** an allowlist sanitiser removes scripts, forms, frames and event handlers. Its pictures are
  [marked as the contract says](TYPE-CONTRACT.md#pictures-in-html), so nothing remote loads until the user asks. The
  original stays in `raw`. The owner agreed on 2026-12-30 that:
  - [bluemonday](https://github.com/microcosm-cc/bluemonday) picks the tags, attributes and links. goquery then
    balances the tags, last of all, so that an email can't break out of the box it is shown in. CSS is read with
    [tdewolff/parse](https://github.com/tdewolff/parse), as a short, hostile `style` keeps bluemonday's own busy for a
    minute.
  - **Styles on an element are kept,** less what could load something or cover the rest of the page. Background
    pictures go and background colours stay. Negative numbers go too, except in letter spacing, down to -2px (the
    owner, 2026-12-31).
  - **Style sheets (`<style>`) are kept, filtered** (the owner, 2026-12-31), as they hold the phone layout and dark mode:
    - tdewolff/parse reads them. Only plain rules and `@media` stay, with the same styles as an element may have, so
      nothing in them can load anything. They keep `!important`, which phone layouts need and elements still lose.
    - The browser confines them to their email, with CSS's `@scope`. A browser from before December 2025 may not know
      it, and then ignores the sheet.
    - Classes and IDs get a prefix, so that an email can't use the client's own.
    - One that is too big, can't be read, or would keep the reader's browser too busy is left out. The email is shown
      without it, and isn't marked `truncated`, as none of its content is lost.
    - Email stored before this gets its style sheets when it is refilled.
    - No library does the filtering well enough. The only Go one found,
      [htmlpolicy](https://gitlab.com/grepular/htmlpolicy), is AGPL, seven months old and before version 1.
  - **HTML past [a limit](#limits-on-hostile-email) isn't cut but left out,** and the text is shown.
  - Tracking pictures aren't told apart from others, so they load if the user asks for the email's pictures.
- **Attachments and pictures** become files, each with its name, type and SHA-256. The owner agreed on 2026-12-30 that:
  - A picture is `inline` only if it is a PNG, JPEG, GIF or WebP, by its content and not its label, and the HTML that
    we give shows it. Every other picture is an `attachment`, SVG included.
  - Other versions of the email's text aren't files, but a calendar invite is, once if its copies are the same. The
    signature of a signed email isn't one either. `raw` has them all.
  - A text with a file name that is shown in the email is also a file.
  - A type that is missing, broken or as vague as `application/octet-stream` is worked out from the content, with
    [mimetype](https://github.com/gabriel-vasile/mimetype). Any other stays as the sender wrote it, but a client can't
    trust it.
  - A file that came with no name has none, and the client words that. An attached email is named after its subject.
    Folders and invisible characters are removed from names. Two files may have the same one.
  - A damaged file is kept as far as it could be read, and the email is marked `lossy`.
  - Outlook's `winmail.dat` stays one file, and [opening it is for later](../IMPLEMENTATION-PLAN.md#later).
- **Links** may be `http`, `https` or `mailto` only, unsubscribe links included. SVG is never inline.
- **The sanitiser must be safe on its own,** as core can't make a client do more. A careful client adds a second
  defence: a frame whose sandbox never allows scripts, with a policy that blocks remote loads the
  sanitiser missed, such as a CSS `url()`.
- **Text for search and summaries:** two versions, with and without quoted replies and signatures, and [both are always
  kept](TYPE-CONTRACT.md#contentjson). The owner agreed on 2026-12-30 that:
  - **Text a person can't see is removed from both,** and from the preview: what is invisible, tiny, off the screen or
    the colour of its background, whether an element or a style sheet says so.
    [go-premailer](https://github.com/vanng822/go-premailer) finds what the style sheets apply to, and
    [csscolorparser](https://github.com/mazznoer/csscolorparser) reads colours. Where it can't tell, the text stays.
    The rules come from [`spikes/summary/`](../../../spikes/summary/README.md#hidden-instructions), which is a
    record to learn from, not code to import. Unlike there, text that only Outlook hides stays, as newsletters do that
    to buttons.
  - **The short version loses only what a reply quotes.** Forwarded text stays, and so do answers written between
    quoted lines. Outlook writes a reply and a forward the same way, so there the subject decides (`FW:` or `Fwd:`).
  - **If it isn't clear, the quote stays,** as losing real text is worse. If nothing would be left, the short version is
    the same as the full one.
  - **Signatures go only if they are marked:** by a `--` line, by the mail program in the HTML, or as "Sent from my
    iPhone". Any other is guesswork.
  - **The rules for quotes are our own,** as no Go library was good enough: all three that were tried cut newsletters
    short, and none has had a release since 2023. In HTML they go by the marks of Gmail, Outlook, Apple Mail,
    Thunderbird and Yahoo. In plain text, by `>` lines with the line above them that says who wrote it, in any language,
    and by Outlook's From, Sent, To and Subject lines, in English and only in a reply, as bookings have such lines too.
  - An answer typed below Outlook's header is lost from the short version, as nothing there tells it from the quote. The
    full version has it.
- **A better parser later:** run the raw files through it again and replace the content with
  `PUT …/content`. Core then re-indexes and re-summarises.

## Limits on hostile email

`receive` handles whatever strangers send, so it assumes the worst:

- It takes **one email at a time** from the queue, so a bad one can't use up another's attempts.
- It limits MIME depth, number of parts, header size, decoded size and parsing time. **Past any limit it
  stops parsing** and stores the raw file with the headers, and any text, that it has, marked `truncated`.
- The number running at once is capped, so a flood can't starve `ses-mail` or core in a shared AWS account.
  The rest wait in the queue.

## What `ses-mail` has to change

**jmail can't receive mail until `ses-mail` changes.** Eight changes, with their scope and status, are in
[SES-MAIL-CHANGES.md](SES-MAIL-CHANGES.md). A plan for this repo must include them.

**Everything the two share is an entry point:** `ses-mail`'s endpoint and (in 0.3) outcome topics,
and `jmail-email`'s queue. Neither reads the other's stored data.

Gmail and jmail can both receive the same address, as a rule may hold several actions.

## Importing from Gmail (a later version)

Reading a Takeout archive will belong to this repo, storing it to core.
[Not to be planned now](DATA-MODEL.md#import-a-later-version).

## Sending (0.3)

Drafts, replies, the [undo window](CLIENT-NEEDS.md#cancelling-a-send) and thread placement are core's. On `action.requested` with `send`:

1. Load the draft and its files from core's endpoint. Check that looking up the sender address, exactly
   as for incoming mail, gives this account. Matching a `*@domain` it owns isn't enough, as someone else
   may own the exact address.
2. Build the MIME, with `In-Reply-To` and `References` from [the message it
   answers](CLIENT-NEEDS.md#which-thread-a-message-of-yours-goes-in), or neither if there is none, and upload it as
   `raw`.
3. Record the attempt in the `jmail-email` table (below), then hand the email to `ses-mail`, which sends it through SES.
4. Report `done`, with the SES message ID and this message's thread key, so replies find the thread.
5. `outcomes` subscribes to `ses-mail`'s bounce and complaint topics and reports them against the
   sent message.

The table is in [single-table design](README.md#repositories), though it starts with two kinds of row:

| PK | SK | |
| --- | --- | --- |
| `SEND#<action>` | `META` | State of an attempt, account, message, SES message ID |
| `SES#<SES message ID>` | `META` | → the action, so that a bounce or complaint finds it |

**`ses-mail` does the sending, and `jmail-email` hands it the finished email** (the owner, 2027-01-02). So this repo needs no
permission to use SES. `ses-mail` already has SES set up, and an API that `jmail-email` calls. The rest is proposed:

- **One more call there** takes the email and answers with the SES message ID. Only the function `send` may make it, and
  `ses-mail` refuses a sender outside its own domains.
- **If there is no clear answer,** nobody can tell whether the email went. So `jmail-email` reports `unknown`, and doesn't try
  again.
- **How a large email gets there** is settled with the step, as a Lambda takes at most 6 MB in a request.
