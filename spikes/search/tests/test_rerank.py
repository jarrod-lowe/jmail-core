"""The rerank step: refused without the owner's agreement, one request a query
to Oregon and nowhere else, its own ledger and cap, and scores in aggregate."""

import io
import json
import types

import boto3
import pytest

from searchspike import aws, chain, cli, evaluate, judgetop, lineage, rerank, rescore
from searchspike.checkpoint import LocalStore, MemoryStore, MirroredStore
from searchspike.config import ConfigError
from searchspike.llm import BudgetExceeded
from searchspike.pipeline import Ctx
from tests import world
from tests.test_deadline_loops import AfterChecks
from tests.test_evaluate import save
from tests.test_judgetop import CASES, N, _keys, _m4, _private, _put, key

H55 = world.H55
OREGON = "bedrock-runtime@us-west-2"
ASKED = [q for q, _ in CASES if q["style"] in rerank.STYLES]  # 5 of the 8


def _deepen(ctx, runs=None):
    """The deep step's lists and result, as it leaves them."""
    lists = {
        evaluate.run_id(q): {
            **{k: q[k] for k in ("style", "set", "hits", "target")},
            "hybrid": _keys(at["h"], N),
            "text": _keys(at["t"], N),
            "vector": _keys(at["v"], N),
        }
        for q, at in CASES
    }
    ctx.store.put_json(evaluate.artifact_key(ctx, "stage1", "deep-runs"), runs or lists)
    save(ctx, "stage1", "deep", {}, H55)


@pytest.fixture
def ctx(monkeypatch):
    ctx = world.make(monkeypatch)
    _put(ctx, CASES)
    _deepen(ctx)
    return ctx


def _seen(ctx):
    return ctx._clients[OREGON].seen


def _reply(ctx, make):
    """Oregon answers with `make(body)`."""
    client = ctx._clients[OREGON]

    def invoke(modelId, body, **kw):
        client.seen.append(json.loads(body))
        return {"body": io.BytesIO(json.dumps(make(client.seen[-1])).encode())}

    client.invoke_model = invoke


def _result(ctx):
    return evaluate.read(ctx, "stage1", "rerank", H55)


def _plan(ctx):
    with lineage.not_a_dependency("stamp-check"):
        return rerank.plan(ctx, "stage1")


def _spent(ctx, usd):
    ledger = {"requests": 1, "units": 1, "usd": usd}
    ctx.store.put_json(rerank.ledger_key(ctx, "stage1"), ledger)


# --- the owner's agreement ---


@pytest.mark.parametrize("value", [None, "", "0", "yes", "true"])
def test_it_refuses_before_any_client_without_the_owners_agreement(ctx, monkeypatch, value):
    if value is None:
        monkeypatch.delenv(rerank.CONSENT)
    else:
        monkeypatch.setenv(rerank.CONSENT, value)
    monkeypatch.setattr(Ctx, "client", lambda *a, **kw: pytest.fail("a client"))
    before = dict(ctx.store.data)
    with pytest.raises(ConfigError) as exc:
        rerank.rerank(ctx, "stage1")
    for part in ("queries", "excerpts", "us-west-2", "Oregon", "owner must agree", "ALLOW_OFFSH"):
        assert part in str(exc.value)
    assert not _seen(ctx) and ctx.store.data == before


def test_the_cli_refuses_before_it_makes_any_client(monkeypatch, capsys):
    monkeypatch.delenv(rerank.CONSENT, raising=False)
    monkeypatch.setattr(cli, "build_ctx", lambda *a: pytest.fail("a session"))
    with pytest.raises(SystemExit) as exc:
        cli.main(["rerank", "--stage", "stage1"])
    assert exc.value.code == 2
    assert "nothing was sent" in capsys.readouterr().err


def test_it_never_runs_in_a_build():
    with pytest.raises(ConfigError, match="never runs in a build"):
        rerank.need_consent({rerank.CONSENT: "1", "CODEBUILD_BUILD_ID": "x"})


def test_only_its_own_client_is_in_oregon():
    sess = boto3.Session("a", "b", region_name="ap-southeast-2")
    ctx = Ctx(cfg=None, store=None, sess=sess)
    assert ctx.client("bedrock-runtime", rerank.REGION).meta.region_name == "us-west-2"
    for name in ("bedrock-runtime", "s3vectors", "s3"):
        assert ctx.client(name).meta.region_name == "ap-southeast-2"
    assert ctx.client("bedrock-runtime", rerank.REGION).meta.region_name == "us-west-2"
    retries = ctx.client("bedrock-runtime", rerank.REGION).meta.config.retries
    assert retries["mode"] == "adaptive"


