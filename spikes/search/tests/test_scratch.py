"""Nothing is written outside the managed paths (plan, section 7).

Teardown deletes, and inventory checks, only the repository-local paths in
`AwsCloud.local_paths()`: `data/` among them. Ground truth holds personal-mail
metadata, so every scratch file goes under `data/` and is removed after use;
the system temp directory is never touched.
"""

import io
import re
import tempfile
from pathlib import Path
from types import SimpleNamespace

import pytest

from searchspike import evaluate, paths, pipeline
from searchspike.checkpoint import MemoryStore
from searchspike.enron import download_verified

SRC = Path(__file__).resolve().parent.parent / "searchspike"


@pytest.fixture
def data_dir(tmp_path, monkeypatch):
    """`data/` moved to a test folder; any use of the system temp dir fails."""
    data = tmp_path / "data"
    monkeypatch.setattr(paths, "DATA_DIR", data)

    def forbidden():
        raise AssertionError("wrote to the system temp directory, outside data/")

    monkeypatch.setattr(tempfile, "gettempdir", forbidden)
    monkeypatch.setattr(tempfile, "tempdir", None)
    made: list[Path] = []
    for name in ("mkdtemp", "mkstemp"):
        real = getattr(tempfile, name)

        def wrapped(*a, _real=real, **kw):
            out = _real(*a, **kw)
            made.append(Path(out if isinstance(out, str) else out[1]))
            return out

        monkeypatch.setattr(tempfile, name, wrapped)
    yield data
    for p in made:
        assert data in p.resolve().parents, f"{p} is outside data/"


def _recs():
    return [
        {
            "key": "m1",
            "from": "sam@example.com",
            "to": ["me@example.com"],
            "labels": ["inbox"],
            "date": 1,
            "subject": "s",
        }
    ]


def test_ground_truth_lives_under_data_and_is_removed(data_dir):
    with evaluate.ground_truth(_recs()) as gt:
        path = Path(gt.path)
        assert data_dir in path.resolve().parents
        assert path.exists()
        assert gt.matching({"from": "sam@example.com"}) == {"m1"}
    assert not path.exists()
    assert not any(p.is_file() for p in data_dir.rglob("*"))


def test_ground_truth_removed_when_benchmarking_fails(data_dir):
    with pytest.raises(RuntimeError), evaluate.ground_truth(_recs()):
        raise RuntimeError("bench step failed")
    assert not any(p.is_file() for p in data_dir.rglob("*"))


def test_local_enron_copy_lives_under_data(data_dir, monkeypatch):
    seen = []

    def download_file(bucket, key, dest):
        seen.append(Path(dest))
        Path(dest).write_bytes(b"archive")

    ctx = SimpleNamespace(
        cfg=SimpleNamespace(bucket="b"),
        client=lambda name: SimpleNamespace(download_file=download_file),
    )
    monkeypatch.setattr(pipeline, "verify_archive", lambda *a: None)
    path = pipeline._local_enron(ctx)
    assert seen == [path]
    assert data_dir in path.resolve().parents


def test_fetch_enron_downloads_under_data_and_cleans_up(data_dir, monkeypatch):
    import hashlib

    payload = b"enron archive bytes"
    uploaded = []
    monkeypatch.setattr(pipeline, "_open_https", lambda url: io.BytesIO(payload))
    monkeypatch.setattr(
        pipeline,
        "download_verified",
        lambda opener, url, parent: download_verified(
            opener, url, parent, len(payload), hashlib.sha256(payload).hexdigest()
        ),
    )

    def upload_file(path, bucket, key):
        uploaded.append(Path(path))
        assert Path(path).read_bytes() == payload

    ctx = SimpleNamespace(
        cfg=SimpleNamespace(bucket="b"),
        store=MemoryStore(),
        client=lambda name: SimpleNamespace(upload_file=upload_file),
        progress=SimpleNamespace(finish=lambda name: None),
    )
    pipeline.fetch_enron(ctx)
    assert uploaded and data_dir in uploaded[0].resolve().parents
    assert not any(p.is_file() for p in data_dir.rglob("*"))


def test_no_source_uses_the_system_temp_directory():
    # Every tempfile call must name a folder under data/; none may fall back
    # to the system temp dir or a home-directory cache.
    for py in SRC.glob("*.py"):
        text = py.read_text()
        assert "gettempdir" not in text, py.name
        assert not re.search(r"[\"']/tmp\b", text), py.name
        assert "expanduser" not in text and "Path.home" not in text, py.name
        for call in re.findall(r"tempfile\.\w+\(([^)]*)\)", text):
            assert "dir=" in call, f"{py.name}: tempfile call without dir=: {call}"


def test_data_dir_is_a_managed_local_path():
    from searchspike import aws

    # Teardown deletes, and inventory reports, SPIKE_DIR / "data".
    assert paths.DATA_DIR == aws.SPIKE_DIR / "data"
