"""Bedrock's Converse API, with saved replies, a spending ledger and rate limits.

Before each attempt the ledger adds that attempt's worst case and saves it, so
calls in flight, retries and a crash all count towards the cap.
"""

from __future__ import annotations

import hashlib
import json
import re
import threading
import time
import uuid
from collections import Counter, deque
from collections.abc import Callable, Iterable
from concurrent.futures import FIRST_COMPLETED, ThreadPoolExecutor, wait
from typing import Any

from botocore.exceptions import BotoCoreError, ClientError

from .config import MODELS, Model
from .safety import SafeError
from .store import Store
from .threads import est_tokens

ATTEMPTS = 6
OVERHEAD_TOKENS = 500  # what a chat template may add
# It may have run, whatever the status, so it is charged and tried again.
UNSURE = {"ModelTimeoutException", "ModelErrorException"}
THROTTLED = {"ThrottlingException", "TooManyRequestsException", "Throttling"}
_THINKING = re.compile(r"<think>.*?(</think>|$)", re.S)
_LABEL = re.compile(r"^\W*(?:updated )?summary\W*:[*_\s]*", re.I)


class CapReached(SafeError):
    pass


class ModelError(SafeError):
    """A call that failed for good: the model and AWS's error code, no message."""

    def __init__(self, model: str, code: str) -> None:
        code = code if re.fullmatch(r"[A-Za-z0-9]{1,60}", code) else "unknown error"
        super().__init__(f"{model} {code}")


def worst_usd(model: Model, system: str, user: str, max_out: int) -> float:
    """The most a call can cost: no tokenizer here makes more tokens than bytes."""
    tokens = len((system + user).encode()) + OVERHEAD_TOKENS
    return (tokens * model.price_in + max_out * model.price_out) / 1e6


class Ledger:
    KEY = "ledger.json"

    def __init__(self, store: Store, cap: float) -> None:
        self.store, self.cap = store, cap
        self.data = store.get_json(self.KEY) or {
            "usd": 0.0,
            "calls": 0,
            "retries": 0,
            "open": {},
            "by_step": {},
            "by_model": {},
        }
        # Calls open when an earlier run died may have been billed: they stay charged.
        self.data["usd"] += sum(self.data["open"].values())
        self.data["open"] = {}
        self.changed = threading.Condition()

    @property
    def spent(self) -> float:
        return self.data["usd"] + sum(self.data["open"].values())

    def reserve(self, usd: float, retry: bool) -> str:
        with self.changed:
            while self.spent + usd > self.cap:
                if not self.data["open"]:  # nothing in flight could give any back
                    raise CapReached(
                        f"${self.spent:.2f} is spent, and the next call could pass the "
                        f"${self.cap:.2f} cap"
                    )
                self.changed.wait()
            ref = uuid.uuid4().hex[:8]
            self.data["open"][ref] = usd
            self.data["calls"] += 1
            self.data["retries"] += retry
            try:
                self.store.put_json(self.KEY, self.data)
            except BaseException:  # nothing will be sent, and nobody else would settle it
                del self.data["open"][ref]
                self.data["calls"] -= 1
                self.data["retries"] -= retry
                self.changed.notify_all()
                raise
            return ref

    def settle(self, ref: str, usd: float | None, step: str, model: str) -> None:
        """Replace a reservation by the real cost, or keep it if that isn't known."""
        with self.changed:
            worst = self.data["open"].pop(ref)
            usd = worst if usd is None else usd
            self.data["usd"] += usd
            for name, key in (("by_step", step), ("by_model", model)):
                self.data[name][key] = self.data[name].get(key, 0.0) + usd
            self.changed.notify_all()
            self.store.put_json(self.KEY, self.data)


