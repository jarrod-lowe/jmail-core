"""M3's rare words: chosen from what a person can see in an email (rarewords.py),
with the original sampler still measured beside them, and everything else in M3,
and every other artifact, left as it was. All text here is made up."""

import copy
import random
from types import SimpleNamespace

import pytest

from searchspike import chain, cli, evaluate, lineage, paths, rarewords
from searchspike.metadata import indexed_view
from searchspike.report import M3_MARKS, render_report, stage1_verdict
from tests import legacy_m3, synthcorpus, world
from tests.test_report import stage1_summary

H55 = world.H55


def ctx(seed=1):
    return SimpleNamespace(cfg=SimpleNamespace(seed=seed))


def rec(key, body, subject="hello there", set_="jmap"):
    return {"key": key, "set": set_, "subject": subject, "body": body}


def chosen(recs, n=50, exclude=(), seed=1):
    found = rarewords.cases(ctx(seed), recs, {"rare_word": n}, set(exclude), 30)
    return found.get("rare_word", [])


# --- which words count as visible ---


@pytest.mark.parametrize(
    "text",
    [
        "see https://example.com/a?zebrafinch=1 now",
        "see HTTPS://EXAMPLE.COM/zebrafinch/x now",
        "see www.example.com/zebrafinch now",
        "write to zebrafinch@example.com now",
        "write to jo.zebrafinch@example.com now",
        "write to jo@zebrafinch.example.com now",
        "code zebrafinch9 now",
        "code 9zebrafinch now",
        "file my_zebrafinch now",
        "file zebrafinch_my now",
        "zebrafinchő",  # cut at a letter outside a-z and à-ÿ
        "zebrafinch\u0301 now",  # cut at a combining accent
        "e\u0301zebrafinch now",
    ],
)
def test_fragments_of_urls_addresses_and_joined_tokens_are_not_words(text):
    assert not {w for w in rarewords.visible_words(text) if "finch" in w}


@pytest.mark.parametrize(
    "text",
    [
        "a zebrafinch sang",
        "Zebrafinch",
        "stop.Zebrafinch again",  # no space after a full stop
        "zebrafinch.com",  # a bare name, as a person sees it
        "l'zebrafinch",
        "zebrafinch's song",
        "zebrafinch’s song",
        "re:zebrafinch",
        "zebrafinch:",
        "blue-zebrafinch",
        "(zebrafinch)",
        "zebrafinch (https://example.com/zebrafinch1)",
        "zebrafinch\nhttps://example.com",
    ],
)
def test_words_beside_dots_apostrophes_colons_and_hyphens_stay(text):
    assert "zebrafinch" in rarewords.visible_words(text)


def test_accented_words_stay():
    assert "crèmebrûlée" in rarewords.visible_words("une crèmebrûlée.")


def test_a_long_run_without_an_address_is_quick():
    import time

    t = time.process_time()
    rarewords.visible_words("a" * 32_000 + " " + "a.b-" * 8_000)
    assert time.process_time() - t < 2


# --- the sampler ---


def test_words_are_over_four_letters_and_found_in_no_other_message():
    recs = [
        rec("jmap:a", "bird marmalade shared https://example.com/onlyurl"),
        rec("jmap:b", "shared"),
        # As before, any letter run elsewhere counts, inside a URL or a code too.
        rec("jmap:c", "shared https://example.com/marmalade_1"),
        rec("jmap:d", "xylophone"),
        rec("needle:1", "xylophone", set_="needles"),
    ]
    assert chosen(recs) == []
    recs[2]["body"] = "shared"
    assert chosen(recs) == [{"target": "jmap:a", "query": "marmalade", "hits": ["jmap:a"]}]
    assert chosen(recs, exclude={"jmap:a"}) == []


def test_the_word_is_random_and_seeded_not_the_alphabetically_first():
    body = "apricot banjo cinnamon dolphin elephant flamingo giraffe"
    got = [chosen([rec("jmap:a", body)], seed=s)[0]["query"] for s in range(40)]
    assert len(set(got)) > 4
    assert got == [chosen([rec("jmap:a", body)], seed=s)[0]["query"] for s in range(40)]


def test_every_case_is_sound_on_a_generated_corpus():
    recs = [indexed_view(r) for r in synthcorpus.personal(400, seed=3) + synthcorpus.needles()]
    cases = chosen(recs, n=100)
    assert len(cases) == 100 == len({c["target"] for c in cases})
    df = legacy_m3.doc_freq(recs)  # the uniqueness the original sampler used
    by_key = {r["key"]: r for r in recs}
    for c in cases:
        r = by_key[c["target"]]
        assert r["set"] == "jmap" and c["hits"] == [c["target"]]
        assert df[c["query"]] == 1 and len(c["query"]) > 4
        assert c["query"] in rarewords.visible_words(f"{r['subject']}\n{r['body']}")


