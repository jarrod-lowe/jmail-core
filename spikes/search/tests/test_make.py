"""The Makefile starts, watches and stops runs of the state machine, and
passes the chosen model (and the fresh switch) to every run.

Runs `make -n` only, with the account and vector bucket given on the command
line, so nothing calls AWS or Terraform. The one real run uses a stand-in
`aws` that records any call, to prove an unknown name stops first."""

import json
import os
import re
import shlex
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


STATE_MACHINE = "arn:aws:states:ap-southeast-2:000000000000:stateMachine:jmail-spike-search"


def start_execution(out):
    """The start-execution call's options, and its input as data."""
    lines = out.replace("\\\n", " ").splitlines()
    (line,) = [x for x in lines if "stepfunctions start-execution" in x]
    words = shlex.split(line)
    assert words[:3] == ["aws", "stepfunctions", "start-execution"]
    args = dict(zip(words[3::2], words[4::2], strict=True))
    return args, json.loads(args["--input"])


INPUT_AS_ENV = {
    "step": "SPIKE_STEP",
    "stage": "SPIKE_STAGE",
    "vectors": "VECTORS",
    "llm": "SPIKE_LLM",
    "fresh": "SPIKE_FRESH",
    "index": "SPIKE_INDEX",
    "unit": "CHUNK_UNIT",
    "chars": "CHUNK_CHARS",
    "overlap": "CHUNK_OVERLAP",
    "elide": "CHUNK_ELIDE",
    "subject": "SUBJECT_VECTOR",
}


def start_build(out):
    """The run's input, named as the state machine passes it to each build."""
    run = start_execution(out)[1]
    assert set(run) == set(INPUT_AS_ENV)  # what orchestrator.asl.json reads from $.run
    return {INPUT_AS_ENV[k]: v for k, v in run.items()}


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


def test_model_is_checked_before_the_upload_and_run():
    out = make("spike-stage1", "LLM=haiku-4-5").stdout
    check = out.index("spike.py llm-check")
    assert check < out.index("zip ") < out.index("stepfunctions start-execution")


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


# --- runs of the state machine ---


@pytest.mark.parametrize(
    ("target", "name"),
    [
        ("spike-stage1", "stage1"),
        ("spike-stage2a", "stage2a"),
        ("spike-stage2b", "stage2b"),
        ("spike-confirm STEP=a", "confirm-a"),
        ("spike-run STEP=judge STAGE=stage1", "stage1-judge"),
        ("spike-run STEP=m9 STAGE=stage2a", "stage2a-m9"),
    ],
)
def test_each_run_starts_an_execution_named_for_its_stage_and_time(target, name):
    r = make(*target.split())
    assert r.returncode == 0, r.stderr
    args, _ = start_execution(r.stdout)
    assert args["--state-machine-arn"] == STATE_MACHINE
    assert args["--region"] == "ap-southeast-2"
    assert re.fullmatch(rf"{name}-\d{{8}}T\d{{6}}Z", args["--name"]), args["--name"]
    assert (args["--query"], args["--output"]) == ("executionArn", "text")  # prints the ARN


def test_no_target_starts_a_build_directly():
    text = (SPIKE / "Makefile").read_text()
    assert "start-build" not in text
    assert "chain-start" not in text


def test_status_shows_the_latest_run_then_progress():
    r = make("spike-status")
    assert r.returncode == 0, r.stderr
    run_status = r.stdout.index("spike.py run-status")
    line = r.stdout[r.stdout.rfind("\n", 0, run_status) : run_status]
    assert f"SPIKE_STATE_MACHINE={STATE_MACHINE}" in line
    assert run_status < r.stdout.index("spike.py status")


def test_stop_stops_the_running_execution():
    r = make("spike-stop")
    assert r.returncode == 0, r.stderr
    assert f"SPIKE_STATE_MACHINE={STATE_MACHINE}" in r.stdout
    assert "spike.py stop" in r.stdout


def test_teardown_runs_the_teardown_that_stops_runs_first():
    # Teardown.stop_work stops executions, then builds (tests/test_teardown.py).
    r = make("spike-teardown")
    assert r.returncode == 0, r.stderr
    assert "spike.py teardown --var-file spike.tfvars" in r.stdout


def test_the_state_machine_arn_needs_the_account(tmp_path):
    env = fake_aws(tmp_path, "exit 255\n")
    cmd = ["make", "--no-print-directory", "-C", str(SPIKE), "-n", "spike-stop"]
    r = subprocess.run([*cmd, "AWS_PROFILE=expired"], capture_output=True, text=True, env=env)
    assert r.returncode != 0
    assert "Could not read the AWS account" in r.stderr


def test_makefile_chunk_defaults_are_the_configs():
    from searchspike.config import Config

    r = make("spike-stage1")
    env = start_build(r.stdout)
    cfg = Config.from_env(
        {
            **env,
            "SPIKE_BUCKET": "b",
            "SPIKE_VECTOR_BUCKET": "v",
            "JMAP_BLOB_BUCKET": "x",
            "JMAP_ACCOUNT_ID": "auto",
        }
    )
    assert cfg.index == Config.index
    assert (
        cfg.chunking
        == Config.from_env(
            {
                "SPIKE_BUCKET": "b",
                "SPIKE_VECTOR_BUCKET": "v",
                "JMAP_BLOB_BUCKET": "x",
                "JMAP_ACCOUNT_ID": "auto",
            }
        ).chunking
    )


def test_chunk_settings_reach_the_build():
    r = make("spike-stage1", "INDEX=spike-chunks-para", "CHUNK_UNIT=paragraph")
    env = start_build(r.stdout)
    assert (env["SPIKE_INDEX"], env["CHUNK_UNIT"]) == ("spike-chunks-para", "paragraph")
