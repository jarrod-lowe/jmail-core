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
    "target",
    [
        "spike-local STEP=judge",
        "spike-review",
        "spike-judge-check",
        "spike-grade-check",
        "spike-preflight",
        "spike-status",
    ],
)
def test_local_runs_get_the_model(target):
    r = make(*target.split(), "LLM=haiku-4-5", "FRESH=1")
    assert r.returncode == 0, r.stderr
    assert "SPIKE_LLM=haiku-4-5" in r.stdout
    assert "LLM_MODEL_ID" not in r.stdout
    if target.startswith(("spike-local", "spike-review", "spike-judge", "spike-grade")):
        assert "SPIKE_FRESH=1" in r.stdout


def test_only_a_local_run_can_carry_the_owners_agreement_to_send_mail_offshore():
    local = ("spike-local", "STEP=rerank")
    assert not re.search(r"SPIKE_ALLOW_OFFSHORE=\S", make(*local).stdout)
    assert "SPIKE_ALLOW_OFFSHORE=1 " in make(*local, "ALLOW_OFFSHORE=1").stdout
    assert "SPIKE_ALLOW_OFFSHORE=0 " in make(*local, "ALLOW_OFFSHORE=0").stdout  # not a yes
    out = make("spike-run", "STEP=rerank", "ALLOW_OFFSHORE=1").stdout
    assert "stepfunctions start-execution" in out and "OFFSHORE" not in out
    for path in ("buildspec.yml", "infra/orchestrator.asl.json", "infra/main.tf"):
        assert "OFFSHORE" not in (SPIKE / path).read_text()


def test_the_m3_step_is_a_local_run_that_never_asks_for_a_rebuild():
    out = make("spike-local", "STEP=m3", "STAGE=stage1").stdout
    assert "spike.py m3 --stage stage1" in out and "SPIKE_FRESH=0" in out


def test_only_a_local_run_can_raise_the_model_cap_and_only_when_asked():
    local = ("spike-local", "STEP=grade-top")
    assert "CAP_USD" not in make(*local).stdout
    assert "SPIKE_LLM_CAP_USD=20 " in make(*local, "LLM_CAP_USD=20").stdout
    out = make("spike-run", "STEP=grade-top", "LLM_CAP_USD=20").stdout
    assert "stepfunctions start-execution" in out and "CAP_USD" not in out


def test_only_a_local_run_can_raise_the_rerank_cap():
    out = make("spike-local", "STEP=rerank", "RERANK_CAP_USD=2").stdout
    assert "SPIKE_RERANK_CAP_USD=2 " in out and "SPIKE_LLM_CAP_USD" not in out
    out = make("spike-run", "STEP=deep", "RERANK_CAP_USD=2").stdout
    assert "stepfunctions start-execution" in out and "CAP_USD" not in out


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


def test_vector_bucket_lookup_gets_a_profile_set_only_in_make(tmp_path):
    # GNU Make before 4.4 doesn't pass exported variables to $(shell).
    env = fake_aws(tmp_path, "echo 111111111111\n")
    tf = tmp_path / "terraform"
    tf.write_text('#!/bin/sh\n[ "$AWS_PROFILE" = from-make ] && printf vb-from-state\n')
    tf.chmod(0o755)
    env["PATH"] = f"{tmp_path}:{env['PATH']}"
    cmd = ["make", "--no-print-directory", "-C", str(SPIKE), "-n", "spike-local", "STEP=report"]
    r = subprocess.run([*cmd, "AWS_PROFILE=from-make"], capture_output=True, text=True, env=env)
    assert "SPIKE_VECTOR_BUCKET=vb-from-state" in r.stdout, r.stdout + r.stderr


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


# --- Terraform state and config in S3 ---

STATE_BUCKET = "jmail-spike-tfstate-000000000000"
BACKEND = [
    f"-backend-config=bucket={STATE_BUCKET}",
    "-backend-config=key=search/terraform.tfstate",
    "-backend-config=region=ap-southeast-2",
    "-backend-config=use_lockfile=true",
    "-backend-config=encrypt=true",
]


def init_lines(out):
    return [x for x in out.replace("\\\n", " ").splitlines() if "terraform -chdir=infra init" in x]


def test_state_bucket_is_made_with_its_settings_and_tags():
    r = make("spike-state-bucket")
    assert r.returncode == 0, r.stderr
    out = r.stdout
    assert f"head-bucket --bucket {STATE_BUCKET}" in out  # exists: nothing to do
    assert f"create-bucket --bucket {STATE_BUCKET}" in out
    assert "LocationConstraint=ap-southeast-2" in out
    assert "put-bucket-versioning" in out and "Status=Enabled" in out
    assert "put-bucket-encryption" in out and "AES256" in out
    assert "put-public-access-block" in out
    for setting in ("BlockPublicAcls", "IgnorePublicAcls", "BlockPublicPolicy"):
        assert f"{setting}=true" in out
    assert "RestrictPublicBuckets=true" in out
    assert "put-bucket-ownership-controls" in out and "BucketOwnerEnforced" in out
    assert "put-bucket-tagging" in out
    for tag in (
        "{Key=Name,Value=jmail-spike-tfstate}",
        "{Key=Application,Value=jmail-spike}",
        "{Key=jmail:spike,Value=search}",
    ):
        assert tag in out, tag


