"""An in-memory stand-in for the AWS side of teardown and inventory."""

from typing import ClassVar


class FakeCloud:
    MUTATORS: ClassVar[set[str]] = {
        "stop_build",
        "fetch_results",
        "delete_index",
        "delete_object_versions",
        "abort_multipart_upload",
        "batch_delete_builds",
        "terraform_destroy",
        "delete_local_path",
        "stop_execution",
    }

    def __init__(self):
        self.calls = []
        self.running = ["b-running"]
        self.results = False
        self.fetch_ok = True
        self.indexes = ["spike-main", "spike-m9"]
        self.index_delete_sticks = True
        self.versions = [(f"k{i}", f"v{i}") for i in range(2500)]
        self.uploads = [("raw/enron.tgz", "u1")]
        self.builds = ["b-old-1", "b-old-2", "b-running"]
        self.tf_resources = [
            "state-machine",
            "codebuild",
            "role",
            "bucket",
            "vector-bucket",
            "logs",
            "budget",
        ]
        self.local = ["infra/terraform.tfstate", "infra/.terraform", "data"]
        self.tagged = []
        self.extra = {}
        self.executions = ["arn:exec:stage1-20261223T101500Z"]
        self.queue_after_stop = []  # a build a stopping execution started

    def _log(self, name, *args):
        self.calls.append(name)

    # teardown
    def running_builds(self):
        self._log("running_builds")
        return list(self.running)

    def running_executions(self):
        self._log("running_executions")
        return list(self.executions) if "state-machine" in self.tf_resources else []

    def stop_execution(self, arn):
        self._log("stop_execution")
        self.executions.remove(arn)

    def stop_build(self, build_id):
        self._log("stop_build")
        self.running.remove(build_id)
        self.running += self.queue_after_stop
        self.queue_after_stop = []

    def fetch_results(self):
        self._log("fetch_results")
        if self.fetch_ok:
            self.results = True
        return self.fetch_ok

    def results_present(self):
        self._log("results_present")
        return self.results

    def list_indexes(self):
        self._log("list_indexes")
        return list(self.indexes)

    def delete_index(self, name):
        self._log("delete_index")
        if self.index_delete_sticks:
            self.indexes.remove(name)
        return 1.5

    def list_object_versions(self):
        self._log("list_object_versions")
        return list(self.versions)

    def delete_object_versions(self, batch):
        self._log("delete_object_versions")
        assert len(batch) <= 1000
        gone = set(batch)
        self.versions = [v for v in self.versions if v not in gone]

    def list_multipart_uploads(self):
        self._log("list_multipart_uploads")
        return list(self.uploads)

    def abort_multipart_upload(self, key, upload_id):
        self._log("abort_multipart_upload")
        self.uploads.remove((key, upload_id))

    def list_builds(self):
        self._log("list_builds")
        return list(self.builds)

    def batch_delete_builds(self, ids):
        self._log("batch_delete_builds")
        assert len(ids) <= 100
        self.builds = [b for b in self.builds if b not in ids]

    def terraform_destroy(self):
        self._log("terraform_destroy")
        assert not self.indexes, "vector bucket must be empty before destroy"
        assert not self.versions, "bucket must be empty before destroy"
        self.tf_resources = []

    def local_paths(self):
        self._log("local_paths")
        return list(self.local)

    def delete_local_path(self, path):
        self._log("delete_local_path")
        self.local.remove(path)

    # inventory
    def tagged_resources(self):
        return list(self.tagged)

    def resource_exists(self, arn):
        return arn in self.extra.get("live_arns", [])

    def state_machines(self):
        return ["jmail-spike-search"] if "state-machine" in self.tf_resources else []

    def codebuild_projects(self):
        return ["jmail-spike-search"] if "codebuild" in self.tf_resources else []

    def builds_for_project(self):
        return list(self.builds) if "codebuild" in self.tf_resources else []

    def iam_roles(self):
        names = ["jmail-spike-search-codebuild", "jmail-spike-search-orchestrator"]
        return names if "role" in self.tf_resources else []

    def bucket_exists(self):
        return "bucket" in self.tf_resources

    def vector_buckets(self):
        return ["jmail-spike-search-abc"] if "vector-bucket" in self.tf_resources else []

    def vector_indexes(self, bucket):
        return list(self.indexes)

    def log_groups(self):
        return ["/aws/codebuild/jmail-spike-search"] if "logs" in self.tf_resources else []

    def budgets(self):
        return ["jmail-spike-search"] if "budget" in self.tf_resources else []

    def bedrock_jobs(self):
        return self.extra.get("bedrock_jobs", [])

    def ssm_parameters(self):
        return self.extra.get("ssm", [])
