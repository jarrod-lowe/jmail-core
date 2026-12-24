"""Stage 1's paid work stays valid and free: everything its deep, rerank and
grade-top steps save, and its report, is byte for byte what the code made before
those steps covered Enron queries. Stage 1 has none."""

import hashlib
import time

import pytest

from searchspike import evaluate
from tests import world
from tests.test_evaluate import save
from tests.test_gradetop import ALL
from tests.test_judgetop import _m4, _put

H55 = world.H55
STEPS = ("deep", "judge-top", "rerank", "grade-top", "grade-top-check", "report")

# Taken from the code before the change (784f77d), with time stopped. If one of
# these fails, stage 1's saved work would be stale, or paid for again.
PINNED = {
    "deep-runs": "eb3e55647f14d2f560170b6abcd215f3",
    "deep": "0545cdae1b53f69201fbb013ee3be6f9",
    "rerank": "93d4ce490f39bc175073fd5f6146543f",
    "grade-top": "ae79310a5d0df881ee29a166cfc421af",
    "grade-top-check": "b66ee6946efa0e917b9f68d523bc0cf2",
    "report": "a18cc8aa34961629a876fa75c9deb5fe",
    "report.md": "481a1075998da32e03c2f3d9600c2fa5",
    "rerank-cache/": "57550731c804d99f5b32e2bfaae14bf5",
    "rerank-cache/ values": "0b0f0f0cab6a4f6e010195c86be5a6bf",
    "llm-cache/": "32e4f1f3ffefdf991b3bdf15f7ddf95f",
    "llm-cache/ values": "42ab4e9fc3b2f1d5f5be6eca5eeabdd2",
    "sent to Oregon": "7dff372dd99885f1adcfdeec330f6dac",
}


def _stopped(monkeypatch):
    """Every measured time is 0, so what is saved is the same each run."""
    monkeypatch.setattr(time, "perf_counter", lambda: 0.0)
    monkeypatch.setattr(time, "time", lambda: 1_800_000_000.0)


def _sha(parts):
    return hashlib.sha256(b"\x00".join(parts)).hexdigest()[:32]


def _hashes(ctx):
    store = ctx.store
    names = ("deep-runs", "deep", "rerank", "grade-top", "grade-top-check", "report")
    out = {n: _sha([store.data[evaluate.artifact_key(ctx, "stage1", n)]]) for n in names}
    out["report.md"] = _sha([store.data[evaluate._res(ctx, "stage1", "report.md")]])
    for prefix in ("rerank-cache/", "llm-cache/"):  # the address of each saved answer
        out[prefix] = _sha([k.encode() for k in store.data if k.startswith(prefix)])
        out[f"{prefix} values"] = _sha([v for k, v in store.data.items() if k.startswith(prefix)])
    out["sent to Oregon"] = _sha([repr(b).encode() for b in _oregon(ctx).seen])
    return out


def _oregon(ctx):
    return ctx._clients[f"bedrock-runtime@{world.rerank.REGION}"]


@pytest.fixture
def ctx(monkeypatch):
    _stopped(monkeypatch)
    ctx = world.make(monkeypatch)
    _stage1(ctx)
    return ctx


def _stage1(ctx):
    """Every style, a lookup and filters included, through every step that costs money."""
    _put(ctx, ALL)
    save(ctx, "stage1", "m4", _m4(ctx), H55)
    world.run(ctx, "stage1", STEPS)


def test_everything_stage_1_saves_is_as_it_was(ctx):
    assert _hashes(ctx) == PINNED