def test_the_step_asks_for_no_other_client_elsewhere(ctx, monkeypatch):
    made = []
    real = Ctx.client

    def client(self, name, region=None):
        made.append((name, region))
        return real(self, name, region)

    monkeypatch.setattr(Ctx, "client", client)
    rerank.rerank(ctx, "stage1")
    assert set(made) == {("bedrock-runtime", "us-west-2")}


# --- what is sent ---


def test_one_request_a_query_and_only_the_three_styles(ctx):
    rerank.rerank(ctx, "stage1")
    assert [b["query"] for b in _seen(ctx)] == [q["query"] for q in ASKED]
    for body in _seen(ctx):
        assert set(body) == {"query", "documents", "api_version"}
        assert 0 < len(body["documents"]) <= 100


def test_the_candidates_are_the_saved_lists_merged_at_most_100():
    text = [f"t{i}" for i in range(100)]
    vector = [f"v{i}" for i in range(100)]
    got = rerank.candidates({"text": text, "vector": vector, "hybrid": ["h"]})
    assert got == rescore.wrrf(text, vector, 0.7, 1, n=100)
    assert len(got) == 100 and got[0] == "v0" and "t0" in got


def test_a_document_is_headers_then_body_and_with_the_query_fits_one_chunk(ctx):
    doc = {
        "subject": "Quote",
        "from": "a@x.com",
        "from_display": "Al",
        "date": 1_700_000_000,
        "body_en": "word " * 1000,
    }
    query = "boiler quote"
    got = rerank.document(query, doc)
    assert got.startswith("Subject: Quote\nFrom: Al (a@x.com)\nDate: 2023-11-14\n\nword word")
    assert rerank.DOC_CHARS - 10 < len(got) + len(query) <= rerank.DOC_CHARS
    assert rerank.document(query, {}) == "Subject:"  # never empty


def test_a_candidate_no_longer_in_the_index_is_dropped(ctx, monkeypatch):
    real = world.FakeIndex.get
    gone = f"{key(4)}#"

    def get(self, keys, metadata=False):
        return [v for v in real(self, keys, metadata) if not v["key"].startswith(gone)]

    monkeypatch.setattr(world.FakeIndex, "get", get)
    rerank.rerank(ctx, "stage1")
    assert {len(b["documents"]) for b in _seen(ctx)} == {N - 1}
    got = _result(ctx)
    assert got["dropped"] == len(ASKED)
    assert got["styles"]["sender"]["ceilings"] == {"rerank-50": 0, "rerank-100": 0}


# --- inputs ---


def test_unfinished_or_stale_deep_lists_are_refused(ctx):
    ctx.store.delete(evaluate.artifact_key(ctx, "stage1", "deep"))
    with pytest.raises(evaluate.Incomplete, match="STEP=deep"):
        rerank.rerank(ctx, "stage1")
    deep_runs = evaluate.artifact_key(ctx, "stage1", "deep-runs")
    save(ctx, "stage1", "deep", {}, H55, reads=[evaluate.artifact_key(ctx, "stage1", "m4-runs")])
    _put(ctx, CASES[:-1])  # M4's runs have changed since
    with pytest.raises(evaluate.Stale):
        rerank.rerank(ctx, "stage1")
    assert ctx.store.exists(deep_runs) and not _seen(ctx)


def test_a_query_with_no_deep_lists_is_refused(ctx):
    lists = ctx.store.get_json(evaluate.artifact_key(ctx, "stage1", "deep-runs"))
    lists.pop(evaluate.run_id(ASKED[0]))
    _deepen(ctx, lists)
    with pytest.raises(evaluate.Incomplete, match="1 of 5 queries"):
        rerank.rerank(ctx, "stage1")
    assert not _seen(ctx)


def test_synthetic_vectors_are_refused(monkeypatch):
    ctx = world.make(monkeypatch, vectors="synthetic")
    for step in (rerank.rerank, rerank.rerank_price):
        with pytest.raises(ConfigError, match="real"):
            step(ctx, "stage2a")


# --- the reply ---


def test_scores_are_matched_to_the_documents_by_index():
    reply = {"results": [{"index": 2, "relevance_score": 0.9}, {"index": 0, "relevance_score": 0}]}
    assert rerank.read_scores(["a", "b", "c"], reply) == {"c": 0.9, "a": 0.0}  # b has none


