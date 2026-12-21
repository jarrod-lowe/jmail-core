from hypothesis import given
from hypothesis import strategies as st

from searchspike.leakage import check_leakage, content_words, doc_freq, rare_tokens, words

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


# --- document frequencies use the guard's own tokeniser ---

PARCEL = (
    "Your parcel AB1234 has been dispatched. Tracking confirmation will follow.",
    "Parcel dispatched",
)


def test_rare_identifier_copied_into_a_guarded_query_is_rejected():
    corpus = [f"{PARCEL[1]} {PARCEL[0]}"] + [f"Weekly note {i} about the garden" for i in range(30)]
    rare = rare_tokens(corpus)
    assert "ab1234" in rare
    r = check_leakage("locate tracking confirmation about AB1234", PARCEL[1], PARCEL[0], rare)
    assert not r.ok
    assert any("rare" in x and "ab1234" in x for x in r.reasons)


def test_rare_tokens_are_those_in_fewer_than_twenty_messages():
    corpus = ["common word"] * 20 + ["common rarer"] * 19
    assert rare_tokens(corpus) == {"rarer"}


@given(st.lists(st.text(), max_size=5))
def test_df_tokeniser_agrees_with_the_guard(texts):
    df = doc_freq(texts)
    assert set(df) == {w for t in texts for w in words(t)}
    for w, n in df.items():
        assert n == sum(w in words(t) for t in texts)
