"""`make spike-inventory`: list anything still tagged or named for the spike."""

from __future__ import annotations

from typing import Any


def run_inventory(cloud: Any) -> list[str]:
    found: list[str] = []
    # The tagging API can lag after deletion, so each hit is re-checked.
    for arn in cloud.tagged_resources():
        if cloud.resource_exists(arn):
            found.append(f"tagged resource still exists: {arn}")
    found += [f"state machine {m}" for m in cloud.state_machines()]
    found += [f"run still going: {e}" for e in cloud.running_executions()]
    found += [f"CodeBuild project {p}" for p in cloud.codebuild_projects()]
    found += [f"build still running or queued: {b}" for b in cloud.running_builds()]
    builds = cloud.builds_for_project()
    if builds:
        found.append(f"{len(builds)} CodeBuild build records")
    found += [f"IAM role {r} (path /jmail-spike/)" for r in cloud.iam_roles()]
    if cloud.bucket_exists():
        found.append("S3 bucket jmail-spike-search-<account> still exists")
    for vb in cloud.vector_buckets():
        found.append(f"vector bucket {vb}")
        found += [f"vector index {i} in {vb}" for i in cloud.vector_indexes(vb)]
    found += [f"log group {g}" for g in cloud.log_groups()]
    found += [f"budget {b}" for b in cloud.budgets()]
    found += [f"Bedrock batch job {j} (none should exist)" for j in cloud.bedrock_jobs()]
    found += [f"SSM parameter {p} (none should exist)" for p in cloud.ssm_parameters()]
    found += [f"local leftover {p}" for p in cloud.local_paths()]
    if cloud.state_bucket_exists():
        found.append("Terraform state bucket jmail-spike-tfstate-<account> still exists")
    return found
