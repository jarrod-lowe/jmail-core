import pytest

from searchspike.inventory import run_inventory
from searchspike.teardown import Teardown, TeardownRefused

from .fakecloud import FakeCloud


def first(calls, name):
    return calls.index(name)


def test_full_teardown_order():
    c = FakeCloud()
    Teardown(c).run()
    order = [
        "stop_execution",
        "stop_build",
        "fetch_results",
        "delete_index",
        "delete_object_versions",
        "batch_delete_builds",
        "terraform_destroy",
        "delete_local_path",
        "delete_state_versions",
        "delete_state_bucket",
    ]
    positions = [first(c.calls, n) for n in order]
    assert positions == sorted(positions), c.calls
    assert not c.executions and not c.running and not c.indexes and not c.versions and not c.uploads
    assert not c.builds and not c.tf_resources and not c.local
    assert not c.state_bucket and not c.state_versions and not c.state_uploads
    assert c.calls[-1] == "delete_state_bucket"  # the state goes last


def test_dry_run_changes_nothing_and_says_what_it_would_do():
    c = FakeCloud()
    c.results = True
    lines = Teardown(c, dry_run=True).run()
    assert not set(c.calls) & FakeCloud.MUTATORS
    text = "\n".join(lines)
    for expected in (
        "stop run arn:exec:stage1-20261223T101500Z",
        "stop build b-running",
        "delete index spike-main",
        "delete 2,500 object versions",
        "abort upload raw/enron.tgz",
        "delete 3 build records",
        "terraform destroy",
        "delete local data",
        "delete the Terraform state bucket jmail-spike-tfstate-<account>",
        "4 object versions and delete markers",
    ):
        assert expected in text, text
    assert c.executions and c.indexes and c.versions and c.tf_resources
    assert c.state_bucket and c.state_versions


def test_dry_run_reports_missing_results_but_does_not_refuse():
    c = FakeCloud()
    lines = Teardown(c, dry_run=True).run()
    assert any("would refuse" in x for x in lines)


def test_refuses_without_results_unless_forced():
    c = FakeCloud()
    c.fetch_ok = False
    with pytest.raises(TeardownRefused):
        Teardown(c).run()
    # nothing destructive happened after the refusal, and logs are kept
    assert "delete_index" not in c.calls and "terraform_destroy" not in c.calls
    c2 = FakeCloud()
    c2.fetch_ok = False
    Teardown(c2, force=True).run()
    assert not c2.tf_resources


def test_index_that_will_not_delete_stops_before_destroy():
    c = FakeCloud()
    c.index_delete_sticks = False
    with pytest.raises(RuntimeError, match="indexes"):
        Teardown(c).run()
    assert "terraform_destroy" not in c.calls


def test_rerun_after_partial_teardown_is_safe():
    c = FakeCloud()
    c.indexes, c.versions, c.running, c.executions = [], [], [], []
    Teardown(c).run()
    assert not c.tf_resources


def test_inventory_clean_after_teardown():
    c = FakeCloud()
    Teardown(c).run()
    findings = run_inventory(c)
    assert findings == []


def test_inventory_finds_everything_before_teardown():
    c = FakeCloud()
    findings = "\n".join(run_inventory(c))
    for needle in (
        "state machine jmail-spike-search",
        "run still going: arn:exec:",
        "jmail-spike-search",
        "build records",
        "jmail-spike-search-orchestrator",
        "IAM role",
        "bucket",
        "vector bucket",
        "index spike-main",
        "log group",
        "budget",
        "infra/terraform.tfstate",
        "data",
    ):
        assert needle in findings, needle


def test_inventory_rechecks_tagging_api_hits():
    c = FakeCloud()
    Teardown(c).run()
    c.tagged = ["arn:aws:s3:::stale", "arn:aws:logs:live"]
    c.extra["live_arns"] = ["arn:aws:logs:live"]
    findings = run_inventory(c)
    assert findings == ["tagged resource still exists: arn:aws:logs:live"]


def test_inventory_checks_never_created_kinds():
    c = FakeCloud()
    Teardown(c).run()
    c.extra["bedrock_jobs"] = ["jmail-spike-x"]
    c.extra["ssm"] = ["/jmail-spike/x"]
    assert len(run_inventory(c)) == 2


def test_teardown_deletes_confirmation_indexes():
    c = FakeCloud()
    names = ["spike-main", "spike-confirm-a", "spike-confirm-b"]
    c.indexes = list(names)
    lines = Teardown(c).run()
    assert not c.indexes
    for name in names:
        assert any(f"delete index {name}" in line for line in lines), name


