"""Claude on Bedrock through an `au.` inference profile, with a spend cap.

The preset (config.LLM_PRESETS) gives the profile, prices, cap and effort;
an empty effort sends no output_config (Haiku 4.5 rejects it). Thinking is
never sent.

Every reply is saved under its cache key as it arrives, so a rerun doesn't pay
twice. The ledger (tokens and dollars per stage) lives in the store too.
"""

from __future__ import annotations

import hashlib
import json
import re
from typing import Any

from . import chain
from .aws import call
from .config import LLM_MAX_TOKENS


class BudgetExceeded(RuntimeError):
    pass


def parse_json_reply(text: str) -> Any:
    fenced = re.search(r"```(?:json)?\s*(.*?)```", text, re.S)
    candidates = [fenced.group(1)] if fenced else []
    candidates.append(text)
    decoder = json.JSONDecoder()
    for cand in candidates:
        for i, ch in enumerate(cand):
            if ch in "{[":
                try:
                    value, _ = decoder.raw_decode(cand[i:])
                    return value
                except json.JSONDecodeError:
                    continue
    raise ValueError("no JSON object in reply")


class Llm:
    def __init__(
        self,
        client: Any,
        model_id: str,
        store: Any,
        ledger: str,
        price_in: float,
        price_out: float,
        cap_usd: float,
        effort: str = "low",
        max_tokens: int = LLM_MAX_TOKENS,
        cache_prefix: str = "llm-cache/",
    ) -> None:
        self.client = client
        self.model_id = model_id
        self.store = store
        self.ledger_key = ledger
        self.price_in = price_in / 1e6
        self.price_out = price_out / 1e6
        self.cap = cap_usd
        self.effort = effort
        self.max_tokens = max_tokens
        self.cache_prefix = cache_prefix
        self.ledger = (
            store.get_json(ledger)
            if store.exists(ledger)
            else {"calls": 0, "input_tokens": 0, "output_tokens": 0, "usd": 0.0}
        )

    @property
    def spent_usd(self) -> float:
        return self.ledger["usd"]

    def _cache_key(self, key: str) -> str:
        digest = hashlib.sha256(f"{self.model_id}|{key}".encode()).hexdigest()[:32]
        return f"{self.cache_prefix}{digest}.json"

    def cached(self, cache_key: str) -> str | None:
        """The saved reply under `cache_key`, if there is one; never a call."""
        ck = self._cache_key(cache_key)
        return self.store.get_json(ck)["text"] if self.store.exists(ck) else None

    def complete(self, prompt: str, cache_key: str, system: str | None = None) -> str:
        ck = self._cache_key(cache_key)
        if self.store.exists(ck):
            return self.store.get_json(ck)["text"]
        chain.check("a model call")  # replies so far are saved: the next build reuses them
        calls = self.ledger["calls"]
        projected = self.ledger["usd"] / calls if calls else 0.0
        if self.ledger["usd"] + projected > self.cap:
            raise BudgetExceeded(
                f"model spend ${self.ledger['usd']:.2f} would pass the ${self.cap:.2f} cap"
            )
        body: dict[str, Any] = {
            "anthropic_version": "bedrock-2023-05-31",
            "max_tokens": self.max_tokens,
            "messages": [{"role": "user", "content": prompt}],
        }
        if system:
            body["system"] = system
        if self.effort:
            body["output_config"] = {"effort": self.effort}
        resp = call(
            "Claude InvokeModel",
            self.client.invoke_model,
            modelId=self.model_id,
            body=json.dumps(body),
            contentType="application/json",
            accept="application/json",
        )
        out = json.loads(resp["body"].read())
        text = "".join(b.get("text", "") for b in out.get("content", []) if b.get("type") == "text")
        usage = out.get("usage", {})
        tin, tout = usage.get("input_tokens", 0), usage.get("output_tokens", 0)
        self.ledger["calls"] += 1
        self.ledger["input_tokens"] += tin
        self.ledger["output_tokens"] += tout
        usd = tin * self.price_in + tout * self.price_out
        self.ledger["usd"] += usd
        by_model = self.ledger.setdefault("by_model", {})
        by_model[self.model_id] = by_model.get(self.model_id, 0.0) + usd
        if out.get("stop_reason") == "max_tokens":  # cut off: counted, never hidden
            self.ledger["truncated"] = self.ledger.get("truncated", 0) + 1
        self.store.put_json(ck, {"text": text})
        self.store.put_json(self.ledger_key, self.ledger)
        return text