def test_words_past_the_indexed_cutoff_are_never_chosen():
    recs = [rec("jmap:a", "w " * (16 * 1024) + " zebrafinch", subject="hi")]
    assert chosen(recs) == []


def test_words_elsewhere_counts_other_messages_with_text_in_memory():
    cases = [
        {"target": "jmap:a", "query": "marmalade"},
        {"target": "jmap:b", "query": "xylophone"},
        {"target": "jmap:c", "query": "zebrafinch"},
    ]
    recs = [
        rec("jmap:a", "marmalade marmalade"),
        rec("enron-a:1", "xylophone", set_="enron-a"),
        rec("enron-a:2", "xylophone", set_="enron-a"),
        # Step B drops these bodies: the subject still counts.
        {"key": "enron-b:1", "set": "enron-b", "subject": "Zebrafinch"},
        {"key": "enron-b:2", "set": "enron-b", "subject": "none"},
    ]
    got = rarewords.elsewhere(recs, cases)
    assert got == {"words": 3, "elsewhere": 2, "messages": 5, "subject_only": 2}


# --- the rest of M3 is as it was ---


@pytest.fixture(scope="module")
def small():
    return [indexed_view(r) for r in synthcorpus.personal(300, seed=3) + synthcorpus.needles()]


@pytest.fixture(scope="module")
def smaller():  # the old code is quadratic
    return [indexed_view(r) for r in synthcorpus.personal(150, seed=3) + synthcorpus.needles()]


@pytest.mark.parametrize("topped_up", [[], ["phrase", "email"], ["rare_word", "phrase"]])
def test_every_other_class_and_the_original_words_are_exactly_the_old_cases(
    monkeypatch, smaller, topped_up
):
    """The old code (tests/legacy_m3.py) followed step by step, top-ups included:
    those avoid the messages already used, the original rare words' among them."""
    c = world.make(monkeypatch)
    n = []

    def score(search, cases):
        n.append(cases)
        # The old flow's first scoring decides its top-ups; nothing else is near.
        rates = {k: 1.0 for k in cases}
        if len(n) == 1:
            rates.update({k: M3_MARKS[k] for k in topped_up})
        counts = {k: len(v) for k, v in cases.items()}
        return {"classes": rates, "raw": dict(rates), "analyzers": {}, "counts": counts}

    monkeypatch.setattr(evaluate, "_score_m3", score)
    monkeypatch.setattr(evaluate, "m3_probes", lambda search: {})
    out = evaluate.m3_bm25(c, "stage1", smaller, None)
    got = c.store.get_json(paths.queries_key("real", "stage1", "m3-cases.json"))

    old = legacy_m3.m3_cases(c, smaller, dict(evaluate.M3_WANT), set(), seed_offset=3)
    if topped_up:
        used = {x["target"] for v in old.values() for x in v}
        want = {k: evaluate.M3_WANT[k] for k in old if k in topped_up}
        for k, v in legacy_m3.m3_cases(c, smaller, want, used, seed_offset=4).items():
            old[k] = old[k] + v
    original = old.pop("rare_word")
    assert got.pop("rare_word_original") == original
    assert got.pop("rare_word") != original
    assert got == old
    assert out["original_sampler"]["n"] == len(original)
    assert set(out["classes"]) == set(evaluate.M3_WANT)


def test_only_the_new_words_are_asked_for_200_times():
    assert evaluate.M3_WANT["rare_word"] == 50  # the original sampler's, and the fewest judged
    assert evaluate.RARE_WANT == 200


def _bm25(monkeypatch, recs, rates):
    """m3_bm25 with each scoring's rare-word rate given in turn."""
    c = world.make(monkeypatch)
    left = list(rates)

    def score(search, cases):
        rate = left.pop(0)
        return {
            "classes": {k: rate if k == "rare_word" else 1.0 for k in cases},
            "raw": {k: rate for k in cases},
            "analyzers": {},
            "counts": {k: len(v) for k, v in cases.items()},
        }

    monkeypatch.setattr(evaluate, "_score_m3", score)
    monkeypatch.setattr(evaluate, "m3_probes", lambda search: {})
    return evaluate.m3_bm25(c, "stage1", recs, None)


