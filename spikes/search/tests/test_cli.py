import pytest

from searchspike.cli import STAGES


@pytest.mark.parametrize("stage", sorted(STAGES))
def test_every_reporting_chain_judges_topics_after_benchmarks(stage):
    # Topic results are per stage: a report whose chain skips judge has no topic
    # marks and can never be green.
    chain = STAGES[stage]
    assert "report" in chain
    assert "judge" in chain
    assert chain.index("bench") < chain.index("judge") < chain.index("report")


@pytest.mark.parametrize("stage", sorted(STAGES))
def test_every_chain_generates_missing_queries_before_benchmarks(stage):
    # A later step (confirm B without confirm A, say) must not run without the
    # query sets its marks need: gen-queries fills in whatever is absent.
    chain = STAGES[stage]
    assert chain.index("gen-queries") < chain.index("bench")


def test_m9_runs_as_a_short_extra_build_when_stage_2_stops_at_step_a(monkeypatch):
    from searchspike import cli, evaluate, paths
    from tests.test_evaluate import _ctx

    monkeypatch.setattr(evaluate, "m9_backfill", lambda ctx, stage: {"field": "from"})
    ctx = _ctx("synthetic")
    cli.run_step(ctx, "m9", "stage2a")
    got = ctx.store.get_json(paths.results_key("synthetic", "stage2a", "m9.json"))
    # Made from the index: what the index holds is recorded (absent here).
    scheme = paths.scheme_key(ctx.cfg.index)
    assert got == {"field": "from", "lineage": {"model": None, "inputs": {scheme: "absent"}}}
    with pytest.raises(SystemExit):
        cli.run_step(ctx, "m9", "stage1")


# --- the model, chosen when a run starts ---


class FakePreflightSession:
    """Read-only Bedrock, STS and Service Quotas answers for preflight."""

    def __init__(self, quotas, profiles=None, logging=None):
        self.quotas = quotas
        self.profiles = profiles or [
            "au.anthropic.claude-haiku-5-5",
            "au.anthropic.claude-haiku-4-5-20251001-v1:0",
        ]
        self.logging = logging

    def client(self, name):
        return getattr(self, name.replace("-", "_"))()

    def sts(self):
        class Sts:
            def get_caller_identity(self):
                return {"Account": "000000000000"}

        return Sts()

    def bedrock(self):
        outer = self

        class Bedrock:
            def list_inference_profiles(self, **kw):
                return {
                    "inferenceProfileSummaries": [{"inferenceProfileId": p} for p in outer.profiles]
                }

            def get_model_invocation_logging_configuration(self):
                return {"loggingConfig": outer.logging} if outer.logging else {}

        return Bedrock()

    def service_quotas(self):
        outer = self

        class Pager:
            def paginate(self, **kw):
                yield {"Quotas": [{"QuotaName": n, "Value": v} for n, v in outer.quotas.items()]}

        class Sq:
            def get_paginator(self, name):
                return Pager()

        return Sq()


TITAN = "On-demand model inference tokens per minute for Amazon Titan Text Embeddings V2"
H55 = "Cross-region model inference tokens per minute for Anthropic Claude Haiku 5.5"
H45 = "Cross-region model inference tokens per minute for Anthropic Claude Haiku 4.5"
TODAY = {TITAN: 300_000, H55: 0, H45: 5_000_000}


def test_preflight_haiku_5_5_with_zero_quota_suggests_haiku_4_5(capsys):
    from searchspike.cli import preflight

    with pytest.raises(SystemExit):
        preflight(FakePreflightSession(TODAY), "haiku-5-5")
    out = capsys.readouterr().out
    assert f"BLOCKER: quota too low: {H55} = 0" in out
    assert "LLM=haiku-4-5" in out


def test_preflight_checks_only_the_selected_models_quota(capsys):
    from searchspike.cli import preflight

    preflight(FakePreflightSession(TODAY), "haiku-4-5")
    out = capsys.readouterr().out
    assert "preflight: ok" in out
    assert H45 in out and "au.anthropic.claude-haiku-4-5-20251001-v1:0: offered" in out
    assert H55 not in out and "claude-haiku-5-5" not in out


def test_preflight_haiku_5_5_passes_once_the_quota_is_raised(capsys):
    from searchspike.cli import preflight

    preflight(FakePreflightSession({**TODAY, H55: 500_000}), "haiku-5-5")
    assert "preflight: ok" in capsys.readouterr().out


def test_preflight_blocks_when_the_selected_profile_is_not_offered(capsys):
    from searchspike.cli import preflight

    sess = FakePreflightSession(TODAY, profiles=["au.anthropic.claude-haiku-5-5"])
    with pytest.raises(SystemExit):
        preflight(sess, "haiku-4-5")
    assert "BLOCKER: au.anthropic.claude-haiku-4-5-20251001-v1:0 is not offered" in (
        capsys.readouterr().out
    )


def test_preflight_unknown_model_fails_before_any_call():
    from searchspike.cli import preflight
    from searchspike.config import ConfigError

    class NoCalls:
        def client(self, name):
            raise AssertionError(f"called {name}")

    with pytest.raises(ConfigError, match="haiku-4-5, haiku-5-5"):
        preflight(NoCalls(), "haiku-6")


