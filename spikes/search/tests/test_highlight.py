from searchspike.highlight import highlight, tokens


def test_tokens_and_stems():
    assert [t.stem for t in tokens("Invoices, invoice!")] == ["invoic", "invoic"]


def test_marks_stemmed_matches():
    h = highlight("invoices", "Please find the invoice attached. Thanks.")
    assert h.matches == 1
    assert "[invoice]" in h.snippet


def test_phrase_marked_only_when_adjacent():
    h = highlight('"kitchen tap"', "The kitchen tap leaks. A tap in the kitchen.")
    assert "[kitchen tap]" in h.snippet
    assert h.phrase_matches == 1


def test_no_match_for_vector_only_hits():
    h = highlight("plumber", "Nothing relevant here")
    assert h.matches == 0


def test_best_window_chosen():
    body = ("filler " * 200) + "the plumber quote " + ("filler " * 200)
    h = highlight("plumber quote", body, window=20)
    assert "[plumber]" in h.snippet and "[quote]" in h.snippet
    assert len(h.snippet.split()) <= 24


def test_marked_terms_reported():
    h = highlight("leak", "It leaked and leaks")
    assert h.marked == {"leaked", "leaks"}
