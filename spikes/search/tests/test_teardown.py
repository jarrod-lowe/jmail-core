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
    ]
    positions = [first(c.calls, n) for n in order]
    assert positions == sorted(positions), c.calls
    assert not c.executions and not c.running and not c.indexes and not c.versions and not c.uploads
    assert not c.builds and not c.tf_resources and not c.local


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
    ):
        assert expected in text, text
    assert c.executions and c.indexes and c.versions and c.tf_resources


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
