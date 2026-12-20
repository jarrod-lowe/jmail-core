from searchspike.leakage import check_leakage, content_words

TARGET_SUBJECT = "Quote for kitchen tap replacement"
TARGET_BODY = (
    "Hi, the plumber quoted $250 to replace the kitchen tap next Tuesday. "
    "Zyxwortle valves are included."
)
RARE = {"zyxwortle"}


def test_clean_paraphrase_passes():
    r = check_leakage("email about fixing the sink faucet cost", TARGET_SUBJECT, TARGET_BODY, RARE)
    assert r.ok, r.reasons


def test_shared_trigram_fails():
    r = check_leakage("replace the kitchen tap", TARGET_SUBJECT, TARGET_BODY, RARE)
    assert not r.ok
    assert any("3-gram" in x for x in r.reasons)


def test_too_many_content_words_copied():
    r = check_leakage("plumber kitchen tap cost", TARGET_SUBJECT, TARGET_BODY, RARE)
    assert not r.ok
    assert any("content words" in x for x in r.reasons)


def test_rare_token_copy_fails():
    r = check_leakage("message mentioning zyxwortle", TARGET_SUBJECT, TARGET_BODY, RARE)
    assert not r.ok
    assert any("rare" in x for x in r.reasons)


def test_exempt_sender_names_not_counted():
    r = check_leakage(
        "Sam about the sink repair price",
        TARGET_SUBJECT,
        TARGET_BODY + " Sam",
        RARE,
        exempt={"sam"},
    )
    assert r.ok, r.reasons


def test_thirty_percent_boundary_is_allowed():
    # 3 of 10 content words appear in the target: exactly 30% passes.
    q = "plumber kitchen valves alpha beta gamma delta epsilon zeta eta"
    r = check_leakage(q, TARGET_SUBJECT, TARGET_BODY, set())
    assert r.ok, r.reasons


def test_content_words_drop_stopwords():
    assert content_words("the email about the plumber") == ["email", "plumber"]
