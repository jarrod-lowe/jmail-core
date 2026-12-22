import json

from searchspike.queries import MAX_ATTEMPTS, STYLES, generate_known_item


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


def test_gives_up_after_two_attempts():
    # Attempts 3 and 4 cost about half the calls for few acceptances: two, then
    # another target is drawn.
    assert MAX_ATTEMPTS == 2
    llm = FakeLlm([json.dumps({"query": "replace the kitchen tap"})] * 4)
    q = generate_known_item(
        llm, TARGET, "meaning", neighbours=[], rare=set(), validate_filters=lambda f, t: True
    )
    assert q is None
    assert len(llm.prompts) == 2


def test_cache_keys_are_unchanged():
    # Replies already paid for are kept under these keys: a change would pay again.
    llm = FakeLlm([json.dumps({"query": "replace the kitchen tap"})] * 2)
    generate_known_item(llm, TARGET, "sender", [], set(), lambda f, t: True)
    assert [k for k, _ in llm.prompts] == ["ki:t1:sender:1", "ki:t1:sender:2"]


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


def test_model_sees_only_the_indexed_codes():
    # A record over the 100 KB metadata limit has its codes cut: a code the
    # index dropped can't be offered to the model as a query.
    from searchspike.metadata import indexed_view

    codes = " ".join(f"C{i:06d}" for i in range(12000))
    t = dict(TARGET, body="w " * 30000, codes=codes)
    kept = indexed_view(t)["codes"]
    assert len(kept) < len(codes)
    llm = FakeLlm([json.dumps({"query": "C000001"})])
    generate_known_item(llm, t, "codes", [], set(), lambda f, t: True)
    prompt = llm.prompts[0][1]
    assert kept in prompt
    assert codes.split()[-1] not in prompt


def test_filters_are_validated_against_the_indexed_recipients():
    from searchspike.metadata import indexed_view

    many = [f"person{i:05d}@example.com" for i in range(3000)]
    t = dict(TARGET, to=many)
    dropped = many[-1]
    assert dropped not in indexed_view(t)["to"]
    seen = []
    llm = FakeLlm([json.dumps({"query": "tap", "filters": {"person": dropped}})] * 4)
    generate_known_item(llm, t, "filters", [], set(), lambda f, tg: seen.append(tg) or False)
    assert dropped not in seen[0]["to"]


def test_sender_names_are_exempt_as_the_guard_tokenises_them():
    t = dict(TARGET, from_name="O'Brien, Jane", body="the plumber quoted $250. O'Brien")
    llm = FakeLlm([json.dumps({"query": "O'Brien about the sink repair price"})])
    q = generate_known_item(llm, t, "sender", [], {"o'brien"}, lambda f, t: True)
    assert q is not None and q["attempts"] == 1
