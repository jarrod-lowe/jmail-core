# A worked example of rules

**It is in [`spikes/rules/`](../../../spikes/rules/README.md), where it really runs,** so there is one copy and it
can't go out of date. It is all invented mail.

| | |
| --- | --- |
| [first.txt](../../../spikes/rules/rules/first.txt), [last.txt](../../../spikes/rules/rules/last.txt) | The built-in rules |
| [yours.txt](../../../spikes/rules/rules/yours.txt) | A realistic set: a clinic, family, backups, builds, orders, a bill, login codes, newsletters |
| [walks.py](../../../spikes/rules/rulespike/walks.py) | What happens to some mail. `make demo` shows it as tables |
| [What broke](../../../spikes/rules/README.md#what-broke-and-what-changed) | And what changed because of it |

**One difference:** the spike keeps groups apart, as `contacts.groups contains group:gr_orders`. The design makes [a
group a label](ORGANISING.md#contacts), as `contacts.labels contains label:lb_orders`.

One pair of rules, less their labels and summaries, to show the style. They share a thread because both use `build`,
and the second clears up after the first:

```text
rule build-failed "Build failed"
  | One thread for each branch, with one next step however often it fails.
  run message
  if message.from is "builds@ci.example"
  run build
  if build.result is "failed"
  joinThread to=build.thread
  tagThread with=build.branch
  moveThread to=place:now
  addMessage with=type:next-step text="Fix the build"
  stop

rule build-passed "Build passed"
  | The other half of "Build failed": it finds the same thread, and clears it away.
  run message
  if message.from is "builds@ci.example"
  run build
  if build.result is "passed"
  joinThread to=build.thread
  tagThread with=build.branch
  finishNextSteps with=rule:build-failed
  moveThread to=place:archive wholeThread=true
  setMessage read=true
  stop
```

The grammar is in [RULES.md](RULES.md).