def test_the_verdict_figure_is_the_new_samplers_and_the_original_is_kept(monkeypatch, small):
    out = _bm25(monkeypatch, small, [0.84, 0.98])
    assert out["classes"]["rare_word"] == 0.98 and out["raw"]["rare_word"] == 0.98
    assert out["counts"]["rare_word"] == 200 and out["counts"]["phrase"] == 30
    assert out["original_sampler"] == {"rate": 0.84, "n": 50}
    assert out["topped_up"] == []
    assert out["rare_words"]["wanted"] == 200
    assert out["rare_words"]["words"] == 200


def test_a_near_miss_is_doubled_as_for_every_class(monkeypatch):
    recs = [indexed_view(r) for r in synthcorpus.personal(700, seed=3)]
    out = _bm25(monkeypatch, recs, [0.84, 0.92, 0.93])
    assert out["topped_up"] == ["rare_word"]
    assert out["counts"]["rare_word"] == out["rare_words"]["wanted"] == 400
    assert out["classes"]["rare_word"] == 0.93


def test_a_corpus_with_too_few_words_uses_what_there_is(monkeypatch):
    recs = [indexed_view(r) for r in synthcorpus.personal(80, seed=3)]
    out = _bm25(monkeypatch, recs, [0.84, 1.0])
    n = out["counts"]["rare_word"]
    assert 50 <= n <= 80
    assert (out["rare_words"]["words"], out["rare_words"]["wanted"]) == (n, 200)


# --- a result made by the old sampler is stale, and remade alone ---


def _old_result(c, stage="stage1"):
    """The world's finished stage as it stands today: M3 stamped before the
    sampler had a version."""
    key = evaluate.artifact_key(c, stage, "m3")
    old = c.store.get_json(key)
    del old[lineage.FIELD]["version"]
    old.pop("original_sampler", None)
    old["classes"]["rare_word"], old["counts"]["rare_word"] = 0.84, 50
    c.store.put_json(key, old)
    return key


@pytest.fixture
def finished(monkeypatch):
    """Every step of stage 1 done, the optional ones too, with the old M3."""
    c = world.make(monkeypatch)
    c.store.data = world.done(H55, stages=("stage1",))
    _old_result(c)
    evaluate.report(c, "stage1")
    return c


def test_only_m3_is_versioned_so_no_other_stamp_changes():
    assert [a.name for a in lineage.ARTIFACTS if a.version] == ["m3"]
    assert lineage.stamp(H55, {"a": "1"}) == {"model": H55, "inputs": {"a": "1"}}
    for name, stage, key in _stamped(world.done(H55)):
        stamp = _json(world.done(H55), key)[lineage.FIELD]
        assert ("version" in stamp) == (name == "m3"), (stage, name)


def _json(data, key):
    import json

    return json.loads(data[key])


def _stamped(data):
    c = world._ctx("synthetic")
    out = []
    for stage in ("stage1", "stage2a"):
        for a in lineage.ARTIFACTS:
            key = evaluate.artifact_key(c, stage, a.name)
            if a.stamped and key in data:
                out.append((a.name, stage, key))
    return out


def test_the_old_samplers_result_is_stale_and_nothing_else_is(finished):
    c = finished
    for a in lineage.ARTIFACTS:
        why = evaluate.stale(c, "stage1", a.name, H55) if a.stamped else None
        assert bool(why) == (a.name == "m3"), (a.name, why)
    s = evaluate.summary(c, "stage1")
    assert "m3" not in s
    assert any("m3 is stale" in w and "STEP=m3 STAGE=stage1" in w for w in s["warnings"])
    # A later model step waits for it, and names the command that remakes it alone.
    with pytest.raises(evaluate.Stale) as exc:
        evaluate.check_before(c, "stage1", "judge", H55)
    assert "make spike-local STEP=m3 STAGE=stage1" in str(exc.value)


def test_the_m3_step_remakes_m3_alone_with_no_model_and_no_fresh(finished):
    c = finished
    assert not c.cfg.fresh

    class NoModel:
        def __getattr__(self, name):
            raise AssertionError(f"called the model: {name}")

    c._clients = {k: NoModel() for k in c._clients}
    before = copy.deepcopy(c.store.data)
    cli.run_step(c, "m3", "stage1")
    changed = {
        k for k in before.keys() | c.store.data.keys() if before.get(k) != c.store.data.get(k)
    }
    m3 = evaluate.artifact_key(c, "stage1", "m3")
    cases = paths.queries_key("real", "stage1", "m3-cases.json")
    assert m3 in changed
    assert {k for k in changed if k != chain.PROGRESS_KEY} <= {m3, cases}
    # Only the report read M3, and it is rewritten every run.
    for a in lineage.ARTIFACTS:
        if a.stamped and a.name != "report":
            assert evaluate.stale(c, "stage1", a.name, H55) is None, a.name
    assert evaluate.artifact_key(c, "stage1", "m3") in evaluate.stale(c, "stage1", "report", H55)
    # Every later step runs again without redoing its work.
    after = copy.deepcopy(c.store.data)
    for step in ("bench", "judge", "cold", "merge", "deep", "judge-top", "rerank", "grade-top"):
        world.STEPS[step](c, "stage1")
    same = {k for k in after if k != chain.PROGRESS_KEY}
    assert {k for k in same if after[k] != c.store.data[k]} == set()