@pytest.mark.parametrize("target", ["spike-plan", "spike-teardown", "spike-status"])
def test_every_init_uses_the_s3_backend(target, tmp_path):
    # Without infra/.terraform, targets that read Terraform's outputs connect first.
    spike = copy_spike(tmp_path)
    (spike / "infra" / "spike.tfvars").write_text("")
    r = make_in(spike, "-n", target)
    assert r.returncode == 0, r.stderr
    lines = init_lines(r.stdout)
    assert lines, r.stdout
    for line in lines:
        for opt in BACKEND:
            assert opt in line, line


def test_lint_init_stays_offline():
    text = (SPIKE / "Makefile").read_text()
    (lint,) = [x for x in text.splitlines() if "init -backend=false" in x]
    assert "-backend-config" not in lint


def test_main_tf_has_a_partial_s3_backend():
    text = (SPIKE / "infra" / "main.tf").read_text()
    assert re.search(r'backend\s+"s3"\s*\{\s*\}', text)


def test_plan_reminds_to_push_config():
    r = make("spike-plan")
    assert "make spike-config-push" in r.stdout


def copy_spike(tmp_path):
    """The Makefile alone in a scratch folder, so real runs touch no real state."""
    spike = tmp_path / "spike"
    (spike / "infra").mkdir(parents=True)
    (spike / "Makefile").write_text((SPIKE / "Makefile").read_text())
    return spike


FAKE_AWS = """#!/bin/sh
echo "aws $*" >> "$CALLS"
case "$1 $2" in
  "s3api head-bucket") exit 0 ;;
  # Like the real CLI: paginated text output drops KeyCount (prints None),
  # so only a count of Contents gives the number of objects.
  "s3api list-objects-v2") case "$*" in
    *"length(Contents"*) echo "$FAKE_KEYCOUNT" ;;
    *) echo None ;;
  esac ;;
  "s3api head-object") exit 0 ;;
  "s3 cp") case "$4" in s3://*) echo pulled > "$5" ;; esac ;;
esac
"""


