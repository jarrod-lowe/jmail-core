# A worked example of rules

**It is in [`spikes/rules/`](../../../spikes/rules/README.md), where it really runs,** so there is one copy and it
can't go out of date. It is all invented mail.

| | |
| --- | --- |
| [starting.txt](../../../spikes/rules/rules/starting.txt), [after.txt](../../../spikes/rules/rules/after.txt) | The starting rules for a message that arrives, and those that run after everything |
| [yours.txt](../../../spikes/rules/rules/yours.txt) | A realistic set to put above "Join": a clinic, family, backups, builds, orders, a bill, login codes, newsletters |
| [walks.py](../../../spikes/rules/rulespike/walks.py) | What happens to some mail. `make demo` shows it as tables |
| [What broke](../../../spikes/rules/README.md#what-broke-and-what-changed) | And what changed because of it |

One pair of rules, less their labels and summaries, to show the style. They share a thread because both use `build`,
and the second clears up after the first:

```text
rule build-failed "Build failed"
  | One thread for each branch, with one next step however often it fails.
  run message message=trigger.message
  if message.from is "builds@ci.example"
  run build message=trigger.message
  if build.result is "failed"
  joinThread thread=build.thread
  tagThread value=build.branch
  moveThread place=now
  addMessage type=next-step text="Fix the build"

rule build-passed "Build passed"
  | The other half of "Build failed": it finds the same thread, and clears it away.
  run message message=trigger.message
  if message.from is "builds@ci.example"
  run build message=trigger.message
  if build.result is "passed"
  joinThread thread=build.thread
  tagThread value=build.branch
  finishMessages rule=build-failed
  setMessage read=true
  run thread thread=build.thread
  if thread.hasOpen is false
  moveThread place=archive
```

This text is [only for reading](RULES.md#how-rules-are-shown-here). A rule is JSON.
