"""MIME and text extraction (written before searchspike.mime)."""

from searchspike.mime import detect_language, parse_message, strip_quoted

PLAIN = (
    b"From: Sam Smith <sam@example.com>\r\n"
    b"To: Jo <jo@example.org>, other@example.net\r\n"
    b"Cc: cc@example.com\r\n"
    b"Bcc: bcc@example.com\r\n"
    b"Subject: =?utf-8?q?Plumber_quote_=E2=80=93_kitchen?=\r\n"
    b"Date: Tue, 04 Mar 2025 10:00:00 +1300\r\n"
    b"Message-ID: <abc@example.com>\r\n"
    b"Content-Type: text/plain; charset=utf-8\r\n"
    b"\r\n"
    b"Hi Jo,\r\nThe quote for the kitchen tap is $250.\r\n\r\n"
    b"On Mon, 3 Mar 2025, Jo wrote:\r\n> can you quote?\r\n> thanks\r\n"
)

HTML_ALT = (
    b"From: shop@news.example.com\r\n"
    b"To: me@example.com\r\n"
    b"Subject: Sale\r\n"
    b"List-Unsubscribe: <mailto:u@example.com>\r\n"
    b"MIME-Version: 1.0\r\n"
    b'Content-Type: multipart/mixed; boundary="B1"\r\n\r\n'
    b"--B1\r\n"
    b"Content-Type: text/html; charset=iso-8859-1\r\n\r\n"
    b"<html><head><style>p{color:red}</style><script>x()</script></head>"
    b"<body><p>Caf\xe9 sale</p><p>Order 113-4829301-2217465</p></body></html>\r\n"
    b"--B1\r\n"
    b'Content-Type: application/pdf; name="invoice.pdf"\r\n'
    b'Content-Disposition: attachment; filename="invoice.pdf"\r\n'
    b"Content-Transfer-Encoding: base64\r\n\r\n"
    b"JVBERi0=\r\n"
    b"--B1--\r\n"
)


def test_plain_headers_and_addresses():
    m = parse_message(PLAIN)
    assert m.subject == "Plumber quote – kitchen"
    assert m.from_addr == "sam@example.com"
    assert m.from_name == "Sam Smith"
    assert m.to == ["jo@example.org", "other@example.net", "cc@example.com", "bcc@example.com"]
    assert m.date == 1741035600
    assert m.message_id == "<abc@example.com>"
    assert not m.has_attachment
    assert not m.bulk


def test_body_keeps_quote_but_embed_text_strips_it():
    m = parse_message(PLAIN)
    assert "kitchen tap" in m.body
    assert "can you quote" in m.body
    assert "can you quote" not in m.body_unquoted
    assert "Jo wrote" not in m.body_unquoted


def test_html_only_is_converted_and_scripts_dropped():
    m = parse_message(HTML_ALT)
    assert "Café sale" in m.body
    assert "113-4829301-2217465" in m.body
    assert "color:red" not in m.body
    assert "x()" not in m.body
    assert m.has_attachment
    assert m.bulk


def test_prefers_plain_over_html_in_alternative():
    raw = (
        b"From: a@example.com\r\nSubject: s\r\nMIME-Version: 1.0\r\n"
        b'Content-Type: multipart/alternative; boundary="X"\r\n\r\n'
        b"--X\r\nContent-Type: text/plain\r\n\r\nplain words\r\n"
        b"--X\r\nContent-Type: text/html\r\n\r\n<p>html words</p>\r\n--X--\r\n"
    )
    m = parse_message(raw)
    assert "plain words" in m.body
    assert "html words" not in m.body


def test_garbage_and_missing_headers_do_not_crash():
    m = parse_message(b"not really an email\r\n\r\nbody only")
    assert m.subject == ""
    assert m.from_addr == ""
    assert m.date is None
    assert "body only" in m.body


def test_bad_charset_falls_back():
    raw = b"Subject: x\r\nContent-Type: text/plain; charset=bogus-xyz\r\n\r\nna\xefve\r\n"
    assert "na" in parse_message(raw).body


def test_bulk_detection_variants():
    for header in (b"Precedence: bulk\r\n", b"From: no-reply@x.com\r\n"):
        raw = header + b"Subject: s\r\n\r\nhello"
        assert parse_message(raw).bulk, header


def test_strip_quoted_outlook_style():
    text = "Thanks\n\n-----Original Message-----\nFrom: x\nold text"
    assert strip_quoted(text).strip() == "Thanks"


def test_detect_language():
    assert detect_language("The invoice for the kitchen is attached and we will pay") == "en"
    assert detect_language("Die Rechnung ist nicht bezahlt und wir haben das Geld") == "de"
    assert detect_language("Nous avons reçu la facture et elle est dans le dossier") == "fr"
    assert detect_language("東京の会議は明日です") == "ja"
    assert detect_language("Kia ora koutou, ka kite anō i te wiki e haere ake nei") == "mi"
    assert detect_language("") == "und"