def test_the_m3_step_does_nothing_once_m3_is_current(finished, monkeypatch):
    cli.run_step(finished, "m3", "stage1")
    monkeypatch.setattr(evaluate, "m3_bm25", lambda *a: pytest.fail("measured again"))
    cli.run_step(finished, "m3", "stage1")


def test_the_bench_remakes_the_old_result_too_when_told_to(finished, monkeypatch):
    with pytest.raises(evaluate.Stale):
        evaluate.bench(finished, "stage1")
    fresh = world.make(monkeypatch, fresh=True, store=finished.store)
    evaluate.bench(fresh, "stage1")
    assert evaluate.read(fresh, "stage1", "m3", H55) is not None


def test_a_version_that_differs_is_stale():
    stamp = lineage.stamp(None, {}, "new")
    assert lineage.check({"lineage": stamp}, None, {}, "new") is None
    assert "new" in lineage.check({"lineage": lineage.stamp(None, {})}, None, {}, "new")
    assert "newer" in lineage.check({"lineage": stamp}, None, {}, "newer")


# --- the report ---


def _reported(original=0.84, n=200, wanted=200, rate=0.94, **elsewhere):
    s = stage1_summary()
    s["m3"]["rare_word"] = rate
    s["n"]["m3.rare_word"] = n
    s["m3_rare"] = {
        "original": {"rate": original, "n": 50},
        "wanted": wanted,
        **{"words": n, "elsewhere": 0, "messages": 1000, "subject_only": 0, **elsewhere},
    }
    v = stage1_verdict(s)
    return v, render_report("stage1", s, v)


def test_the_report_keeps_the_original_figure_and_says_the_test_was_changed():
    v, md = _reported()
    assert "original sampler: 84.0% of 50 (missed the mark)" in md
    assert "changed by the owner's decision of 2026-12-24, made after it missed its mark" in md
    assert "URLs" in md
    assert "94.0% of 200" in md
    assert not any("original sampler" in c.label for c in v.checks)
    assert next(c for c in v.checks if c.key == "m3.rare_word").band == "green"


def test_the_original_figure_never_moves_the_verdict():
    assert _reported(original=0.10)[0].colour == _reported(original=1.0)[0].colour
    assert "(met the mark)" in _reported(original=1.0)[1]
    assert next(c for c in _reported(rate=0.84)[0].checks if c.key == "m3.rare_word").band == (
        "amber"
    )


def test_a_short_sample_is_judged_and_said_to_be_short():
    v, md = _reported(n=120)
    assert next(c for c in v.checks if c.key == "m3.rare_word").met is True
    assert "120 of the 200 wanted" in md


def test_the_report_says_how_many_words_are_no_longer_rare():
    _, md = _reported(elsewhere=70, messages=100_000, subject_only=400)
    assert "70 of the 200 words" in md and "400" in md


def test_the_summary_passes_the_figures_on(finished):
    c = finished
    with evaluate.producing(c, "stage1", "m3", H55) as made:
        made.save(
            {
                "classes": {"rare_word": 0.95},
                "counts": {"rare_word": 200},
                "original_sampler": {"rate": 0.84, "n": 50},
                "rare_words": {
                    "words": 200,
                    "elsewhere": 3,
                    "messages": 9,
                    "subject_only": 0,
                    "wanted": 200,
                },
            }
        )
    s = evaluate.summary(c, "stage1")
    assert s["m3"]["rare_word"] == 0.95
    assert s["m3_rare"]["original"] == {"rate": 0.84, "n": 50}
    assert s["m3_rare"]["elsewhere"] == 3 and s["n"]["m3.rare_word"] == 200


def test_the_sampler_draws_the_same_words_in_any_run(small):
    order = list(small)
    a = chosen(order, n=40)
    random.seed(5)  # the global state is never used
    assert chosen(order, n=40) == a
