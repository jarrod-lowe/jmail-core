import threading

import pytest
from botocore.exceptions import ClientError, ReadTimeoutError

from summaryspike.bedrock import (
    Caller,
    CapReached,
    Ledger,
    Limiter,
    ModelError,
    run_jobs,
    worst_usd,
)
from summaryspike.config import CAP_USD, CONTESTANTS, JUDGE, MODELS
from summaryspike.store import MemoryStore

MICRO = MODELS["nova-micro"]


def reply(text="ok", tin=100, tout=5, **extra):
    return {
        "output": {"message": {"content": [{"text": text}]}},
        "usage": {"inputTokens": tin, "outputTokens": tout},
        "stopReason": "end_turn",
        **extra,
    }


def error(code, status=400):
    meta = {"HTTPStatusCode": status}
    return ClientError(
        {"Error": {"Code": code, "Message": "CANARY"}, "ResponseMetadata": meta}, "Converse"
    )


class Client:
    def __init__(self, *script):
        self.script, self.calls = list(script), []

    def converse(self, **kw):
        self.calls.append(kw)
        item = self.script.pop(0) if self.script else reply()
        if isinstance(item, Exception):
            raise item
        return item


def caller(client, cap=CAP_USD, store=None):
    store = store or MemoryStore()
    return Caller(client, Ledger(store, cap), store, sleep=lambda s: None)


def test_the_table():
    assert len(CONTESTANTS) == 6 and JUDGE.id.startswith("au.") and CAP_USD == 17
    assert all(m.id.startswith("au.") for m in MODELS.values() if "anthropic" in m.id)
    assert round(sum(MODELS[k].price_in for k in CONTESTANTS), 3) == 1.556
    assert round(sum(MODELS[k].price_out for k in CONTESTANTS), 3) == 8.053


def test_the_request():
    c = Client()
    caller(c).ask(MODELS["nemotron-super"], "sys", "user", 80, "whole")
    kw = c.calls[0]
    assert kw["inferenceConfig"] == {"maxTokens": 80, "temperature": 0}
    assert kw["additionalModelRequestFields"]  # reasoning off
    caller(c).ask(MICRO, "sys", "user", 80, "whole")
    assert "additionalModelRequestFields" not in c.calls[1]


def test_a_saved_reply_is_not_paid_for_twice():
    c, store = Client(), MemoryStore()
    caller(c, store=store).ask(MICRO, "s", "u", 80, "x")
    again = caller(c, store=store)
    assert again.ask(MICRO, "s", "u", 80, "x")["text"] == "ok" and len(c.calls) == 1
    assert again.ledger.data["calls"] == 1


def test_the_worst_case_is_checked_before_sending():
    c = Client()
    text = "字" * 1000  # a token for every byte is the most a model can use
    assert worst_usd(MICRO, "", text, 80) >= (3000 * MICRO.price_in + 80 * MICRO.price_out) / 1e6
    with pytest.raises(CapReached):
        caller(c, cap=0.0000001).ask(MICRO, "s", text, 80, "x")
    assert c.calls == []


def test_the_reservation_is_saved_before_the_call_and_a_crash_is_charged():
    store = MemoryStore()

    class Dies(Client):
        def converse(self, **kw):
            assert store.get_json("ledger.json")["open"]
            raise KeyboardInterrupt

    with pytest.raises(KeyboardInterrupt):
        caller(Dies(), store=store).ask(MICRO, "s", "u", 80, "x")
    assert Ledger(store, 17).spent == pytest.approx(worst_usd(MICRO, "s", "u", 80))


def test_retries_are_in_the_ledger():
    c = Client(error("ThrottlingException", 429), ReadTimeoutError(endpoint_url="x"), reply())
    k = caller(c)
    k.ask(MICRO, "s", "u", 80, "x")
    d = k.ledger.data
    assert d["calls"] == 3 and d["retries"] == 2
    # Refused calls are free; one that may have run is charged at its worst case.
    actual = (100 * MICRO.price_in + 5 * MICRO.price_out) / 1e6
    assert k.ledger.spent == pytest.approx(worst_usd(MICRO, "s", "u", 80) + actual)


def test_a_permanent_error_is_not_retried_and_hides_the_message():
    c = Client(error("ValidationException"))
    with pytest.raises(ModelError) as e:
        caller(c).ask(MICRO, "s", "u", 80, "x")
    assert "ValidationException" in str(e.value) and "CANARY" not in str(e.value)
    assert len(c.calls) == 1


