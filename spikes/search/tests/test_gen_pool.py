"""Known-item targets: each style walks the first run's pool, then draws
more targets until it has its quota or reaches its cap, saving as it goes."""

import dataclasses
import json

import pytest

from searchspike import chain, evaluate, lineage
from searchspike.metadata import indexed_view
from searchspike.pipeline import _seed_for
from searchspike.report import render_report, stage1_verdict
from searchspike.requirements import missing_measurements
from searchspike.sampling import stratified_sample
from tests import world
from tests.test_deadline_loops import AfterChecks


class Gen:
    """generate_known_item's stand-in. It makes the model calls the real one
    would, under the real cache keys, one attempt at a time until
    `accept(style, key, attempt)` says yes or the attempts run out."""

    def __init__(self, accept=lambda style, key: False):
        self.accept = accept
        self.tried = []  # (style, target key), one per call

    def __call__(self, llm, t, style, nb, rare, v, max_attempts=2):
        if not isinstance(llm, evaluate._CachedOnly):  # the replay of saved replies
            self.tried.append((style, t["key"]))
        for attempt in range(1, max_attempts + 1):
            key = f"ki:{t['key']}:{style}:{attempt}"
            llm.complete(key, cache_key=key)
            if self._ok(style, t["key"], attempt):
                return {
                    "style": style,
                    "target": t["key"],
                    "query": "q",
                    "filters": {},
                    "attempts": attempt,
                    "rejections": attempt - 1,
                    "reasons": [],
                }
        return None

    def _ok(self, style, key, attempt):
        try:
            return self.accept(style, key, attempt)
        except TypeError:
            return self.accept(style, key)

    def keys(self, style):
        return [k for s, k in self.tried if s == style]


class CountingBedrock(world.FakeBedrock):
    def __init__(self):
        self.calls = 0
        self.prompts = []

    def invoke_model(self, **kw):
        self.calls += 1
        self.prompts.append(json.loads(kw["body"])["messages"][0]["content"])
        return super().invoke_model(**kw)


def setup(monkeypatch, gen, max_tried=1000):
    ctx = world.make(monkeypatch)
    ctx.cfg = dataclasses.replace(ctx.cfg, gen_max_tried=max_tried)
    ctx._clients["bedrock-runtime"] = bedrock = CountingBedrock()
    monkeypatch.setattr(evaluate, "generate_known_item", gen)
    return ctx, bedrock


def recs(ctx):
    corpus = lineage.untracked(ctx.store, "corpus")
    return [indexed_view(r) for r in evaluate.iter_records(corpus, "jmap")]


def first_pool(ctx, style, per_style, exclude=()):
    """Today's pool: what stage 1's replies so far were generated from."""
    pool = stratified_sample(
        recs(ctx), per_style * 4, seed=_seed_for(ctx.cfg.seed, style), exclude=set(exclude)
    )
    return [r["key"] for r in pool]


def generate(ctx, styles, per_style):
    evaluate._generate(ctx, "stage1", "jmap", "personal-queries", styles, per_style)
    return evaluate.read(ctx, "stage1", "personal-queries", world.H55)


def test_first_pool_is_todays_then_the_pool_grows(monkeypatch):
    gen = Gen()  # every target rejected
    ctx, _ = setup(monkeypatch, gen)
    generate(ctx, ["meaning"], 2)
    tried = gen.keys("meaning")
    assert tried[:8] == first_pool(ctx, "meaning", 2)
    eligible = stratified_sample(recs(ctx), 10**6, seed=0)
    assert len(tried) == len(set(tried)) == len(eligible)  # drawn until none are left


def test_later_styles_first_pools_exclude_only_earlier_first_pool_acceptances(monkeypatch):
    # Meaning accepts only targets from beyond its first pool; sender's first
    # pool must still be today's, which excluded nothing meaning accepted.
    holder = {}
    gen = Gen(accept=lambda style, key: style == "meaning" and key not in holder["first"])
    ctx, _ = setup(monkeypatch, gen)
    holder["first"] = set(first_pool(ctx, "meaning", 2))
    out = generate(ctx, ["meaning", "sender"], 2)
    assert gen.keys("sender")[:8] == first_pool(ctx, "sender", 2)
    assert len([q for q in out["items"] if q["style"] == "meaning"]) == 2


def old_walk(ctx, gen, styles, per_style):
    """Stage 1's first run, as the code had it: four attempts, and each
    style's pool excluding the targets earlier styles took."""
    llm = evaluate.llm_for(ctx, "stage1")
    used, pools = set(), {}
    for style in styles:
        pool = first_pool(ctx, style, per_style, exclude=used)
        pools[style] = pool
        took = 0
        for key in pool:
            if took >= per_style:
                break
            if gen(llm, {"key": key}, style, [], set(), None, max_attempts=4):
                used.add(key)
                took += 1
    return pools


