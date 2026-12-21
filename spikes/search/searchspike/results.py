"""Copy results and build logs from AWS to data/results/ (`make spike-results`)."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from .config import CODEBUILD_BATCH_MAX_IDS


def fetch_results(sess: Any, bucket: str, dest: Path, project: str, log_group: str) -> int:
    s3 = sess.client("s3")
    count = 0
    for page in s3.get_paginator("list_objects_v2").paginate(Bucket=bucket, Prefix="results/"):
        for obj in page.get("Contents", []):
            target = (dest / obj["Key"].removeprefix("results/")).resolve()
            if dest.resolve() not in target.parents:
                raise ValueError(f"unexpected key {obj['Key']}")
            target.parent.mkdir(parents=True, exist_ok=True)
            s3.download_file(bucket, obj["Key"], str(target))
            count += 1
    cb = sess.client("codebuild")
    logs = sess.client("logs")
    ids = cb.list_builds_for_project(projectName=project).get("ids", [])
    if ids:
        logdir = dest / "logs"
        logdir.mkdir(parents=True, exist_ok=True)
        for build in cb.batch_get_builds(ids=ids[:CODEBUILD_BATCH_MAX_IDS]).get("builds", []):
            stream = build.get("logs", {}).get("streamName")
            if not stream:
                continue
            lines, token = [], None
            while True:
                kw = {"logGroupName": log_group, "logStreamName": stream, "startFromHead": True}
                if token:
                    kw["nextToken"] = token
                resp = logs.get_log_events(**kw)
                lines += [e["message"] for e in resp["events"]]
                if resp.get("nextForwardToken") == token or not resp["events"]:
                    break
                token = resp["nextForwardToken"]
            (logdir / f"{build['id'].split(':')[-1]}.log").write_text("".join(lines))
    return count
