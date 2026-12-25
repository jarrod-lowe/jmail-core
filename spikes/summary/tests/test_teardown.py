import pytest
from fakeaws import ACCOUNT, Aws

from summaryspike.safety import SafeError
from summaryspike.store import LocalStore, S3Store
from summaryspike.teardown import inventory, teardown


@pytest.fixture
def world(tmp_path):
    aws = Aws([], {}, {"threads/t1.json": b"mail", "ledger.json": b"{}"})
    for name in ("data/enron/x", "infra/terraform.tfstate", "results/report.md"):
        path = tmp_path / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("x")
    return aws, tmp_path


def test_everything_goes_but_the_totals(world, capsys):
    aws, root = world
    teardown(aws, aws.bucket, ACCOUNT, root)
    assert not aws.exists and not aws.objects
    assert not (root / "data").exists() and not (root / "infra/terraform.tfstate").exists()
    assert (root / "results/report.md").exists()
    inventory(aws, aws, aws.bucket, ACCOUNT, root)
    assert "Nothing is left." in capsys.readouterr().out
    teardown(aws, aws.bucket, ACCOUNT, root)  # again is fine


def test_a_dry_run_deletes_nothing(world, capsys):
    aws, root = world
    teardown(aws, aws.bucket, ACCOUNT, root, dry_run=True)
    assert aws.exists and len(aws.objects) == 2 and (root / "data").exists()
    assert "would delete the bucket and its 2 objects" in capsys.readouterr().out
    with pytest.raises(SafeError, match="left"):
        inventory(aws, aws, aws.bucket, ACCOUNT, root)


def test_another_projects_bucket_is_left_alone(world):
    aws, root = world
    aws.tags = {"Application": "something-else"}
    with pytest.raises(SafeError, match="isn't tagged"):
        teardown(aws, aws.bucket, ACCOUNT, root)
    assert aws.exists and aws.objects and (root / "data").exists()


def test_the_report_comes_first(world):
    aws, root = world
    (root / "results/report.md").unlink()
    with pytest.raises(SafeError, match="make report"):
        teardown(aws, aws.bucket, ACCOUNT, root)
    teardown(aws, aws.bucket, ACCOUNT, root, force=True)
    assert not aws.exists


@pytest.mark.parametrize("kind", ["s3", "local"])
def test_stores(kind, tmp_path):
    aws = Aws([], {})
    store = S3Store(aws, aws.bucket, ACCOUNT) if kind == "s3" else LocalStore(tmp_path / "x")
    assert store.get("a/b.json") is None and store.list("") == []
    store.put_json("a/b.json", {"n": "é"})
    assert store.get_json("a/b.json") == {"n": "é"} and store.list("a/") == ["a/b.json"]
    store.delete("a/b.json")
    assert store.get_json("a/b.json", 5) == 5


@pytest.mark.parametrize("dry_run", [True, False])
def test_the_total_spent_is_said_before_the_ledger_goes(world, capsys, dry_run):
    aws, root = world
    aws.objects["ledger.json"] = b'{"usd": 6.121, "open": {"a": 0.5}}'
    aws.trouble["list_object_versions"] = RuntimeError("stop")
    with pytest.raises(RuntimeError):
        teardown(aws, aws.bucket, ACCOUNT, root, dry_run=dry_run)
    out = capsys.readouterr().out
    assert "Spent in all: $6.63" in out and "CAP_USD" in out  # rounded up


def test_no_ledger_is_said_too(world, capsys):
    aws, root = world
    del aws.objects["ledger.json"]
    teardown(aws, aws.bucket, ACCOUNT, root)
    assert "no ledger" in capsys.readouterr().out and not aws.exists
