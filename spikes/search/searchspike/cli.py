"""Command line: one entry point, the same locally and in CodeBuild."""

from __future__ import annotations

import argparse
import os
import sys
from pathlib import Path

from . import evaluate, pipeline
from .checkpoint import LocalStore, MirroredStore, Progress, S3Store
from .config import Config, ConfigError
from .inventory import run_inventory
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
    "stage2b": ["fetch-enron", "parse", "embed", "load", "bench", "cold", "report"],
}
LOCAL_ONLY = {"needles", "teardown", "inventory", "review", "results", "status"}


def _account(sess) -> str:
    return sess.client("sts").get_caller_identity()["Account"]


def build_ctx(args) -> pipeline.Ctx:
    from .aws import session

    cfg = Config.from_env()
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
        "report": lambda: evaluate.report(ctx, stage),
    }
    if step not in steps:
        raise SystemExit(f"unknown step {step}")
    print(f"== {step} ({stage})", flush=True)
    steps[step]()
    Progress(ctx.store).update("last-step", done=None, note=f"{stage}:{step}")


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


def main(argv: list[str] | None = None) -> None:
    p = argparse.ArgumentParser(prog="spike.py")
    p.add_argument("step", help="a step, a stage (stage1, stage2a, stage2b), or a local command")
    p.add_argument("--stage", default=os.environ.get("SPIKE_STAGE", "stage1"))
    p.add_argument("--s3", help="spike bucket (overrides SPIKE_BUCKET)")
    p.add_argument("--cache", help="mirror state to this local folder")
    p.add_argument("--dry-run", action="store_true")
    p.add_argument("--force", action="store_true")
    p.add_argument("--var-file", help="Terraform var file for teardown's destroy")
    args = p.parse_args(argv)
    if args.s3:
        os.environ["SPIKE_BUCKET"] = args.s3
    try:
        if args.step == "needles":
            import json

            from .needles import generate_needles

            (SPIKE_DIR / "needles.json").write_text(
                json.dumps(generate_needles(20261221), ensure_ascii=False, indent=1) + "\n"
            )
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
        ctx = build_ctx(args)
        if args.step == "status":
            print(Progress(ctx.store).summary())
            return
        if args.step == "review":
            evaluate.review(ctx, args.stage)
            return
        if args.step in STAGES:
            for step in STAGES[args.step]:
                run_step(ctx, step, args.step)
            return
        run_step(ctx, args.step, args.stage)
    except ConfigError as exc:
        print(f"configuration error: {exc}", file=sys.stderr)
        raise SystemExit(2) from exc
