import json

from searchspike.queries import STYLES, generate_known_item


class FakeLlm:
    def __init__(self, replies):
        self.replies = list(replies)
        self.prompts = []

    def complete(self, prompt, cache_key):
        self.prompts.append((cache_key, prompt))
        return self.replies.pop(0)


TARGET = {
    "key": "t1",
    "subject": "Quote for kitchen tap",
    "body": "the plumber quoted $250",
    "from": "sam@x.com",
    "from_name": "Sam",
    "date": 1741035600,
    "labels": ["inbox"],
    "codes": "250",
}


def test_styles():
    assert set(STYLES) == {"keyword", "paraphrase", "meaning", "sender", "filters", "codes"}


def test_guarded_style_retries_then_accepts():
    llm = FakeLlm(
        [
            json.dumps({"query": "replace the kitchen tap"}),
            json.dumps({"query": "sink faucet repair cost"}),
        ]
    )
    q = generate_known_item(
        llm,
        TARGET,
        "paraphrase",
        neighbours=["Lunch"],
        rare=set(),
        validate_filters=lambda f, t: True,
    )
    assert q["query"] == "sink faucet repair cost"
    assert q["attempts"] == 2
    assert q["rejections"] == 1
    assert len({k for k, _ in llm.prompts}) == 2  # distinct cache keys per attempt


def test_gives_up_after_three_regenerations():
    llm = FakeLlm([json.dumps({"query": "replace the kitchen tap"})] * 4)
    q = generate_known_item(
        llm, TARGET, "meaning", neighbours=[], rare=set(), validate_filters=lambda f, t: True
    )
    assert q is None
    assert len(llm.prompts) == 4


def test_keyword_style_may_copy():
    llm = FakeLlm([json.dumps({"query": "kitchen tap quote"})])
    q = generate_known_item(
        llm, TARGET, "keyword", neighbours=[], rare=set(), validate_filters=lambda f, t: True
    )
    assert q["query"] == "kitchen tap quote"


def test_filters_style_validated_against_ground_truth():
    bad = {"query": "tap", "filters": {"person": "zz@x.com"}}
    good = {
        "query": "tap",
        "filters": {"person": "sam@x.com", "after": "2025-01-01", "before": "2025-06-01"},
    }
    llm = FakeLlm([json.dumps(bad), json.dumps(good)])
    q = generate_known_item(
        llm,
        TARGET,
        "filters",
        neighbours=[],
        rare=set(),
        validate_filters=lambda f, t: f.get("person") == t["from"],
    )
    assert q["filters"]["person"] == "sam@x.com"


def test_codes_style_without_codes_is_skipped():
    llm = FakeLlm([])
    t = dict(TARGET, codes="")
    assert generate_known_item(llm, t, "codes", [], set(), lambda f, t: True) is None
    assert llm.prompts == []


def test_bad_json_counts_as_rejection():
    llm = FakeLlm(["nonsense", json.dumps({"query": "faucet fix price"})])
    q = generate_known_item(llm, TARGET, "meaning", [], set(), lambda f, t: True)
    assert q["query"] == "faucet fix price"
