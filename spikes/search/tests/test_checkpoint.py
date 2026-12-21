import pytest

from searchspike.checkpoint import (
    LocalStore,
    MemoryStore,
    MirroredStore,
    PagedCursor,
    Progress,
    S3Store,
    run_units,
)


def test_memory_store_roundtrip_and_list():
    s = MemoryStore()
    s.put_json("a/1.json", {"x": 1})
    s.put_bytes("a/2.bin", b"z")
    s.put_bytes("b/3", b"")
    assert s.exists("a/1.json")
    assert s.get_json("a/1.json") == {"x": 1}
    assert s.list("a/") == ["a/1.json", "a/2.bin"]
    s.delete("a/2.bin")
    assert not s.exists("a/2.bin")


def test_local_store(tmp_path):
    s = LocalStore(tmp_path)
    s.put_bytes("x/y/z.txt", b"hi")
    assert (tmp_path / "x/y/z.txt").read_bytes() == b"hi"
    assert s.list("x/") == ["x/y/z.txt"]
    with pytest.raises(ValueError):
        s.put_bytes("../escape", b"no")


def test_mirrored_store_writes_both_and_reads_cache_first(tmp_path):
    primary = MemoryStore()
    m = MirroredStore(primary, LocalStore(tmp_path))
    m.put_bytes("k", b"v")
    assert primary.get_bytes("k") == b"v"
    assert (tmp_path / "k").read_bytes() == b"v"
    primary.put_bytes("only-remote", b"r")
    assert m.get_bytes("only-remote") == b"r"
    assert (tmp_path / "only-remote").exists()


def test_run_units_skips_done_and_resumes_after_failure():
    s = MemoryStore()
    calls = []

    def work(i, fail_at=None):
        def fn():
            calls.append(i)
            if i == fail_at:
                raise RuntimeError("boom")
            return f"out{i}".encode()

        return fn

    units = [(f"out/{i}", work(i, fail_at=2)) for i in range(4)]
    with pytest.raises(RuntimeError):
        run_units(s, units)
    assert s.list("out/") == ["out/0", "out/1"]
    calls.clear()
    stats = run_units(s, [(f"out/{i}", work(i)) for i in range(4)])
    assert calls == [2, 3]
    assert stats == {"done": 2, "skipped": 2}


def test_run_units_output_written_last():
    s = MemoryStore()

    def fn():
        assert not s.exists("out/a")
        return b"x"

    run_units(s, [("out/a", fn)])
    assert s.get_bytes("out/a") == b"x"


def test_progress_records_steps():
    s = MemoryStore()
    p = Progress(s)
    p.update("embed", done=8400, total=16685)
    p.update("embed", done=8500)
    p.finish("embed")
    data = s.get_json("state/progress.json")
    assert data["embed"]["done"] == 8500
    assert data["embed"]["total"] == 16685
    assert data["embed"]["finished"] is True
    assert Progress(s).is_finished("embed")
    assert "embed 8,500/16,685" in Progress(s).summary()


def test_paged_cursor_saves_and_resumes():
    s = MemoryStore()
    c = PagedCursor(s, "ddb")
    assert c.load() == (0, None)
    c.save(3, {"pk": {"S": "x"}})
    assert PagedCursor(s, "ddb").load() == (3, {"pk": {"S": "x"}})
    c.complete(4)
    assert PagedCursor(s, "ddb").is_complete()


class FakeS3:
    def __init__(self):
        self.puts = []

    def put_object(self, Bucket, Key, Body):
        self.puts.append(Key)


def test_s3_store_refuses_objects_over_the_single_put_limit(monkeypatch):
    from searchspike import checkpoint

    monkeypatch.setattr(checkpoint, "S3_PUT_MAX_BYTES", 10)
    s3 = FakeS3()
    store = S3Store(s3, "b")
    store.put_bytes("small", b"x" * 10)
    with pytest.raises(ValueError, match=r"big.*11 bytes"):
        store.put_bytes("big", b"x" * 11)
    assert s3.puts == ["small"]