@pytest.mark.parametrize(
    "reply",
    [
        None,
        [],
        {},
        {"results": None},
        {"results": []},
        {"results": ["x"]},
        {"results": [{"index": 2, "relevance_score": 0.1}]},
        {"results": [{"index": -1, "relevance_score": 0.1}]},
        {"results": [{"index": True, "relevance_score": 0.1}]},
        {"results": [{"relevance_score": 0.1}]},
        {"results": [{"index": 0}]},
        {"results": [{"index": 0, "relevance_score": "0.1"}]},
        {"results": [{"index": 0, "relevance_score": float("nan")}]},
        {"results": [{"index": 0, "relevance_score": 1}, {"index": 0, "relevance_score": 1}]},
    ],
)
def test_a_reply_that_does_not_fit_the_request_is_an_error(reply):
    with pytest.raises(rerank.BadReply):
        rerank.read_scores(["a", "b"], reply)


def test_a_bad_reply_is_charged_but_never_saved(ctx):
    _reply(ctx, lambda body: {"results": [{"index": 999, "relevance_score": 1}]})
    with pytest.raises(rerank.BadReply):
        rerank.rerank(ctx, "stage1")
    assert rerank.read_ledger(ctx, "stage1")["requests"] == 1
    assert not ctx.store.list("rerank-cache/") and _result(ctx) is None


# --- ranking and scores ---


def test_ties_and_unscored_documents_keep_the_candidates_order():
    pool = ["a", "b", "c", "d", "e"]
    assert rerank.reorder(pool, {"b": -0.5, "d": 0.5, "e": 0.5}) == ["d", "e", "b", "a", "c"]
    assert rerank.reorder(pool, {}) == pool


def _scored(monkeypatch, keys, scores, hits, judged, hybrid=(), split=()):
    """One meaning query's figures, with pools of 2 and 100."""
    monkeypatch.setitem(rerank.POOLS, "rerank-50", 2)
    run = {
        "style": "meaning",
        "target": "T",
        "hits": set(hits),
        "lists": {"hybrid": list(hybrid), "split": list(split)},
    }
    p = rerank.Plan({"q": run}, [rerank.Case("q", "words", keys, ["d"] * len(keys), 0)])
    replies = {"q": {"scores": scores, "seconds": 2.0}}
    return rerank.score(p, replies, {"q": judged} if judged is not None else {})


def test_a_smaller_pool_holds_only_the_first_candidates(monkeypatch):
    got = _scored(monkeypatch, ["a", "b", "T"], {"a": 0.1, "b": 0.2, "T": 0.9}, {"T"}, {})
    meaning = got["styles"]["meaning"]
    assert meaning["ceilings"] == {"rerank-50": 0, "rerank-100": 1}
    small, whole = meaning["systems"]["rerank-50"], meaning["systems"]["rerank-100"]
    assert [small["strict"][k]["rate"] for k in ("1", "3", "10")] == [0, 0, 0]
    assert [whole["strict"][k]["rate"] for k in ("1", "3", "10")] == [1, 1, 1]
    assert meaning["rerank_100_minus"]["split"][0] == meaning["rerank_100_minus"]["hybrid"][0] == 1
    assert (got["latency"]["p50"], got["unscored"]) == (2.0, 0)


def test_strict_counts_each_cut(monkeypatch):
    scores = {"a": 0.9, "T": 0.5, "b": 0.1}
    got = _scored(monkeypatch, ["a", "b", "T"], scores, {"T"}, {})
    strict = got["styles"]["meaning"]["systems"]["rerank-100"]["strict"]
    assert [strict[k]["rate"] for k in ("1", "3", "10")] == [0, 1, 1]


@pytest.mark.parametrize(
    ("judged", "low", "high"),
    [
        ({"a": False, "b": False}, 0, 0),
        ({"a": False, "b": True}, 1, 1),
        ({"a": False}, 0, 1),  # b was never judged
        ({"a": True}, 1, 1),
        (None, 0, 1),
    ],
)
def test_a_result_never_judged_leaves_its_query_undecided(monkeypatch, judged, low, high):
    got = _scored(monkeypatch, ["a", "b"], {"a": 0.9}, {"T"}, judged)
    accepted = got["styles"]["meaning"]["systems"]["rerank-100"]["accepted"]
    assert (accepted["low"], accepted["high"], accepted["unjudged"]) == (low, high, high - low)
    assert got["unscored"] == 1