def test_inventory_finds_leftover_confirmation_indexes():
    c = FakeCloud()
    c.indexes = ["spike-confirm-a", "spike-confirm-b"]
    findings = "\n".join(run_inventory(c))
    assert "index spike-confirm-a" in findings and "index spike-confirm-b" in findings


def test_local_paths_cover_every_terraform_state_file(tmp_path, monkeypatch):
    from searchspike import aws

    monkeypatch.setattr(aws, "SPIKE_DIR", tmp_path)
    (tmp_path / "infra").mkdir()
    for name in (
        "terraform.tfstate",
        "terraform.tfstate.backup",
        "terraform.tfstate.1767225600.backup",
    ):
        (tmp_path / "infra" / name).write_text("{}")
    (tmp_path / "data" / "scratch").mkdir(parents=True)
    cloud = aws.AwsCloud.__new__(aws.AwsCloud)
    assert sorted(cloud.local_paths()) == [
        "data",
        "infra/terraform.tfstate",
        "infra/terraform.tfstate.1767225600.backup",
        "infra/terraform.tfstate.backup",
    ]


def test_teardown_stops_runs_before_builds():
    c = FakeCloud()
    Teardown(c).run()
    assert first(c.calls, "stop_execution") < first(c.calls, "running_builds")


def test_teardown_stops_a_build_a_stopping_run_started():
    c = FakeCloud()
    c.queue_after_stop = ["b-next"]
    Teardown(c).run()
    assert c.calls.count("stop_build") == 2 and not c.running


def test_dry_run_stops_nothing():
    c = FakeCloud()
    Teardown(c, dry_run=True).run()
    assert "stop_execution" not in c.calls and "stop_build" not in c.calls


def test_inventory_finds_a_running_build():
    c = FakeCloud()
    findings = "\n".join(run_inventory(c))
    assert "running or queued: b-running" in findings


def test_state_stays_in_s3_when_destroy_fails():
    c = FakeCloud()
    c.destroy_fails = True
    with pytest.raises(RuntimeError, match="destroy"):
        Teardown(c).run()
    assert c.state_bucket and len(c.state_versions) == 4
    assert "delete_state_versions" not in c.calls and "delete_state_bucket" not in c.calls


def test_state_stays_in_s3_when_teardown_refuses():
    c = FakeCloud()
    c.fetch_ok = False
    with pytest.raises(TeardownRefused):
        Teardown(c).run()
    assert c.state_bucket and len(c.state_versions) == 4


def test_rerun_after_the_state_bucket_is_gone_is_safe():
    c = FakeCloud()
    Teardown(c).run()
    lines = Teardown(c).run()
    assert not any("state bucket" in line for line in lines)


def test_inventory_finds_the_state_bucket():
    c = FakeCloud()
    c.tf_resources = []
    findings = run_inventory(c)
    assert any("Terraform state bucket jmail-spike-tfstate-<account>" in f for f in findings)


class StubS3:
    """Records S3 calls; buckets in `live` exist."""

    class exceptions:
        class ClientError(Exception):
            pass

    def __init__(self, live):
        self.live = set(live)
        self.calls = []

    def head_bucket(self, Bucket, ExpectedBucketOwner):
        self.calls.append(("head_bucket", Bucket))
        if Bucket not in self.live:
            raise self.exceptions.ClientError(Bucket)

    def delete_bucket(self, Bucket, ExpectedBucketOwner):
        self.calls.append(("delete_bucket", Bucket))
        self.live.discard(Bucket)


def stub_cloud(live):
    from searchspike import aws

    cloud = aws.AwsCloud.__new__(aws.AwsCloud)
    cloud.account = "111111111111"
    cloud.bucket = "jmail-spike-search-111111111111"
    cloud.state_bucket = "jmail-spike-tfstate-111111111111"
    cloud.s3 = StubS3(live)
    return cloud


def test_aws_state_bucket_is_named_for_the_account():
    cloud = stub_cloud(["jmail-spike-tfstate-111111111111"])
    assert cloud.state_bucket_exists()
    cloud.delete_state_bucket()
    assert ("delete_bucket", "jmail-spike-tfstate-111111111111") in cloud.s3.calls
    assert not cloud.state_bucket_exists()


def test_aws_tagged_bucket_is_rechecked_by_its_own_name():
    # The tagging API lists the state bucket too; with the spike bucket gone,
    # a hit on the state bucket must still count as found.
    cloud = stub_cloud(["jmail-spike-tfstate-111111111111"])
    assert cloud.resource_exists("arn:aws:s3:::jmail-spike-tfstate-111111111111")
    assert not cloud.resource_exists("arn:aws:s3:::jmail-spike-search-111111111111")
