"""`make spike-teardown`, in the order the plan gives (section 7).

Every AWS or local action goes through a `cloud` object (see aws_cloud.py for
the real one, tests/fakecloud.py for the fake). With dry_run, only listing
calls are made and each step says what it would delete.
"""

from __future__ import annotations

from collections.abc import Callable
from typing import Any

from .config import CODEBUILD_BATCH_MAX_IDS, S3_DELETE_MAX_KEYS


class TeardownRefused(RuntimeError):
    pass


def _chunks(items: list[Any], n: int) -> list[list[Any]]:
    return [items[i : i + n] for i in range(0, len(items), n)]


class Teardown:
    def __init__(
        self,
        cloud: Any,
        dry_run: bool = False,
        force: bool = False,
        echo: Callable[[str], None] = print,
    ) -> None:
        self.cloud = cloud
        self.dry_run = dry_run
        self.force = force
        self.echo = echo
        self.lines: list[str] = []

    def say(self, text: str) -> None:
        line = ("[dry run] would " if self.dry_run else "") + text
        self.lines.append(line)
        self.echo(line)

    def run(self) -> list[str]:
        self.stop_work()
        self.copy_results()
        self.delete_indexes()
        self.empty_bucket()
        self.delete_builds()
        self.destroy()
        self.delete_local()
        self.delete_state_bucket()
        return self.lines

    def stop_work(self) -> None:
        """Every running execution of the state machine first, so no build
        starts after this; then every running or queued build. A second look
        catches a build an execution started as it was stopped."""
        for execution in self.cloud.running_executions():
            self.say(f"stop run {execution}")
            if not self.dry_run:
                self.cloud.stop_execution(execution)
        stopped: set[str] = set()
        for _ in range(1 if self.dry_run else 2):
            for build in self.cloud.running_builds():
                if build in stopped:
                    continue
                self.say(f"stop build {build}")
                stopped.add(build)
                if not self.dry_run:
                    self.cloud.stop_build(build)

    def copy_results(self) -> None:
        if self.dry_run:
            if self.cloud.results_present():
                self.say("keep the final report already in data/results/")
            else:
                self.say("fetch results; would refuse to go on without a final report")
            return
        self.say("fetch results and build logs to data/results/")
        ok = self.cloud.fetch_results()
        if (not ok or not self.cloud.results_present()) and not self.force:
            raise TeardownRefused(
                "data/results/ has no final report; run `make spike-results`, or FORCE=1"
            )

    def delete_indexes(self) -> None:
        for name in self.cloud.list_indexes():
            self.say(f"delete index {name}")
            if not self.dry_run:
                seconds = self.cloud.delete_index(name)
                self.echo(f"  DeleteIndex {name}: {seconds:.2f} s (M7 account purge)")
        if not self.dry_run and self.cloud.list_indexes():
            raise RuntimeError("vector indexes remain; the vector bucket can't be destroyed")

    def empty_bucket(self) -> None:
        versions = self.cloud.list_object_versions()
        if versions:
            self.say(f"delete {len(versions):,} object versions and delete markers")
            if not self.dry_run:
                for batch in _chunks(versions, S3_DELETE_MAX_KEYS):
                    self.cloud.delete_object_versions(batch)
        for key, upload_id in self.cloud.list_multipart_uploads():
            self.say(f"abort upload {key}")
            if not self.dry_run:
                self.cloud.abort_multipart_upload(key, upload_id)

    def delete_builds(self) -> None:
        builds = self.cloud.list_builds()
        if builds:
            self.say(f"delete {len(builds)} build records")
            if not self.dry_run:
                for batch in _chunks(builds, CODEBUILD_BATCH_MAX_IDS):
                    self.cloud.batch_delete_builds(batch)

    def destroy(self) -> None:
        self.say(
            "terraform destroy (state machine, CodeBuild project, IAM roles, buckets, "
            "log group, budget)"
        )
        if not self.dry_run:
            self.cloud.terraform_destroy()

    def delete_local(self) -> None:
        paths = self.cloud.local_paths()
        if paths:
            self.say(f"delete local data and state: {', '.join(paths)}")
            if not self.dry_run:
                for path in paths:
                    self.cloud.delete_local_path(path)

    def delete_state_bucket(self) -> None:
        """Last, once Terraform has destroyed everything it manages: the bucket
        holding Terraform's state and the stored config (make
        spike-state-bucket made it, outside Terraform). If anything before
        this fails, the state is still in S3 for a rerun."""
        if not self.cloud.state_bucket_exists():
            return
        versions = self.cloud.list_state_versions()
        self.say(
            "delete the Terraform state bucket jmail-spike-tfstate-<account> "
            f"({len(versions):,} object versions and delete markers)"
        )
        if self.dry_run:
            return
        for batch in _chunks(versions, S3_DELETE_MAX_KEYS):
            self.cloud.delete_state_versions(batch)
        for key, upload_id in self.cloud.list_state_uploads():
            self.cloud.abort_state_upload(key, upload_id)
        self.cloud.delete_state_bucket()
