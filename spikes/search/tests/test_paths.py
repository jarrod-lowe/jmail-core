"""Everything that depends on the vectors is keyed by vector mode (plan, section 3)."""

import pytest

from searchspike import paths


@pytest.mark.parametrize(
    "vectors,set_name,mode",
    [
        ("real", "jmap", "real"),
        ("synthetic", "jmap", "real"),  # personal vectors are always real
        ("synthetic", "needles", "real"),
        ("synthetic", "enron-a", "synthetic"),
        ("real", "enron-b", "real"),
    ],
)
def test_set_mode(vectors, set_name, mode):
    assert paths.set_mode(vectors, set_name) == mode


@pytest.mark.parametrize(
    "vectors,stage,mode",
    [
        ("synthetic", "stage1", "real"),
        ("synthetic", "stage2a", "synthetic"),
        ("real", "stage2b", "real"),
        ("real", "confirm-a", "real"),
    ],
)
def test_run_mode(vectors, stage, mode):
    assert paths.run_mode(vectors, stage) == mode


def test_confirm_must_be_real():
    with pytest.raises(ValueError):
        paths.run_mode("synthetic", "confirm-b")


def test_modes_never_share_a_key():
    for fn, args in [
        (paths.vector_key, ("enron-a", "shard-00000", 3)),
        (paths.loaded_key, ("spike-main", "enron-a", "shard-00000", 3)),
        (paths.results_key, ("stage2a", "m1.json")),
        (paths.queries_key, ("stage2a", "known-item.json")),
        (paths.llm_prefix, ("stage2a",)),
    ]:
        real, synth = fn("real", *args), fn("synthetic", *args)
        assert real != synth
        assert "vectors=real" in real and "vectors=synthetic" in synth


def test_prefixes_contain_their_keys():
    assert paths.vector_key("real", "jmap", "shard-00001", 2).startswith(
        paths.vector_prefix("real", "jmap")
    )
    assert paths.loaded_key("real", "spike-confirm-a", "jmap", "s", 0).startswith(
        paths.loaded_prefix("real", "spike-confirm-a", "jmap")
    )
    assert paths.vector_prefix("real", "enron-a") != paths.vector_prefix("real", "enron-a2")[:-1]


def test_index_is_in_loaded_markers():
    a = paths.loaded_key("real", "spike-main", "jmap", "s", 0)
    b = paths.loaded_key("real", "spike-confirm-a", "jmap", "s", 0)
    assert a != b


@pytest.mark.parametrize(
    "stage,qstage",
    [
        ("stage1", "stage1"),
        ("stage2a", "stage2a"),
        ("stage2b", "stage2a"),
        ("confirm-a", "stage2a"),
        ("confirm-b", "stage2a"),
    ],
)
def test_enron_queries_come_from_step_a_in_the_same_mode(stage, qstage):
    assert paths.query_stage(stage) == qstage


def test_confirm_index_and_sets():
    assert paths.confirm_index("confirm-a") == "spike-chunks-confirm-a"
    assert paths.confirm_index("confirm-b") == "spike-chunks-confirm-b"
    assert paths.confirm_index("stage2a") is None
