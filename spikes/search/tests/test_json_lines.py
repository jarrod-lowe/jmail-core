"""Gzipped JSON lines round-trip whatever text a message holds.

Records are written one per "\\n". Text may contain other characters that
str.splitlines() treats as line breaks (U+2028, U+2029, U+0085, form feed,
vertical tab, file/group/record separators); json.dumps with ensure_ascii=False
leaves them raw inside strings, so the reader must split on "\\n" only.
"""

import pytest

from searchspike.pipeline import gz_json_lines, read_json_lines

SEPARATORS = ["\u2028", "\u2029", "\u0085", "\x0c", "\x0b", "\x1c", "\x1d", "\x1e", "\r", "\r\n"]


@pytest.mark.parametrize("sep", SEPARATORS)
def test_text_with_unicode_line_breaks_round_trips(sep):
    records = [{"subject": f"a{sep}b", "body": f"x{sep}y{sep}z"}, {"subject": "plain"}]
    assert read_json_lines(gz_json_lines(records)) == records


def test_empty_and_single_record():
    assert read_json_lines(gz_json_lines([])) == []
    assert read_json_lines(gz_json_lines([{"a": 1}])) == [{"a": 1}]
