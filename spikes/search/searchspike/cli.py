"""Command line: one entry point, the same locally and in CodeBuild."""

from __future__ import annotations

import argparse
import dataclasses
import os
import sys
from collections.abc import Callable, Mapping
from pathlib import Path

from . import (
    chain,
    deepen,
    evaluate,
    filtered,
    gradetop,
    judgetop,
    orchestrator,
    pipeline,
    rerank,
    rescore,
)
from .checkpoint import LocalStore, MirroredStore, Progress, S3Store
from .config import DEFAULT_LLM, LLM_PRESETS, Config, ConfigError, llm_preset
from .inventory import run_inventory
from .llm import BudgetExceeded
from .paths import confirm_index
from .teardown import Teardown, TeardownRefused

SPIKE_DIR = Path(__file__).resolve().parent.parent

STAGES = {
    "stage1": [
        "extract-jmap",
        "parse",
        "embed",
        "create",
        "load",
        "gen-queries",
        "bench",
        "judge",
        "cold",
        "report",
    ],
    "stage2a": [
        "fetch-enron",
        "parse",
        "embed",
        "load",
        "gen-queries",
        "bench",
        "judge",
        "cold",
        "report",
    ],
    # gen-queries only fills in step A's query sets if this vector mode lacks them.
    "stage2b": [
        "fetch-enron",
        "parse",
        "embed",
        "load",
        "gen-queries",
        "bench",
        "judge",
        "cold",
        "report",
    ],
    # Real-embedding confirmation of a synthetic step, in a fresh index.
    "confirm-a": [
        "parse",
        "embed",
        "create",
        "load",
        "gen-queries",
        "bench",
        "judge",
        "cold",
        "report",
    ],
    "confirm-b": [
        "parse",
        "embed",
        "create",
        "load",
        "gen-queries",
        "bench",
        "judge",
        "cold",
        "report",
    ],
}
LOCAL_ONLY = {
    "llm-check",
    "needles",
    "teardown",
    "inventory",
    "review",
    "judge-top-price",
    "judge-top-check",
    "rerank",
    "rerank-price",
    "filtered-rerank",
    "filtered-price",
    "grade-top-price",
    "grade-top-check",
    "results",
    "status",
    "run-status",
    "stop",
}


def _account(sess) -> str:
    return sess.client("sts").get_caller_identity()["Account"]


def stage_config(cfg: Config, stage: str) -> Config:
    """A confirmation runs real embeddings into its own fresh index."""
    index = confirm_index(stage, cfg.index)
    if index is None:
        return cfg
    if cfg.vectors != "real":
        raise ConfigError(f"{stage} is a real-embedding confirmation: set VECTORS=real")
    return dataclasses.replace(cfg, index=index)


def build_ctx(args, stage: str) -> pipeline.Ctx:
    from .aws import session

    cfg = stage_config(Config.from_env(), stage)
    sess = session(cfg.region)
    store = S3Store(sess.client("s3"), cfg.bucket)
    if args.cache:
        store = MirroredStore(store, LocalStore(args.cache))
    return pipeline.Ctx(cfg=cfg, store=store, sess=sess)


def run_step(ctx: pipeline.Ctx, step: str, stage: str) -> None:
    steps = {
        "extract-jmap": lambda: pipeline.extract_jmap(ctx),
        "fetch-enron": lambda: pipeline.fetch_enron(ctx),
        "parse": lambda: pipeline.parse(ctx, stage),
        "embed": lambda: pipeline.embed(ctx, stage),
        "create": lambda: pipeline.create(ctx),
        "load": lambda: pipeline.load(ctx, stage),
        "gen-queries": lambda: evaluate.gen_queries(ctx, stage),
        "bench": lambda: evaluate.bench(ctx, stage),
        "judge": lambda: evaluate.judge(ctx, stage),
        "cold": lambda: evaluate.cold(ctx, stage),
        "m3": lambda: evaluate.m3(ctx, stage),
        "m9": lambda: evaluate.m9(ctx, stage),
        "deep": lambda: deepen.deep(ctx, stage),
        "merge": lambda: rescore.merge(ctx, stage),
        "judge-top": lambda: judgetop.judge_top(ctx, stage),
        "rerank": lambda: rerank.rerank(ctx, stage),
        "grade-top": lambda: gradetop.grade_top(ctx, stage),
        "filtered": lambda: filtered.filtered(ctx, stage),
        "filtered-rerank": lambda: filtered.filtered_rerank(ctx, stage),
        "report": lambda: evaluate.report(ctx, stage),
    }
    if step not in steps:
        raise SystemExit(f"unknown step {step}")
    print(f"== {step} ({stage})", flush=True)
    steps[step]()
    Progress(ctx.store).update("last-step", done=None, note=f"{stage}:{step}")


