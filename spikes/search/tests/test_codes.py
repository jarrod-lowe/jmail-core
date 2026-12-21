from searchspike.codes import extract_codes


def toks(text):
    return set(extract_codes(text).split())


def test_letter_dash_number():
    t = toks("Ref: B-213 please")
    assert {"b-213", "b213", "b", "213"} <= t


def test_order_number_groups():
    t = toks("Your order 113-4829301-2217465 has shipped")
    assert {"113-4829301-2217465", "11348293012217465", "1134829301", "2217465"} <= t


def test_flight_code():
    assert {"nz0103", "nz", "0103"} <= toks("flight NZ0103 departs")


def test_email_and_domain():
    t = toks("write to jane.doe+billing@example.co.nz today")
    assert {
        "jane.doe+billing@example.co.nz",
        "jane.doe+billing",
        "jane.doe",
        "example.co.nz",
        "example",
    } <= t


def test_amounts():
    t = toks("Total $1,250.00 due")
    assert {"1250.00", "1250"} <= t


def test_plain_words_ignored_and_deduplicated():
    out = extract_codes("hello world B-213 B-213")
    assert "hello" not in out.split()
    assert out.split().count("b213") == 1


def test_empty():
    assert extract_codes("") == ""
