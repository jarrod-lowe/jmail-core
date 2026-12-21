"""The Makefile passes the chosen model (and the fresh switch) to every run.

Runs `make -n` only, with the account and vector bucket given on the command
line, so nothing calls AWS or Terraform. The one real run uses a stand-in
`aws` that records any call, to prove an unknown name stops first."""

import os
import re
import subprocess
from pathlib import Path

import pytest

from searchspike.config import DEFAULT_LLM

SPIKE = Path(__file__).resolve().parents[1]
OFFLINE = ["ACCOUNT=000000000000", "VECTOR_BUCKET=vb", "AWS_PROFILE=test"]


def make(*args, dry=True, env=None):
    cmd = ["make", "--no-print-directory", "-C", str(SPIKE)]
    cmd += ["-n"] if dry else []
    return subprocess.run(
        cmd + OFFLINE + list(args), capture_output=True, text=True, env=env or os.environ.copy()
    )


def start_build(out):
    lines = out.replace("\\\n", " ").splitlines()
    (line,) = [x for x in lines if "codebuild start-build" in x]
    return dict(re.findall(r"name=(\w+),value=([^,]*),type=PLAINTEXT", line))


def test_makefile_default_model_is_the_configs():
    text = (SPIKE / "Makefile").read_text()
    assert re.search(r"^LLM \?= (\S+)$", text, re.M).group(1) == DEFAULT_LLM


@pytest.mark.parametrize(
    "target",
    ["spike-stage1", "spike-stage2a", "spike-stage2b", "spike-run STEP=judge STAGE=stage1"],
)
@pytest.mark.parametrize("llm", ["haiku-4-5", "haiku-5-5"])
def test_every_build_gets_the_model_as_an_override(target, llm):
    r = make(*target.split(), f"LLM={llm}")
    assert r.returncode == 0, r.stderr
    env = start_build(r.stdout)
    assert env["SPIKE_LLM"] == llm
    assert env["SPIKE_FRESH"] == "0"
    assert "LLM_MODEL_ID" not in env


def test_confirm_gets_the_model_as_an_override():
    r = make("spike-confirm", "STEP=a", "LLM=haiku-4-5")
    assert r.returncode == 0, r.stderr
    env = start_build(r.stdout)
    assert (env["SPIKE_STEP"], env["SPIKE_LLM"], env["VECTORS"]) == (
        "confirm-a",
        "haiku-4-5",
        "real",
    )


def test_default_build_uses_the_default_model():
    r = make("spike-stage1")
    assert start_build(r.stdout)["SPIKE_LLM"] == DEFAULT_LLM


def test_fresh_switch_reaches_the_build():
    r = make("spike-stage1", "LLM=haiku-4-5", "FRESH=1")
    assert start_build(r.stdout)["SPIKE_FRESH"] == "1"


def test_model_is_checked_before_the_upload_and_build():
    out = make("spike-stage1", "LLM=haiku-4-5").stdout
    check = out.index("spike.py llm-check")
    assert check < out.index("zip ") < out.index("codebuild start-build")


@pytest.mark.parametrize(
    "target", ["spike-local STEP=judge", "spike-review", "spike-preflight", "spike-status"]
)
def test_local_runs_get_the_model(target):
    r = make(*target.split(), "LLM=haiku-4-5", "FRESH=1")
    assert r.returncode == 0, r.stderr
    assert "SPIKE_LLM=haiku-4-5" in r.stdout
    assert "LLM_MODEL_ID" not in r.stdout
    if target.startswith(("spike-local", "spike-review")):
        assert "SPIKE_FRESH=1" in r.stdout


def test_unknown_model_fails_before_anything_starts(tmp_path):
    calls = tmp_path / "calls"
    fake = tmp_path / "bin"
    fake.mkdir()
    for tool in ("aws", "zip", "terraform"):
        (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >> "{calls}"\nexit 99\n')
        (fake / tool).chmod(0o755)
    env = os.environ.copy()
    env["PATH"] = f"{fake}{os.pathsep}{env['PATH']}"
    r = make("spike-stage1", "LLM=haiku-6", dry=False, env=env)
    assert r.returncode != 0
    assert "haiku-4-5, haiku-5-5" in r.stderr
    assert not calls.exists()