def test_accepted_uses_only_the_judge_steps_saved_verdicts(ctx):
    rerank.rerank(ctx, "stage1")
    before = _result(ctx)["styles"]["paraphrase"]["systems"]["hybrid"]["accepted"]
    assert before["unjudged"] == 1  # hybrid's one miss: nothing has been judged
    judgetop.judge_top(ctx, "stage1")
    ctx._clients["bedrock-runtime"].invoke_model = lambda **kw: pytest.fail("a Claude call")
    ledger = {k: v for k, v in ctx.store.data.items() if "llm-" in k}
    rerank.rerank(ctx, "stage1")
    got = _result(ctx)
    judge = evaluate.read(ctx, "stage1", "judge-top", H55)
    for style, d in got["styles"].items():
        for name in ("hybrid", "split"):
            theirs = judge["styles"][style]["systems"][name]
            assert d["systems"][name]["accepted"] == theirs["accepted"]
            assert d["systems"][name]["strict"]["10"]["rate"] == theirs["strict"]
    assert {k: v for k, v in ctx.store.data.items() if "llm-" in k} == ledger


# --- saved scores, the deadline, the ledger and the cap ---


def test_a_rerun_asks_nothing_and_makes_the_same_result(ctx):
    rerank.rerank(ctx, "stage1")
    first, ledger = _result(ctx), rerank.read_ledger(ctx, "stage1")
    assert (ledger["requests"], ledger["units"]) == (5, 5)
    assert ledger["usd"] == pytest.approx(0.01)
    rerank.rerank(ctx, "stage1")
    assert len(_seen(ctx)) == 5 and _result(ctx) == first
    assert rerank.read_ledger(ctx, "stage1") == ledger


def test_only_a_query_whose_documents_changed_is_asked_again(ctx, monkeypatch):
    rerank.rerank(ctx, "stage1")
    monkeypatch.setattr(rerank, "DOC_CHARS", 60)  # shorter than any document
    rerank.rerank(ctx, "stage1")
    assert len(_seen(ctx)) == 10
    rerank.rerank(ctx, "stage1")
    assert len(_seen(ctx)) == 10


def test_the_address_covers_the_query_the_text_and_the_order():
    case = rerank.Case("q", "words", ["a", "b"], ["x", "y"], 0)
    others = [
        rerank.Case("q", "word", ["a", "b"], ["x", "y"], 0),
        rerank.Case("q", "words", ["a", "b"], ["x", "z"], 0),
        rerank.Case("q", "words", ["b", "a"], ["y", "x"], 0),
    ]
    assert len({c.digest for c in [case, *others]}) == 4


def test_a_run_cut_by_the_deadline_keeps_its_scores_and_saves_no_result(ctx):
    with chain.working_to(AfterChecks(4)), pytest.raises(chain.Deadline):
        rerank.rerank(ctx, "stage1")
    assert 0 < len(_seen(ctx)) < 5
    assert len(ctx.store.list("rerank-cache/")) == len(_seen(ctx)) and _result(ctx) is None
    rerank.rerank(ctx, "stage1")
    assert len(_seen(ctx)) == 5 and _result(ctx)["n"] == 5


def test_it_refuses_up_front_if_the_estimate_passes_the_cap(ctx):
    _spent(ctx, rerank.CAP_USD - 0.009)  # room for four of the five
    before = dict(ctx.store.data)
    with pytest.raises(BudgetExceeded, match="nothing was sent"):
        rerank.rerank(ctx, "stage1")
    assert not _seen(ctx) and ctx.store.data == before
    _spent(ctx, rerank.CAP_USD - 0.01)
    rerank.rerank(ctx, "stage1")
    _spent(ctx, rerank.CAP_USD + 1)
    rerank.rerank(ctx, "stage1")  # all saved: free, so not refused
    assert len(_seen(ctx)) == 5


def test_a_cap_another_run_reached_meanwhile_stops_the_next_request(ctx):
    def reply(body):
        _spent(ctx, rerank.CAP_USD)
        return {"results": [{"index": 0, "relevance_score": 1}]}

    _reply(ctx, reply)
    with pytest.raises(BudgetExceeded):
        rerank.rerank(ctx, "stage1")
    assert len(_seen(ctx)) == 1


def test_the_ledger_is_read_from_the_bucket_not_a_local_mirror(tmp_path):
    bucket, local = MemoryStore(), LocalStore(tmp_path)
    ctx = types.SimpleNamespace(store=MirroredStore(bucket, local), mode=lambda stage: "real")
    rerank.charge(ctx, "stage1", 1)
    bucket.put_json(rerank.ledger_key(ctx, "stage1"), {"requests": 9, "units": 9, "usd": 0.5})
    assert local.get_json(rerank.ledger_key(ctx, "stage1"))["requests"] == 1
    assert rerank.read_ledger(ctx, "stage1")["requests"] == 9


