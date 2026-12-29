# Joins what tools/cold-start saw of its calls to what AWS logged about them.
#
# $calls has a line for each call. The input is what `aws logs filter-log-events` gives for the
# API's log and the function's. The output has complete (whether every line has arrived), raw (the
# calls and the function's reports) and table (Markdown). It keeps no more of the logs than
# that, as they also have who called, and from where.

def median: sort | if length == 0 then null else (.[(length - 1) / 2 | floor] + .[length / 2 | floor]) / 2 end;
def shown: if . == null then "?" else round | tostring end;
def rounds: "\(.) round\(if . == 1 then "" else "s" end)";

[inputs.events[].message | fromjson? | objects] as $lines

# The API's line for each call, by the call's id. Its time is when the request came, in whole seconds.
| (reduce ($lines[] | select(.responseLatency != null)) as $l ({}; .[$l.requestId] = {
    responseLatencyMs: ($l.responseLatency | tonumber? // null),
    at: ($l.time | strptime("%d/%b/%Y:%H:%M:%S +0000") | mktime)
  })) as $api
| [$calls[] | . + ($api[.requestId // ""] // {responseLatencyMs: null, at: null})] as $calls

# The function's reports have no id of a call. A report belongs to the last round with its memory
# that began before it. Both times are AWS's, so the clock here doesn't matter. A round with a
# call that isn't logged yet has no beginning, as null is the least.
| [$calls | group_by([.memoryMB, .round])[] | {memoryMB: .[0].memoryMB, round: .[0].round, calls: length, at: (map(.at) | min)}] as $begun
| [$lines[] | select(.type == "platform.report") | . as $l | .record.metrics as $m
    | ($l.time | sub("\\.[0-9]+Z$"; "Z") | fromdate) as $at
    | ([$begun[] | select(.memoryMB == $m.memorySizeMB and .at != null and .at <= $at)] | max_by(.at)) as $round
    | select($round)
    | {
        kind: "report", memoryMB: $m.memorySizeMB, round: $round.round, cold: ($m.initDurationMs != null),
        initMs: $m.initDurationMs, durationMs: $m.durationMs, maxMemoryUsedMB: $m.maxMemoryUsedMB,
        traced: ($l.record.tracing.value // "" | contains("Sampled=1"))
      }] as $reports
| [$begun[] | . as $b | . + {reports: [$reports[] | select(.memoryMB == $b.memoryMB and .round == $b.round)]}] as $rounds
| ($calls | map(.clientMs)) as $client

| {
    complete: (all($calls[]; .responseLatencyMs != null) and all($rounds[]; (.reports | length) >= .calls)),
    raw: ([$calls[] | del(.at)] + $reports),
    table: ([
      "| Memory, MB | Rounds | Cold calls | Median latency, ms | Slowest latency, ms | Median init, ms | Median duration, ms | Max memory used, MB | Slowest under 1,000 ms |",
      "| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |",
      ($rounds | group_by(.memoryMB)[]
        | .[0].memoryMB as $memory
        | [$calls[] | select(.memoryMB == $memory) | .responseLatencyMs] as $latency
        | [.[].reports[]] as $r
        | ([.[] | select((.reports | length) > .calls)] | length) as $others
        | ([.[] | select(any(.reports[]; .cold | not))] | length) as $warm
        | "| \($memory) | \(length) | \([$r[] | select(.cold)] | length) of \($latency | length)"
          + " | \($latency | map(numbers) | median | shown) | \($latency | max | shown)"
          + " | \([$r[] | .initMs | numbers] | median | shown) | \([$r[].durationMs] | median | shown)"
          + " | \([$r[].maxMemoryUsedMB] | max | shown) | "
          + (if ($latency | max) != null and ($latency | max) >= 1000 then "fail"
             elif any($latency[]; . == null) or any(.[]; (.reports | length) < .calls) then "no result: log lines are missing"
             elif $others > 0 then "no result: \($others | rounds) with calls of others"
             elif $warm > 0 then "no result: \($warm | rounds) not all cold"
             else "pass" end)
          + " |"),
      "",
      "Latency is the API's own `responseLatency`, measured in Sydney, and it is what counts. A call is cold if the function's report has an init time. \([$reports[] | select(.traced)] | length) of \($reports | length) reports were traced.",
      "",
      "For information only: the client waited a median of \($client | median | shown) ms, and \($client | max | shown) ms at most. That includes connecting, and the distance to where this ran."
    ] | join("\n"))
  }
