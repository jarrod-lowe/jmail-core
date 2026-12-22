"""Every taggable resource in infra/main.tf carries Name and Application.

Runs without AWS or a provider download: it reads main.tf as text. Each
resource type is classified as taggable or not (from the pinned AWS
provider's schema: a type is taggable when it has `tags_all`), so a new
resource type fails here until someone decides which it is."""

import re
from pathlib import Path

MAIN_TF = Path(__file__).resolve().parents[1] / "infra" / "main.tf"

# Taggable type -> the attribute holding the resource's own name.
TAGGABLE = {
    "aws_s3_bucket": "bucket",
    "aws_s3vectors_vector_bucket": "vector_bucket_name",
    "aws_cloudwatch_log_group": "name",
    "aws_iam_role": "name",
    "aws_codebuild_project": "name",
    "aws_budgets_budget": "name",
    "aws_sfn_state_machine": "name",
}
# No tags in the AWS API (sub-resources of a bucket or role), or not AWS.
UNTAGGABLE = {
    "aws_s3_bucket_public_access_block",
    "aws_s3_bucket_server_side_encryption_configuration",
    "aws_s3_bucket_ownership_controls",
    "aws_s3_bucket_lifecycle_configuration",
    "aws_s3_bucket_policy",
    "aws_iam_role_policy",
    "random_id",
}


def blocks(text, header):
    """(labels, body) for each top-level block whose header matches."""
    out = []
    for m in re.finditer(header, text, re.M):
        depth, i = 1, m.end()
        while depth:
            depth += {"{": 1, "}": -1}.get(text[i], 0)
            i += 1
        out.append((m.groups(), text[m.end() : i - 1]))
    return out


def top_level(body):
    """The body with nested blocks removed: only the block's own arguments."""
    out, depth = [], 0
    for line in body.splitlines():
        if depth == 0:
            out.append(line)
        depth += line.count("{") - line.count("}")
    return "\n".join(out)


def attr(body, name):
    m = re.search(rf"^\s*{re.escape(name)}\s*=\s*(.+?)\s*$", top_level(body), re.M)
    return m.group(1) if m else None


def tags_map(body):
    found = blocks(body, r"^\s*tags\s*=\s*\{")
    assert len(found) == 1, "expected one tags map"
    pairs = re.findall(r'^\s*("?[\w:]+"?)\s*=\s*(.+?)\s*$', found[0][1], re.M)
    return {k.strip('"'): v for k, v in pairs}


TEXT = MAIN_TF.read_text()
RESOURCES = blocks(TEXT, r'^resource\s+"([\w]+)"\s+"([\w]+)"\s*\{')


def test_every_resource_type_is_classified():
    types = {t for (t, _), _ in RESOURCES}
    assert types - TAGGABLE.keys() - UNTAGGABLE == set()


def test_default_tags_carry_application_and_spike_tag():
    (_, provider), *_ = blocks(TEXT, r'^provider\s+"(aws)"\s*\{')
    (_, default), *_ = blocks(provider, r"^\s*default_tags\s*\{()")
    assert tags_map(default) == {"jmail:spike": '"search"', "Application": '"jmail-spike"'}


def test_every_taggable_resource_is_named_after_itself():
    taggable = [(t, n, b) for (t, n), b in RESOURCES if t in TAGGABLE]
    assert {t for t, _, _ in taggable} == TAGGABLE.keys()
    for kind, name, body in taggable:
        own = attr(body, TAGGABLE[kind])
        assert own, f"{kind}.{name} has no {TAGGABLE[kind]}"
        assert tags_map(body) == {"Name": own}, f"{kind}.{name}"
