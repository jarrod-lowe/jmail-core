"""Remove everything the spike made: the bucket, whatever Terraform's local state
says, and local copies. Only results/ (totals) stays."""

from __future__ import annotations

import math
import shutil
from pathlib import Path
from typing import Any

from botocore.exceptions import ClientError

from .bedrock import Ledger
from .safety import SafeError, say
from .store import S3Store

TAG = ("Application", "jmail-spike")
LOCAL = ["data", "infra/.terraform", "infra/terraform.tfstate", "infra/terraform.tfstate.backup"]
LOCAL += ["infra/tfplan"]


def bucket_exists(s3: Any, bucket: str, account: str) -> bool:
    try:
        s3.head_bucket(Bucket=bucket, ExpectedBucketOwner=account)
        return True
    except ClientError as exc:
        if exc.response["ResponseMetadata"]["HTTPStatusCode"] == 404:
            return False
        raise


def _local(root: Path) -> list[Path]:
    return [root / p for p in LOCAL if (root / p).exists()]


def _say_spent(s3: Any, bucket: str, account: str) -> None:
    """The ledger goes with the bucket, so this is the last chance to see its total."""
    ledger = S3Store(s3, bucket, account).get_json(Ledger.KEY)
    if ledger is None:
        say("There is no ledger in the bucket, so no record of any spending.")
        return
    spent = ledger.get("usd", 0.0) + sum(ledger.get("open", {}).values())
    cents = math.ceil(round(spent * 100, 6))
    say(f"Spent in all: ${cents / 100:.2f}. Before another run, take it off CAP_USD in config.py.")


def teardown(
    s3: Any, bucket: str, account: str, root: Path, dry_run: bool = False, force: bool = False
) -> None:
    would = "[dry run] would " if dry_run else ""
    if not (root / "results" / "look.txt").exists() and not force and not dry_run:
        raise SafeError("there is no results/look.txt: run `make look-tally`, or add FORCE=1")
    if bucket_exists(s3, bucket, account):
        where = {"Bucket": bucket, "ExpectedBucketOwner": account}
        tags = {t["Key"]: t["Value"] for t in s3.get_bucket_tagging(**where)["TagSet"]}
        if tags.get(TAG[0]) != TAG[1]:
            raise SafeError("the bucket isn't tagged as the spike's: nothing was deleted")
        _say_spent(s3, bucket, account)
        n = 0
        for page in s3.get_paginator("list_object_versions").paginate(**where):
            found = [
                {"Key": v["Key"], "VersionId": v["VersionId"]}
                for v in [*page.get("Versions", []), *page.get("DeleteMarkers", [])]
            ]
            n += len(found)
            if found and not dry_run:
                out = s3.delete_objects(**where, Delete={"Objects": found, "Quiet": True})
                if out.get("Errors"):
                    raise SafeError(f"{len(out['Errors'])} objects couldn't be deleted")
        say(f"{would}delete the bucket and its {n:,} objects")
        if not dry_run:
            s3.delete_bucket(**where)
    else:
        say("The bucket is already gone.")
    for path in _local(root):
        say(f"{would}delete {path.relative_to(root)}")
        if not dry_run:
            shutil.rmtree(path) if path.is_dir() else path.unlink()


def inventory(s3: Any, tagging: Any, bucket: str, account: str, root: Path) -> None:
    """What is left. Says so, and fails, if anything is."""
    left = [f"local {p.relative_to(root)}" for p in _local(root)]
    if bucket_exists(s3, bucket, account):
        left.append("the bucket")
    pages = tagging.get_paginator("get_resources").paginate(
        TagFilters=[{"Key": TAG[0], "Values": [TAG[1]]}]
    )
    # The tagging API can go on listing a deleted bucket for a while.
    others = sum(
        not r["ResourceARN"].endswith(f":{bucket}")
        for page in pages
        for r in page["ResourceTagMappingList"]
    )
    if others:
        left.append(f"{others} other resources tagged {TAG[0]}={TAG[1]}")
    for item in left:
        say(f"Still there: {item}")
    if left:
        raise SafeError(f"{len(left)} things are left")
    say("Nothing is left.")
