# Cold start: the target, and the first measurement

**The target: the slowest of five calls at once, all to new instances, takes under 3 seconds.** It was
1 second, which no memory size met, and which is stricter than jmail needs. So the owner asked for a target that matches
what was measured (2026-12-30). Only the first call after a quiet spell is cold, and jmail-web draws its screens from what is on the device.

**`api` has 256 MB.** Its slowest cold call took 2.3 seconds, against 3.8 at 128 MB, for about 4% more a cold call.
Bigger sizes are faster, but cost more, and cost matters more here than another second.

**So that it can't creep up unnoticed,** a test after each deployment times the first call, and fails above 4 seconds:
the target, and a second for the network. If that fails, or gets close, run `make cold-start`, then fix the cause, or
decide on a new target here.

Both log in as [the test login](RDK-REQUIREMENTS.md#the-test-login), and get its token before anything is timed. The
measurement below is from before that, when a role signed the calls. Startup has also gained reads since then: the inbox, and
what the types registered. They run side by side, and nothing has timed them on their own.

**Measured again with the login and those reads (2026-12-30):** the slowest of 19 cold calls at 256 MB took 2,359 ms, and
the median was 1,826. One more call reached a warm instance, so that run gives no verdict on the target.

**And since startup also reads who the caller is** (2.4, 2026-12-30), side by side with the rest and with credentials of its
own: **the slowest of 20 cold calls took 2,383 ms, which meets the target.** The median was 2,142, about 300 more than in the
run before. One run can't say how much of that is the new read.

**And since `api` can also read files** (4.1, so its program has the S3 client in it), on rdk v0.5.14, 2026-12-31:
**the slowest of 20 cold calls took 2,288 ms, which meets the target.** The median was 1,906, so the bigger program hasn't made
startup slower by more than one run differs from the next. The function used 100 MB at most.

**And since startup also counts the threads in each place** (10.4), on rdk v0.5.15, 2026-12-31: **the slowest of 20 cold calls
took 2,500 ms, which meets the target.** The median was 1,984. The function used 103 MB at most.

**And since startup also gives the account's own labels** (5.5, part 1), on rdk v0.5.15, 2026-12-31: **the slowest of 20 cold
calls took 2,529 ms, which meets the target.** The median was 2,289, about 300 more than in the run before. One run can't say
how much of that is the new read. The function used 104 MB at most.

**And since `api` can search** (6.6, so its program has the client of the embedding model in it), 2027-01-02: **the slowest of 20
cold calls took 2,569 ms, which meets the target.** The median was 2,415, about 130 more than in the run before. Other steps came
in between, and one run can't say how much is from which. The function used 109 MB at most.

## The first measurement (2026-12-30)

Measured with `make cold-start MEMORY="128 256 512 1024 1769" ROUNDS=4`, in `test`: `GET /v1/startup`, on made-up
rows, with tracing on as rdk sets it up. Each size had four rounds of five calls. All 100 calls were cold.

| Memory, MB | Median, ms | Slowest, ms | Median init, ms | Median duration, ms | Cost of a cold call |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 128 (then) | 3,510 | 3,829 | 493 | 2,818 | 1 |
| 256 | 1,963 | 2,254 | 475 | 1,273 | 1.04 |
| 512 | 1,285 | 1,501 | 474 | 629 | 1.30 |
| 1,024 | 1,042 | 1,120 | 499 | 356 | 2.01 |
| 1,769 | 938 | 1,135 | 485 | 256 | 3.10 |

The times are the API's own `responseLatency`, taken in Sydney. They leave out the network between the client and
the API, so a client waits a little longer. The function never used more than 103 MB: more memory helps
because it brings more CPU. The cost is memory multiplied by the time that AWS bills, against 128 MB.

## Where the time goes at 1,769 MB

Medians of 20 traces from X-Ray. They don't add up to the median latency exactly.

| Part | ms | Notes |
| --- | ---: | --- |
| AWS makes the instance | 201 | Not ours to change |
| Init | 487 | The same at every size. The tracing layer (the OpenTelemetry collector) starts in it, and so does our program |
| Our calls | 134 | Finding the caller's accounts 92, with the first connection to DynamoDB. The limited credentials 21. The account's row 17 |
| After our code is done | 122 | Probably sending the traces, as the reply waits for that. Not proven |

So the limited credentials cost little. Tracing is the likely main cost, in init and at the end, but **how much of
init is the layer's isn't measured**: nothing has run without it.