def test_the_whole_step_costs_40_cents_and_one_unit_a_query():
    full = rerank.Case("q", "w", ["k"] * 100, ["d"] * 100, 0)
    assert full.units == 1
    assert 200 * full.units * rerank.USD_PER_UNIT == pytest.approx(0.40)
    assert 200 * 2 * rerank.USD_PER_UNIT < rerank.CAP_USD  # if every document broke in two


# --- the price ---


def _read_only(ctx, monkeypatch):
    monkeypatch.setattr(type(ctx.store), "_put_bytes", lambda *a: pytest.fail("a write"))
    monkeypatch.setattr(type(ctx.store), "_delete", lambda *a: pytest.fail("a delete"))
    monkeypatch.setattr(aws, "client", lambda *a: pytest.fail("a client"))
    monkeypatch.setattr(Ctx, "client", lambda *a: pytest.fail("a client"))


def test_the_price_sends_and_writes_nothing_and_needs_no_agreement(ctx, monkeypatch, capsys):
    monkeypatch.delenv(rerank.CONSENT)
    cases = _plan(ctx).cases
    _spent(ctx, 0.25)
    _read_only(ctx, monkeypatch)
    got = rerank.rerank_price(ctx, "stage1")
    sent = sum(len(c.query) + sum(map(len, c.documents)) for c in cases)
    assert got == {
        "requests": 5,
        "to_ask": 5,
        "documents": 5 * N,
        "characters": sent,
        "units": 5,
        "usd": pytest.approx(0.01),
        "spent": 0.25,
        "cap": 1.0,
        "fits": True,
    }
    out = capsys.readouterr().out
    assert "0 already saved, 5 to ask" in out and "$0.25 of a $1.00 cap" in out
    assert "it fits" in out and not _seen(ctx)


def test_the_price_counts_scores_already_saved_and_says_when_it_does_not_fit(ctx, capsys):
    _spent(ctx, rerank.CAP_USD)
    assert rerank.rerank_price(ctx, "stage1")["fits"] is False
    assert "DOES NOT FIT" in capsys.readouterr().out
    _spent(ctx, 0)
    rerank.rerank(ctx, "stage1")
    got = rerank.rerank_price(ctx, "stage1")
    assert (got["requests"], got["to_ask"], got["usd"]) == (5, 0, 0)


def test_the_cli_prices_with_no_progress_record_and_no_local_mirror(ctx, monkeypatch):
    caches = []
    monkeypatch.setattr(cli, "build_ctx", lambda args, stage: caches.append(args.cache) or ctx)
    _read_only(ctx, monkeypatch)
    cli.main(["rerank-price", "--stage", "stage1", "--cache", "data"])
    assert caches == [None]


# --- privacy and the report ---


def test_the_result_and_output_hold_no_query_key_or_subject(ctx, capsys):
    rerank.rerank_price(ctx, "stage1")
    rerank.rerank(ctx, "stage1")
    body = _result(ctx)
    del body[lineage.FIELD]
    shown = json.dumps(body) + capsys.readouterr().out
    assert "Reranked in Oregon" in shown
    for text in _private(ctx):
        assert text not in shown


def test_the_report_shows_it_and_the_verdict_stands(ctx):
    save(ctx, "stage1", "m4", _m4(ctx), H55)
    _deepen(ctx)

    def report():
        evaluate.report(ctx, "stage1")
        md = ctx.store.get_bytes(evaluate._res(ctx, "stage1", "report.md")).decode()
        got = evaluate.read(ctx, "stage1", "report", H55)
        return md, (got["verdict"], got["reasons"])

    title = "## Reranked in Oregon (not a verdict input)"
    before, verdict = report()
    assert title not in before
    rerank.rerank(ctx, "stage1")
    md, after = report()
    assert after == verdict
    assert title in md
    for part in ("keyword, codes and filters searches are untested", "3 paraphrase", "p95"):
        assert part in md
    (row,) = [x for x in md.splitlines() if x.startswith("| meaning | 1 | rerank-100 |")]
    assert row.split("|")[-2].strip() == "100.0%"


def test_a_stale_result_names_the_local_command_not_the_agreement():
    got = lineage.step_command("stage1", "rerank", "haiku-4-5", "real")
    assert got == "make spike-local STEP=rerank STAGE=stage1 LLM=haiku-4-5"