def make_in(spike, *args, keycount="0"):
    bin_dir = spike.parent / "bin"
    bin_dir.mkdir(exist_ok=True)
    (bin_dir / "aws").write_text(FAKE_AWS)
    for tool in ("terraform", "uv"):
        (bin_dir / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >> "$CALLS"\n')
    for tool in ("aws", "terraform", "uv"):
        (bin_dir / tool).chmod(0o755)
    env = {k: v for k, v in os.environ.items() if k != "AWS_PROFILE"}
    env.update(PATH=f"{bin_dir}:{env['PATH']}", CALLS=str(spike.parent / "calls"))
    env["FAKE_KEYCOUNT"] = keycount
    cmd = ["make", "--no-print-directory", "-C", str(spike), *OFFLINE, *args]
    return subprocess.run(cmd, capture_output=True, text=True, env=env)


def calls(spike):
    path = spike.parent / "calls"
    return path.read_text().splitlines() if path.exists() else []


def test_migrate_refuses_when_s3_already_has_state(tmp_path):
    spike = copy_spike(tmp_path)
    (spike / "infra" / "terraform.tfstate").write_text("{}")
    r = make_in(spike, "spike-state-migrate", keycount="1")
    assert r.returncode != 0
    assert "already" in r.stdout + r.stderr
    assert not [c for c in calls(spike) if c.startswith("terraform")]


def test_migrate_copies_local_state_into_s3(tmp_path):
    spike = copy_spike(tmp_path)
    (spike / "infra" / "terraform.tfstate").write_text("{}")
    r = make_in(spike, "spike-state-migrate", keycount="0")
    assert r.returncode == 0, r.stderr
    seen = calls(spike)
    (init,) = [c for c in seen if c.startswith("terraform")]
    assert "init" in init and "-migrate-state" in init
    for opt in BACKEND:
        assert opt in init
    # the bucket is checked (spike-state-bucket) before the state is copied
    assert seen.index(next(c for c in seen if "head-bucket" in c)) < seen.index(init)


def test_init_refuses_local_state_not_yet_in_s3(tmp_path):
    spike = copy_spike(tmp_path)
    (spike / "infra" / "terraform.tfstate").write_text("{}")
    (spike / "infra" / "spike.tfvars").write_text("")
    r = make_in(spike, "spike-plan")
    assert r.returncode != 0
    assert "spike-state-migrate" in r.stdout + r.stderr
    assert not [c for c in calls(spike) if c.startswith("terraform")]


def test_init_after_migration_uses_s3(tmp_path):
    spike = copy_spike(tmp_path)
    (spike / "infra" / "terraform.tfstate").write_text("{}")  # left behind, unused
    (spike / "infra" / ".terraform").mkdir()
    (spike / "infra" / ".terraform" / "terraform.tfstate").write_text(
        '{\n  "backend": {\n    "type": "s3",\n    "config": {}\n  }\n}\n'
    )
    (spike / "infra" / "spike.tfvars").write_text("")
    r = make_in(spike, "spike-plan")
    assert r.returncode == 0, r.stderr
    assert any(" init " in c for c in calls(spike))


def test_config_push_uploads_what_is_present(tmp_path):
    spike = copy_spike(tmp_path)
    (spike / "local.mk").write_text("# test\n")
    r = make_in(spike, "spike-config-push")
    assert r.returncode == 0, r.stderr
    cps = [c for c in calls(spike) if c.startswith("aws s3 cp")]
    assert cps == [f"aws s3 cp --only-show-errors local.mk s3://{STATE_BUCKET}/config/local.mk"]


def test_config_pull_fetches_both(tmp_path):
    spike = copy_spike(tmp_path)
    r = make_in(spike, "spike-config-pull")
    assert r.returncode == 0, r.stderr
    assert (spike / "local.mk").read_text() == "pulled\n"
    assert (spike / "infra" / "spike.tfvars").read_text() == "pulled\n"
    cps = [c for c in calls(spike) if c.startswith("aws s3 cp")]
    assert f"s3://{STATE_BUCKET}/config/spike.tfvars infra/spike.tfvars" in cps[0]


def test_config_pull_keeps_local_files_unless_forced(tmp_path):
    spike = copy_spike(tmp_path)
    (spike / "local.mk").write_text("# mine\n")
    r = make_in(spike, "spike-config-pull")
    assert "FORCE=1" in r.stdout + r.stderr
    assert (spike / "local.mk").read_text() == "# mine\n"
    assert (spike / "infra" / "spike.tfvars").read_text() == "pulled\n"
    r = make_in(spike, "spike-config-pull", "FORCE=1")
    assert r.returncode == 0, r.stderr
    assert (spike / "local.mk").read_text() == "pulled\n"


def test_migrate_with_no_local_state_does_nothing(tmp_path):
    spike = copy_spike(tmp_path)
    r = make_in(spike, "spike-state-migrate")
    assert r.returncode == 0, r.stderr
    assert "nothing to migrate" in r.stdout and "State is in S3" not in r.stdout
    assert not [c for c in calls(spike) if c.startswith("terraform")]


LOCAL_BACKEND = '{\n  "backend": {\n    "type": "local",\n    "config": {}\n  }\n}\n'
S3_BACKEND = '{\n  "backend": {\n    "type": "s3",\n    "config": {}\n  }\n}\n'
OUTPUT_READERS = [
    "spike-teardown",
    "spike-status",
    "spike-local",
    "spike-review",
    "spike-judge-check",
]


def connected(spike, metadata):
    (spike / "infra" / ".terraform").mkdir()
    (spike / "infra" / ".terraform" / "terraform.tfstate").write_text(metadata)


@pytest.mark.parametrize("target", OUTPUT_READERS)
def test_output_readers_stop_on_a_checkout_still_on_local_state(target, tmp_path):
    """Terraform metadata for a local backend must not count as connected:
    teardown would otherwise delete data before destroy hit the backend change."""
    spike = copy_spike(tmp_path)
    (spike / "infra" / "terraform.tfstate").write_text("{}")
    connected(spike, LOCAL_BACKEND)
    r = make_in(spike, target, "STEP=status")
    assert r.returncode != 0
    assert "spike-state-migrate" in r.stdout + r.stderr
    assert not [c for c in calls(spike) if c.startswith(("uv", "terraform"))]


@pytest.mark.parametrize("target", OUTPUT_READERS)
def test_output_readers_connect_a_local_backend_checkout_to_s3(target, tmp_path):
    spike = copy_spike(tmp_path)
    connected(spike, LOCAL_BACKEND)
    make_in(spike, target, "STEP=status")
    seen = calls(spike)
    (init,) = [c for c in seen if is_init(c)]
    for opt in BACKEND:
        assert opt in init


def is_init(call):
    return call.startswith("terraform ") and " init " in call


@pytest.mark.parametrize("target", OUTPUT_READERS)
def test_output_readers_skip_init_when_already_on_s3(target, tmp_path):
    spike = copy_spike(tmp_path)
    connected(spike, S3_BACKEND)
    make_in(spike, target, "STEP=status")
    seen = calls(spike)
    assert not [c for c in seen if is_init(c)]
    assert any(c.startswith("uv ") for c in seen)  # and the target itself went on to run


def test_migrate_does_not_trust_keycount(tmp_path):
    """KeyCount is None for an existing state object too: the guard must count
    Contents, or it would let stale local state overwrite the state in S3."""
    mk = (SPIKE / "Makefile").read_text()
    migrate = mk[mk.index("spike-state-migrate:") :].split("\n\n")[0]
    assert "KeyCount" not in migrate
    assert "length(Contents" in migrate