def test_a_reply_with_no_usage_is_charged_at_its_worst():
    c = Client(reply(usage={}))
    k = caller(c)
    k.ask(MICRO, "s", "u", 80, "x")
    assert k.ledger.spent == pytest.approx(worst_usd(MICRO, "s", "u", 80))


def test_reasoning_and_wrappers_are_not_part_of_the_summary():
    parts = [{"reasoningContent": {"reasoningText": {"text": "hmm"}}}, {"text": ' Summary: "Hi." '}]
    r = reply()
    r["output"]["message"]["content"] = parts
    out = caller(Client(r)).ask(MICRO, "s", "u", 80, "x")
    assert out["text"] == "Hi." and out["reasoned"]


def test_concurrent_calls_never_pass_the_cap():
    worst = worst_usd(MICRO, "s", "u00", 80)
    k = caller(Client(), cap=worst * 3.5)
    lock, live, most = threading.Lock(), [0], [0]

    class Slow(Client):
        def converse(self, **kw):
            with lock:
                live[0] += 1
                most[0] = max(most[0], live[0])
                assert k.ledger.spent <= k.ledger.cap
            threading.Event().wait(0.002)
            with lock:
                live[0] -= 1
            return reply(tin=500, tout=80)

    k.client = Slow()
    jobs = [("j", lambda i=i: k.ask(MICRO, "s", f"u{i:02}", 80, "x")) for i in range(30)]
    with pytest.raises(CapReached):
        run_jobs(jobs, workers=8)
    assert k.ledger.spent <= k.ledger.cap and most[0] <= 3


def test_one_failed_job_does_not_stop_the_rest():
    done = []

    def bad():
        raise ModelError("nova-micro", "ValidationException")

    out = run_jobs([("nova-micro", bad), ("b", lambda: done.append(1))], workers=2)
    assert out == {"done": 1, "failed": {"nova-micro ValidationException": 1}} and done


def test_limiter_counts_tokens_and_requests():
    clock = [0.0]

    def sleep(s):
        clock[0] += s

    lim = Limiter(rpm=2, tpm=1000, now=lambda: clock[0], sleep=sleep)
    lim.acquire(10)
    lim.acquire(10)
    assert clock[0] == 0
    lim.acquire(10)
    assert clock[0] >= 60
    lim.acquire(900)
    lim.acquire(900)
    assert clock[0] >= 120
    lim.acquire(5000)  # bigger than the quota: goes alone, never hangs


@pytest.mark.parametrize(
    "exc",
    [error("ModelTimeoutException", 408), error("Whatever", 408), error("ModelTimeoutException")],
)
def test_a_model_that_timed_out_may_be_billed(exc):
    c = Client(exc, reply(tin=0, tout=0))
    k = caller(c)
    k.ask(MICRO, "s", "u", 80, "x")
    assert len(c.calls) == 2 and k.ledger.spent == pytest.approx(worst_usd(MICRO, "s", "u", 80))


class Flaky(MemoryStore):
    fail = False

    def put(self, key, data):
        if self.fail:
            raise OSError("CANARY")
        super().put(key, data)


def test_a_reservation_that_cannot_be_saved_is_released():
    store = Flaky()
    ledger = Ledger(store, cap=1.0)
    store.fail = True
    with pytest.raises(OSError):
        ledger.reserve(0.9, retry=True)
    assert ledger.spent == 0 and ledger.data["calls"] == ledger.data["retries"] == 0


def test_waiting_workers_go_on_when_a_reservation_cannot_be_saved():
    """One worker waits for room; the one holding it finishes while saving fails."""
    store = Flaky()
    ledger = Ledger(store, cap=1.0)
    held = ledger.reserve(0.6, retry=False)
    ended = []

    def wait_for_room():
        try:
            ledger.reserve(0.6, retry=False)
        except BaseException as exc:
            ended.append(type(exc))

    waiting = [threading.Thread(target=wait_for_room, daemon=True) for _ in range(3)]
    for t in waiting:
        t.start()
    threading.Event().wait(0.05)
    store.fail = True
    with pytest.raises(OSError):
        ledger.settle(held, 0.0, "x", "m")
    for t in waiting:
        t.join(5)
    assert ended == [OSError] * 3 and not ledger.data["open"]


@pytest.mark.parametrize("odd", ["text", reply(usage={"inputTokens": "x", "outputTokens": 1})])
def test_an_unreadable_reply_leaves_nothing_open(odd):
    k = caller(Client(odd))
    with pytest.raises((AttributeError, TypeError)):
        k.ask(MICRO, "s", "u", 80, "x")
    assert not k.ledger.data["open"]
    assert k.ledger.spent == pytest.approx(worst_usd(MICRO, "s", "u", 80))