@pytest.mark.parametrize("name", ["haiku-5-5", "haiku-4-5"])
def test_llm_check_names_the_model(monkeypatch, capsys, name):
    from searchspike import cli

    monkeypatch.setenv("SPIKE_LLM", name)
    cli.main(["llm-check"])
    assert f"model: {name}" in capsys.readouterr().out


def test_llm_check_refuses_an_unknown_name(monkeypatch, capsys):
    from searchspike import cli

    monkeypatch.setenv("SPIKE_LLM", "haiku-6")
    with pytest.raises(SystemExit) as exc:
        cli.main(["llm-check"])
    assert exc.value.code == 2
    assert "haiku-4-5, haiku-5-5" in capsys.readouterr().err


def test_llm_and_fresh_flags_set_the_environment(monkeypatch):
    import os

    from searchspike import cli

    monkeypatch.delenv("SPIKE_LLM", raising=False)
    monkeypatch.delenv("SPIKE_FRESH", raising=False)
    cli.main(["llm-check", "--llm", "haiku-4-5", "--fresh"])
    assert os.environ["SPIKE_LLM"] == "haiku-4-5"
    assert os.environ["SPIKE_FRESH"] == "1"


def test_stale_work_stops_the_run_with_its_own_exit_code(monkeypatch, capsys):
    import types

    from searchspike import cli, evaluate

    def mismatch(ctx, step, stage):
        raise evaluate.Stale("stage1: made by haiku-5-5; rerun with FRESH=1")

    monkeypatch.setattr(cli, "build_ctx", lambda args, stage: types.SimpleNamespace())
    monkeypatch.setattr(cli, "run_step", mismatch)
    with pytest.raises(SystemExit) as exc:
        cli.main(["judge", "--stage", "stage1"])
    assert exc.value.code == 3
    assert "FRESH=1" in capsys.readouterr().err


# --- builds run by the state machine ---


def _build_env(tmp_path, **extra):
    from tests.test_chain import ENV

    return {**ENV, "SPIKE_NEXT_FILE": str(tmp_path / "spike-next.txt"), **extra}


def _next(tmp_path):
    return (tmp_path / "spike-next.txt").read_text().strip()


def test_outside_codebuild_a_step_runs_with_no_deadline_and_reports_nothing(tmp_path):
    from searchspike import chain, cli

    seen = []
    cli.run_build(lambda: seen.append(chain.current()), env={"SPIKE_STEP": "stage1"})
    assert seen == [None]
    assert not list(tmp_path.iterdir())


def test_a_build_that_finishes_reports_done(tmp_path):
    from searchspike import chain, cli

    seen = []
    cli.run_build(lambda: seen.append(chain.current()), env=_build_env(tmp_path))
    assert seen[0] is not None  # worked to a deadline
    assert _next(tmp_path) == "done"


def test_a_build_cut_at_its_deadline_reports_continue(tmp_path):
    from searchspike import chain, cli
    from searchspike.checkpoint import MemoryStore, Progress

    store = MemoryStore()

    def work():
        Progress(store).update("embed-jmap", done=500)  # reporting only
        store.put_bytes("vectors/real/jmap/shard-00000/chunk-000.npy", b"v")  # the work
        raise chain.Deadline("deadline")

    cli.run_build(work, env=_build_env(tmp_path))
    assert _next(tmp_path) == "continue"


def test_a_stuck_build_reports_stalled_and_exits_cleanly(tmp_path):
    from searchspike import chain, cli

    def work():
        raise chain.Deadline("deadline")

    cli.run_build(work, env=_build_env(tmp_path))  # made no progress: no exit code
    assert _next(tmp_path) == "stalled"


def test_a_cold_idle_reports_how_long_to_wait(tmp_path):
    from searchspike import chain, cli

    def work():
        raise chain.IdleWait(2100, "cold probe 1/5")

    cli.run_build(work, env=_build_env(tmp_path))
    assert _next(tmp_path) == "wait:2100"


def test_a_build_that_fails_reports_nothing_and_fails(tmp_path):
    from searchspike import cli

    def work():
        raise RuntimeError("AccessDenied")

    with pytest.raises(RuntimeError):
        cli.run_build(work, env=_build_env(tmp_path))
    assert not (tmp_path / "spike-next.txt").exists()  # SPIKE_NEXT keeps its default


def test_a_bad_margin_is_a_configuration_error(tmp_path):
    from searchspike import cli
    from searchspike.config import ConfigError

    with pytest.raises(ConfigError):
        cli.run_build(lambda: None, env=_build_env(tmp_path, SPIKE_DEADLINE_MARGIN_MIN="50"))


def test_the_buildspec_exports_what_the_runner_reports():
    import re

    from searchspike import chain
    from tests.test_make import SPIKE

    spec = (SPIKE / "buildspec.yml").read_text()
    assert re.search(r"^  exported-variables:\n    - SPIKE_NEXT\n", spec, re.M)
    assert re.search(r'^    SPIKE_NEXT: "none"$', spec, re.M)  # if the build is killed first
    (path,) = re.findall(rf'^    {chain.NEXT_FILE_ENV}: "([\w.-]+)"$', spec, re.M)
    build = spec[spec.index("  build:") :]
    run = build.index("python spike.py")
    export = build.index(f'export SPIKE_NEXT="$(cat "${chain.NEXT_FILE_ENV}")"')
    assert run < export  # only after the runner exits 0 (a failed command ends the phase)
    assert path == "spike-next.txt"