def test_the_first_runs_pools_and_replies_are_reused(monkeypatch):
    def accept(style, key, attempt):
        i = int(key.split(":")[1])
        if style == "keyword":
            return True
        if style == "paraphrase":  # only ever at attempt 3: never under the new rule
            return attempt == 3 and i % 2 == 0
        return attempt == 2 and i % 4 == 0

    styles = ["keyword", "paraphrase", "meaning"]
    gen = Gen(accept)
    ctx, bedrock = setup(monkeypatch, gen)
    old = old_walk(ctx, gen, styles, 2)
    paid = {p for p in bedrock.prompts}
    old_meaning = gen.keys("meaning")
    gen.tried.clear()
    generate(ctx, styles, 2)
    for style in styles:
        pool = set(old[style])
        walked = [k for k in gen.keys(style) if k in pool]
        assert walked == [k for k in old[style] if k in set(walked)]  # today's order
        assert gen.keys(style)[: len(walked)] == walked  # walked first
    again = [p for p in bedrock.prompts[len(paid) :] if p in paid]
    assert again == []  # no reply paid for twice
    # Meaning's first pool is the old run's, so it starts with the old run's
    # targets: their replies are reused, not paid for again.
    assert gen.keys("meaning")[: len(old_meaning)] == old_meaning


def test_the_per_style_cap_stops_the_style_and_records_its_selection(monkeypatch):
    gen = Gen()
    ctx, _ = setup(monkeypatch, gen, max_tried=5)
    out = generate(ctx, ["meaning"], 2)
    assert len(gen.keys("meaning")) == 5
    assert out["items"] == []
    stats = out["selection"][-1]["styles"]["meaning"]
    assert stats == {
        "tried": 5,
        "accepted": 0,
        "rejected": 5,
        "rate": 0.0,
        "attempts": 2,
        "capped": True,
    }


def test_a_capped_style_short_of_its_quota_is_not_measured(monkeypatch):
    monkeypatch.setitem(evaluate.PER_STYLE, "stage1", 2)
    gen = Gen(accept=lambda style, key: style != "meaning")
    ctx, _ = setup(monkeypatch, gen, max_tried=3)
    evaluate.gen_queries(ctx, "stage1")
    evaluate.bench(ctx, "stage1")
    s = evaluate.summary(ctx, "stage1")
    gaps = missing_measurements(s, final=False)
    assert any("M4 meaning style" in g for g in gaps["m4.styles.meaning"])
    assert "m4.styles.keyword" not in gaps
    sel = s["selection"]["personal-queries"]["meaning"]
    assert (sel["tried"], sel["accepted"], sel["capped"]) == (3, 0, True)


def test_a_cut_run_resumes_mid_style_without_repeating_calls(monkeypatch):
    def accept(style, key):
        return int(key.split(":")[1]) % 3 == 0

    ref_gen = Gen(accept)
    ref, ref_bedrock = setup(monkeypatch, ref_gen)
    want = generate(ref, ["keyword", "meaning"], 3)

    gen = Gen(accept)
    ctx, bedrock = setup(monkeypatch, gen)
    work = chain.Work()
    keyword_calls = sum(1 if accept(s, k) else 2 for s, k in ref_gen.tried if s == "keyword")
    with (
        chain.working_to(AfterChecks(keyword_calls + 3)),
        chain.counting(work),
        pytest.raises(chain.Deadline),
    ):
        generate(ctx, ["keyword", "meaning"], 3)
    assert "meaning" in {s for s, _ in gen.tried}  # cut in the second style
    assert work.advanced  # the no-progress guard sees it
    assert evaluate.read(ctx, "stage1", "personal-queries", world.H55) is None
    got = generate(ctx, ["keyword", "meaning"], 3)
    assert bedrock.calls == ref_bedrock.calls  # no model call made twice
    assert len(gen.tried) == len(ref_gen.tried) + 1  # only the cut target is retried
    assert [q["target"] for q in got["items"]] == [q["target"] for q in want["items"]]
    assert got["selection"] == want["selection"]


def test_saved_targets_alone_are_progress(monkeypatch):
    # No model call (every reply cached, say), no query accepted: the targets
    # tried, saved as they go, are still progress to the chain.
    tried = []

    def gen(llm, t, style, nb, rare, v, max_attempts=2):
        if isinstance(llm, evaluate._CachedOnly):
            raise evaluate.NotCached("none saved")
        if len(tried) == 2:
            raise chain.Deadline("cut")
        tried.append(t["key"])
        return None

    ctx, _ = setup(monkeypatch, gen)
    work = chain.Work()
    with chain.counting(work), pytest.raises(chain.Deadline):
        generate(ctx, ["meaning"], 2)
    assert "gen-wip-personal-queries" in work.first
    assert work.saved == 3  # the first pools, then each target


def test_saved_work_of_another_model_is_not_resumed(monkeypatch):
    gen = Gen()
    ctx, _ = setup(monkeypatch, gen)
    with chain.working_to(AfterChecks(4)), pytest.raises(chain.Deadline):
        generate(ctx, ["meaning"], 2)
    tried = len(gen.tried)
    ctx.cfg = dataclasses.replace(ctx.cfg, llm=world.H45, llm_model_id="au.other")
    generate(ctx, ["meaning"], 2)
    assert gen.keys("meaning")[tried : tried + 8] == first_pool(ctx, "meaning", 2)


def test_report_shows_target_selection():
    s = {
        "selection": {
            "personal-queries": {
                "meaning": {
                    "tried": 120,
                    "accepted": 50,
                    "rejected": 70,
                    "rate": 50 / 120,
                    "attempts": 2,
                    "capped": False,
                }
            }
        }
    }
    md = render_report("stage1", s, stage1_verdict(s))
    assert "| personal-queries | meaning | 120 | 50 | 70 | 41.7% |" in md
    assert "favour messages that are easy to paraphrase" in md