class Limiter:
    """At most this many requests and tokens in any minute."""

    def __init__(
        self,
        rpm: int,
        tpm: int,
        now: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        self.rpm, self.tpm, self.now, self.sleep = rpm, tpm, now, sleep
        self.events: deque[tuple[float, int]] = deque()
        self.lock = threading.Lock()

    def acquire(self, tokens: int) -> None:
        with self.lock:  # held while it sleeps: every other caller must wait too
            while True:
                while self.events and self.events[0][0] <= self.now() - 60:
                    self.events.popleft()
                used = sum(t for _, t in self.events)
                fits = len(self.events) < self.rpm and used + tokens <= self.tpm
                if fits or not self.events:
                    break
                self.sleep(max(self.events[0][0] + 60 - self.now(), 0.01))
            self.events.append((self.now(), tokens))


def tidy(text: str) -> str:
    """The small format fixes: no reasoning, label, or quotes around it all."""
    text = _LABEL.sub("", _THINKING.sub("", text).strip()).strip()
    if len(text) > 1 and text[0] in '"“' and text[-1] in '"”':
        text = text[1:-1]
    return text.strip()


class Caller:
    def __init__(
        self,
        client: Any,
        ledger: Ledger,
        saved: Store,
        limits: dict[str, Limiter] | None = None,
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        self.client, self.ledger, self.saved, self.sleep = client, ledger, saved, sleep
        # 80% of each quota, as our count of tokens is an estimate.
        self.limits = limits or {
            m.id: Limiter(int(m.rpm * 0.8), int(m.tpm * 0.8)) for m in MODELS.values()
        }

    @staticmethod
    def key(model: Model, system: str, user: str, max_out: int) -> str:
        parts = json.dumps([model.id, model.extra, system, user, max_out], sort_keys=True)
        return f"replies/{hashlib.sha256(parts.encode()).hexdigest()[:32]}.json"

    def ask(self, model: Model, system: str, user: str, max_out: int, step: str) -> dict[str, Any]:
        """The saved reply if there is one; otherwise a call, saved."""
        key = self.key(model, system, user, max_out)
        if found := self.saved.get_json(key):
            return found
        reply = self._send(model, system, user, max_out, step)
        self.saved.put_json(key, reply)
        return reply

    def _send(self, model: Model, system: str, user: str, max_out: int, step: str) -> dict:
        request: dict[str, Any] = {
            "modelId": model.id,
            "system": [{"text": system}],
            "messages": [{"role": "user", "content": [{"text": user}]}],
            "inferenceConfig": {"maxTokens": max_out, "temperature": 0},
        }
        if model.extra:
            request["additionalModelRequestFields"] = model.extra
        worst = worst_usd(model, system, user, max_out)
        last = ""
        for attempt in range(ATTEMPTS):
            if attempt:
                self.sleep(min(2**attempt, 30))
            self.limits[model.id].acquire(est_tokens(system + user) + max_out)
            ref = self.ledger.reserve(worst, retry=attempt > 0)
            started = time.monotonic()
            try:
                out = self.client.converse(**request)
            except ClientError as exc:
                last = str(exc.response.get("Error", {}).get("Code", ""))
                status = exc.response.get("ResponseMetadata", {}).get("HTTPStatusCode", 0)
                busy = last in THROTTLED or status == 429
                unsure = last in UNSURE or status == 408
                refused = busy or (400 <= status < 500 and not unsure)  # never ran: free
                self.ledger.settle(ref, 0.0 if refused else None, step, model.key)
                if refused and not busy:
                    raise ModelError(model.key, last) from None
            except BotoCoreError as exc:  # a timeout or lost connection: it may have run
                self.ledger.settle(ref, None, step, model.key)
                last = type(exc).__name__
            except Exception:
                self.ledger.settle(ref, None, step, model.key)
                raise
            else:
                try:
                    usd = self._usd(out, model)
                except Exception:  # an answer we can't read may still be billed
                    self.ledger.settle(ref, None, step, model.key)
                    raise
                self.ledger.settle(ref, usd, step, model.key)
                return self._read(out, time.monotonic() - started)
        raise ModelError(model.key, last)

    @staticmethod
    def _usd(out: Any, model: Model) -> float | None:
        usage = out.get("usage") or {}
        tin, tout = usage.get("inputTokens"), usage.get("outputTokens")
        if tin is None or tout is None:
            return None
        return (tin * model.price_in + tout * model.price_out) / 1e6

    @staticmethod
    def _read(out: Any, seconds: float) -> dict:
        usage = out.get("usage") or {}
        parts = out.get("output", {}).get("message", {}).get("content", [])
        text = "".join(p.get("text", "") for p in parts)
        return {
            "text": tidy(text),
            "in": usage.get("inputTokens") or 0,
            "out": usage.get("outputTokens") or 0,
            "seconds": round(seconds, 2),
            "cut": out.get("stopReason") == "max_tokens",
            "reasoned": "<think>" in text or any("reasoningContent" in p for p in parts),
        }


Job = tuple[str, Callable[[], Any]]


def run_jobs(jobs: Iterable[Job], workers: int) -> dict[str, Any]:
    """Run them all, a few at a time. A model's own error fails that job only;
    anything else (the cap, above all) stops the run once calls in flight end."""
    failed: Counter[str] = Counter()
    done = 0
    stop: BaseException | None = None
    pool = ThreadPoolExecutor(workers)
    waiting = {pool.submit(fn) for _, fn in jobs}
    try:
        while waiting and not stop:
            finished, waiting = wait(waiting, return_when=FIRST_COMPLETED)
            for f in finished:
                exc = f.exception()
                if exc is None:
                    done += 1
                elif isinstance(exc, ModelError):
                    failed[str(exc)] += 1
                else:
                    stop = stop or exc
    finally:
        pool.shutdown(wait=True, cancel_futures=True)
    if stop:
        raise stop
    return {"done": done, "failed": dict(failed)}
