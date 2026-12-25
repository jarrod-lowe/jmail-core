"""infra/main.tf and the Makefile, read as text: no AWS."""

import os
import re
import subprocess
from pathlib import Path

import pytest

from summaryspike.cli import OWNER, PLAIN, STEPS

ROOT = Path(__file__).resolve().parents[1]
TF = (ROOT / "infra" / "main.tf").read_text()
MAKE = (ROOT / "Makefile").read_text()


def test_one_private_encrypted_https_only_bucket_that_expires():
    kinds = re.findall(r'^resource "(\w+)"', TF, re.M)
    assert kinds.count("aws_s3_bucket") == 1 and all(k.startswith("aws_s3_bucket") for k in kinds)
    blocks = ("block_public_acls", "block_public_policy", "ignore_public_acls")
    for setting in (*blocks, "restrict_public_buckets"):
        assert re.search(rf"{setting}\s+= true", TF)
    assert "sse_algorithm" in TF and '"aws:SecureTransport" = "false"' in TF
    assert re.search(r"expiration \{\s+days = 30", TF)


def test_tags_and_name():
    assert re.search(r'default_tags \{\s+tags = \{\s+Application = "jmail-spike"', TF)
    assert "Name = local.bucket" in TF and '"jmail-spike-summary-${' in TF


def test_nothing_personal_can_be_committed():
    for path in ("data/enron/x", "results/report.md", "infra/terraform.tfstate", "infra/tfplan"):
        done = subprocess.run(["git", "check-ignore", "-q", path], cwd=ROOT, check=False)
        assert done.returncode == 0, path


def test_a_target_for_every_command():
    listed = re.search(r"^COMMANDS := (.*?)\n\n", MAKE, re.S | re.M)[1]
    assert set(PLAIN) | set(STEPS) | set(OWNER) == set(listed.split()) - {"\\"}


@pytest.mark.parametrize("code", [0, 3])
@pytest.mark.parametrize("target", ["plan", "infra"])
def test_the_account_id_is_masked_and_terraforms_failure_is_kept(target, code, tmp_path):
    (tmp_path / "Makefile").write_text(MAKE)
    (tmp_path / "infra").mkdir()
    (tmp_path / "infra" / "tfplan").write_text("x")
    fake = tmp_path / "bin" / "terraform"
    fake.parent.mkdir()
    fake.write_text(
        '#!/bin/sh\necho "bucket-111122223333 $2"\necho "arn:444455556666:x" >&2\n'
        f'[ "$2" = init ] || exit {code}\n'
    )
    fake.chmod(0o755)
    env = {**os.environ, "PATH": f"{fake.parent}:{os.environ['PATH']}"}
    done = subprocess.run(
        ["make", target], cwd=tmp_path, env=env, capture_output=True, text=True, check=False
    )
    shown = done.stdout + done.stderr
    assert "111122223333" not in shown and "444455556666" not in shown
    assert "bucket-************" in done.stdout and (done.returncode != 0) == (code != 0)
    assert (tmp_path / "infra" / "tfplan").exists() == (target == "plan" or code != 0)
