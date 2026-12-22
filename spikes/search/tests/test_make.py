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


def fake_aws(tmp_path, body):
    """A stand-in `aws` first on PATH, so the account lookup runs offline."""
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    aws = bin_dir / "aws"
    aws.write_text("#!/bin/sh\n" + body)
    aws.chmod(0o755)
    env = {k: v for k, v in os.environ.items() if k != "AWS_PROFILE"}
    env["PATH"] = f"{bin_dir}:{env['PATH']}"
    return env


def lookup(*args, env):
    cmd = ["make", "--no-print-directory", "-C", str(SPIKE), "-n", "spike-status"]
    return subprocess.run(
        [*cmd, "VECTOR_BUCKET=vb", *args], capture_output=True, text=True, env=env
    )


def test_account_lookup_gets_a_profile_set_only_in_make(tmp_path):
    # As from local.mk: the profile is a make variable, not in the shell's
    # environment, which GNU Make 3.81's $(shell) wouldn't otherwise see.
    env = fake_aws(tmp_path, '[ "$AWS_PROFILE" = from-make ] && echo 111111111111\n')
    r = lookup("AWS_PROFILE=from-make", env=env)
    assert r.returncode == 0, r.stderr
    assert "SPIKE_BUCKET=jmail-spike-search-111111111111" in r.stdout


def test_an_empty_account_stops_with_a_clear_error(tmp_path):
    env = fake_aws(tmp_path, "exit 255\n")
    r = lookup("AWS_PROFILE=expired", env=env)
    assert r.returncode != 0
    assert "Could not read the AWS account" in r.stderr
    assert "jmail-spike-search-" not in r.stdout


def test_stop_writes_the_marker_through_the_runner():
    r = make("spike-stop")
    assert r.returncode == 0, r.stderr
    assert "spike.py stop" in r.stdout
    assert "SPIKE_BUCKET=jmail-spike-search-000000000000" in r.stdout


def test_status_shows_the_chain():
    r = make("spike-status")
    assert r.returncode == 0, r.stderr
    assert "spike.py chain-status" in r.stdout


def test_a_run_started_by_hand_clears_an_old_stop_marker():
    out = make("spike-stage1").stdout
    clear = out.index("spike.py chain-start")
    assert "SPIKE_BUCKET=jmail-spike-search-000000000000" in out[out.rfind("\n", 0, clear) : clear]
    assert clear < out.index("codebuild start-build")