def run_build(work: Callable[[], None], env: Mapping[str, str] | None = None) -> None:
    """Run `work`; in CodeBuild, to the build's deadline, then report what
    comes next to the state machine (chain.py, buildspec.yml)."""
    env = os.environ if env is None else env
    if not env.get("CODEBUILD_BUILD_ID"):  # on the laptop: no deadline, no state machine
        work()
        return
    print(
        f"run {env.get('SPIKE_CHAIN_ID') or '-'}, iteration {env.get('SPIKE_ITERATION') or '-'}, "
        f"build {env['CODEBUILD_BUILD_ID']}",
        flush=True,
    )
    try:
        clock = chain.build_clock(env)
    except chain.ChainError as exc:
        raise ConfigError(str(exc)) from exc
    chain.report_next(chain.run(work, clock), env)


def _state_machine(sess) -> str:
    """The orchestrator's ARN: SPIKE_STATE_MACHINE (from make), or this account's."""
    arn = os.environ.get("SPIKE_STATE_MACHINE")
    if arn:
        return arn
    region = os.environ.get("AWS_REGION", "ap-southeast-2")
    return orchestrator.state_machine_arn(region, _account(sess))


def cloud_for_teardown(args):
    from .aws import AwsCloud, session

    region = os.environ.get("AWS_REGION", "ap-southeast-2")
    sess = session(region)
    tf_vars = [f"-var-file={args.var_file}"] if args.var_file else []
    return AwsCloud(
        sess,
        _account(sess),
        os.environ.get("SPIKE_VECTOR_BUCKET") or None,
        SPIKE_DIR / "data" / "results",
        tf_vars,
    )


def preflight(sess, llm: str, region: str = "ap-southeast-2") -> None:
    """Read-only checks before the first apply, for the chosen model only.
    Exits non-zero on a blocker."""
    preset = llm_preset(llm)  # an unknown name fails before any call
    profile = preset.profile_id
    problems: list[str] = []
    sess.client("sts").get_caller_identity()
    print("identity: ok")
    print(f"model: {llm} ({profile})")
    bedrock = sess.client("bedrock")
    ids = [
        p["inferenceProfileId"]
        for p in bedrock.list_inference_profiles(maxResults=1000)["inferenceProfileSummaries"]
    ]
    if profile not in ids:
        problems.append(f"{profile} is not offered in {region}: stop and ask, don't use global.")
    else:
        print(f"{profile}: offered")
    logging_cfg = bedrock.get_model_invocation_logging_configuration().get("loggingConfig")
    if logging_cfg:
        problems.append("Bedrock model invocation logging is on: turn it off first")
    else:
        print("invocation logging: off")
    sq = sess.client("service-quotas")
    model_quota = f"Cross-region model inference tokens per minute for {preset.quota_name}"
    wanted = {
        model_quota: 1,
        "On-demand model inference tokens per minute for Amazon Titan Text Embeddings V2": 280_000,
    }
    found = {}
    for page in sq.get_paginator("list_service_quotas").paginate(ServiceCode="bedrock"):
        for q in page["Quotas"]:
            if q["QuotaName"] in wanted:
                found[q["QuotaName"]] = q["Value"]
    others = " or ".join(f"LLM={n}" for n in sorted(LLM_PRESETS) if n != llm)
    for name, minimum in wanted.items():
        value = found.get(name)
        print(f"{name}: {value}")
        if value is None or value < minimum:
            msg = f"quota too low: {name} = {value} (need at least {minimum:,})"
            if name == model_quota:
                msg += f"; ask for an increase, or run with {others}"
            problems.append(msg)
    if problems:
        for p in problems:
            print(f"BLOCKER: {p}")
        raise SystemExit(1)
    print("preflight: ok")


def llm_check() -> None:
    """Name the chosen model, or fail (exit 2) on a name that isn't a preset."""
    name = os.environ.get("SPIKE_LLM", DEFAULT_LLM)
    p = llm_preset(name)
    effort = p.effort or "none"
    print(
        f"model: {name} ({p.profile_id}), ${p.price_in:.2f} / ${p.price_out:.2f} per million "
        f"tokens, effort {effort}, cap ${p.cap_usd:.0f} a stage"
    )


