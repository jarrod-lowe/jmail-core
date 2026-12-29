# Cold start: the first measurement

**No memory size met the mark (2026-12-30).** The mark is that the slowest of five calls at once, all to new
instances, takes under 1,000 ms. The best size, 1,769 MB, missed it by 135 ms. What to do about it is the owner's
decision, and isn't made yet.

Measured with `make cold-start MEMORY="128 256 512 1024 1769" ROUNDS=4`, in `test`: `GET /v1/startup`, on made-up
rows, with tracing on as rdk sets it up. Each size had four rounds of five calls. All 100 calls were cold.

| Memory, MB | Median, ms | Slowest, ms | Rounds under 1,000 ms | Median init, ms | Median duration, ms |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 128 (deployed) | 3,510 | 3,829 | 0 of 4 | 493 | 2,818 |
| 256 | 1,963 | 2,254 | 0 of 4 | 475 | 1,273 |
| 512 | 1,285 | 1,501 | 0 of 4 | 474 | 629 |
| 1,024 | 1,042 | 1,120 | 0 of 4 | 499 | 356 |
| 1,769 | 938 | 1,135 | 3 of 4 | 485 | 256 |

The times are the API's own `responseLatency`, taken in Sydney. They leave out the network between the client and
the API, so a client waits a little longer. The function never used more than 103 MB: more memory helps
because it brings more CPU.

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