def main(argv: list[str] | None = None) -> None:
    p = argparse.ArgumentParser(prog="spike.py")
    p.add_argument("step", help="a step, a stage (stage1, stage2a, stage2b), or a local command")
    p.add_argument("--stage", default=os.environ.get("SPIKE_STAGE", "stage1"))
    p.add_argument("--s3", help="spike bucket (overrides SPIKE_BUCKET)")
    p.add_argument("--cache", help="mirror state to this local folder")
    p.add_argument("--dry-run", action="store_true")
    p.add_argument("--force", action="store_true")
    p.add_argument("--var-file", help="Terraform var file for teardown's destroy")
    p.add_argument("--llm", help=f"model preset (overrides SPIKE_LLM): {', '.join(LLM_PRESETS)}")
    p.add_argument(
        "--fresh",
        action="store_true",
        help="rebuild stale work this run makes: another model's, or made from inputs "
        "that have changed since (SPIKE_FRESH=1)",
    )
    args = p.parse_args(argv)
    if args.step in ("judge-top-price", "rerank-price", "grade-top-price", "filtered-price"):
        args.cache = None  # it writes nothing, a local mirror included
    if args.s3:
        os.environ["SPIKE_BUCKET"] = args.s3
    if args.llm:
        os.environ["SPIKE_LLM"] = args.llm
    if args.fresh:
        os.environ["SPIKE_FRESH"] = "1"
    try:
        if args.step == "llm-check":
            llm_check()
            return
        if args.step == "needles":
            import json

            from .needles import generate_needles

            (SPIKE_DIR / "needles.json").write_text(
                json.dumps(generate_needles(20261221), ensure_ascii=False, indent=1) + "\n"
            )
            return
        if args.step == "preflight":
            from .aws import session

            region = os.environ.get("AWS_REGION", "ap-southeast-2")
            preflight(session(region), os.environ.get("SPIKE_LLM", DEFAULT_LLM), region)
            return
        if args.step == "teardown":
            try:
                Teardown(cloud_for_teardown(args), dry_run=args.dry_run, force=args.force).run()
            except TeardownRefused as exc:
                raise SystemExit(f"teardown refused: {exc}") from exc
            if args.dry_run:
                return
            args.step = "inventory"
        if args.step == "inventory":
            found = run_inventory(cloud_for_teardown(args))
            for f in found:
                print(f"FOUND: {f}")
            if found:
                raise SystemExit(f"inventory: {len(found)} spike resources remain")
            print("inventory: nothing left")
            return
        if args.step == "results":
            from .aws import session
            from .results import fetch_results

            sess = session(os.environ.get("AWS_REGION", "ap-southeast-2"))
            n = fetch_results(
                sess,
                f"jmail-spike-search-{_account(sess)}",
                SPIKE_DIR / "data" / "results",
                "jmail-spike-search",
                "/aws/codebuild/jmail-spike-search",
            )
            print(f"fetched {n} result files to data/results/")
            return
        if args.step in ("run-status", "stop"):
            from .aws import session

            sess = session(os.environ.get("AWS_REGION", "ap-southeast-2"))
            sfn, cb = sess.client("stepfunctions"), sess.client("codebuild")
            if args.step == "stop":
                orchestrator.stop(sfn, cb, _state_machine(sess), orchestrator.PROJECT)
            else:
                lines = orchestrator.status(sfn, cb, _state_machine(sess), orchestrator.PROJECT)
                print("\n".join(lines))
            return
        if args.step == "rerank":
            rerank.need_consent()  # before build_ctx makes any client
        if args.step == "filtered-rerank":
            rerank.need_consent(step="filtered")
        ctx = build_ctx(args, args.step if args.step in STAGES else args.stage)
        if args.step == "status":
            print(Progress(ctx.store).summary())
            return
        if args.step == "review":
            evaluate.review(ctx, args.stage)
            return
        if args.step == "judge-top-price":  # not run_step, which records progress
            judgetop.judge_top_price(ctx, args.stage)
            return
        if args.step == "rerank-price":
            rerank.rerank_price(ctx, args.stage)
            return
        if args.step == "grade-top-price":
            gradetop.grade_top_price(ctx, args.stage)
            return
        if args.step == "filtered-price":
            filtered.filtered_price(ctx, args.stage)
            return
        if args.step in ("judge-top-check", "grade-top-check"):
            if not sys.stdin.isatty():
                raise ConfigError(f"{args.step} shows personal mail: run it in a terminal")
            if args.step == "judge-top-check":
                judgetop.judge_top_check(ctx, args.stage)
            else:
                gradetop.grade_top_check(ctx, args.stage)
            return
        if args.step in STAGES:
            stage = args.step
            run_build(lambda: [run_step(ctx, s, stage) for s in STAGES[stage]])
            return
        run_build(lambda: run_step(ctx, args.step, args.stage))
    except ConfigError as exc:
        print(f"configuration error: {exc}", file=sys.stderr)
        raise SystemExit(2) from exc
    except BudgetExceeded as exc:
        print(f"model spend cap: {exc}", file=sys.stderr)
        raise SystemExit(4) from exc
    except evaluate.Stale as exc:
        what = "incomplete work" if isinstance(exc, evaluate.Incomplete) else "stale work"
        print(f"{what}: {exc}", file=sys.stderr)
        raise SystemExit(3) from exc
