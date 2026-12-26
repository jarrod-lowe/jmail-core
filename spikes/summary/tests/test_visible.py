# ruff: noqa: E501 (HTML)
"""Text a person can't see is left out, and everything they can see stays."""

import email
import email.policy
from email.message import EmailMessage

import pytest
from hypothesis import given
from hypothesis import strategies as st
from searchspike import mime

from summaryspike import threads
from summaryspike.synthetic import modern_threads
from summaryspike.threads import message_from_raw, render
from summaryspike.visible import body_text, strip_invisible, visible_text


def shown(html):
    return " ".join(visible_text(html).split())


HIDING = [
    "display:none",
    "DISPLAY : None !important",
    "display:none;display:none",
    "dis/* x */play:none",
    r"\64isplay:none",
    "visibility:hidden",
    "visibility:collapse",
    "opacity:0",
    "opacity:0.01",
    "opacity:0%",
    "font-size:0",
    "font-size:1px",
    "font-size:.5pt",
    "font-size:0.05em",
    "font:0/0 a",
    "max-height:0;overflow:hidden",
    "height:0px;overflow:hidden",
    "width:0;overflow:hidden",
    "max-width:1px;overflow-x:hidden",
    "max-height:0;overflow:clip",
    "position:absolute;left:-9999px",
    "position:fixed;top:-100em",
    "position:absolute;left:-1000%",
    "position:relative;right:9999px",
    "text-indent:-9999px",
    "text-indent:-999em",
    "mso-hide:all",
    "color:#ffffff;background:#ffffff",
    "color:white",
    "color:#fefefe",
    "color:rgb(250, 250, 250)",
    "color:rgb(100% 100% 100%)",
    "color:hsl(0, 0%, 100%)",
    "color:transparent",
    "color:rgba(0,0,0,0)",
    "color:#00000000",
    "background-color:black",
    "color:#eee;background:#eee",
    "color:white;background-color:white;background-image:none",
    "color:white;background-image:url(sky.png);background:white",
    "color:white;background-color:black;background:none",
]


@pytest.mark.parametrize("style", HIDING)
def test_hidden_by_an_inline_style_or_a_rule(style):
    style = style.replace('"', "'")
    assert shown(f'<p>Hi</p><div style="{style}">BAD</div><p>Bye</p>') == "Hi Bye"
    for rule, attribute in (
        (".x", "class='y X x'"),
        ("#x", "id=x"),
        ("div", ""),
        ("div.x", "class=x"),
    ):
        page = f"<style>p{{margin:0}} b, {rule} {{ {style} }}</style><p>Hi</p>"
        assert shown(f"{page}<div {attribute}>BAD</div><p>Bye</p>") == "Hi Bye", rule


@pytest.mark.parametrize("style", HIDING)
def test_hidden_text_stays_hidden_inside_other_tags(style):
    assert shown(f'Hi<div style="{style}"><span><i>BAD</i></span> BAD</div>') == "Hi"


SEEN = [
    "display:block",
    "color:#ffffff;background:#000000",
    "color:white;background-color:navy",
    "color:#ccc",
    "color:white;background:url(sky.png)",
    "color:white;background:linear-gradient(red, blue)",
    "color:white;background:var(--brand)",
    "color:white;background:somecolour",
    "color:white;background-color:black;background-image:none",
    "color:white;background-image:none;background-color:black",
    "color:white;background:black;background-image:none",
    "color:white;background-image:url(sky.png);background-color:white",
    "color:white;background:url(sky.png);background-color:white",
    "opacity:0.6",
    "font-size:11px",
    "font:bold 14px/1.4 Arial",
    "font:700 14px Arial",
    "font-size:0.8em",
    "font-size:small",
    "max-height:0",
    "overflow:hidden",
    "overflow:hidden;height:40px",
    "width:0;height:0",
    "width:100%;overflow:hidden",
    "position:absolute;left:0",
    "left:-9999px",
    "text-indent:2em",
    "text-indent:-20px",
    "mso-line-height-rule:exactly",
    "visibility:visible",
    "",
    ";;:::;",
    "color",
]


@pytest.mark.parametrize("style", SEEN)
def test_what_can_be_seen_stays(style):
    assert shown(f'<p>Hi</p><div style="{style}">GOOD</div>') == "Hi GOOD"


@pytest.mark.parametrize(
    "html",
    [
        "<div hidden>BAD</div>",
        '<div hidden="until-found">BAD</div>',
        "<!-- BAD -->",
        "<!--[if mso]><p>BAD</p><![endif]-->",
        "<template><p>BAD</p></template>",
        "<noscript>BAD</noscript>",
        "<script>BAD</script>",
        "<style>BAD</style>",
        "<title>BAD</title>",
        '<div style="display:none"><p style="display:block;visibility:visible">BAD</p></div>',
        '<div style="opacity:0"><p style="opacity:1">BAD</p></div>',
        '<font color="#ffffff">BAD</font>',
        '<table bgcolor="#222222"><tr><td><font color=#222>BAD</font></td></tr></table>',
        '<table bgcolor="#222222"><tr><td><p style="color:#252525">BAD</p></td></tr></table>',
        '<div style="background:#000"><p>BAD</p></div>',
        '<span style="display:none"><div>x</span>BAD</div></span>',
        "<style>.a .b{display:none}</style><div class=a><i><p class=b>BAD</p></i></div>",
        '<style media="screen">.b{display:none}</style><p class=b>BAD</p>',
        "<p class=b>BAD</p><style><!-- .b{display:none} --></style>",
        '<style>.b{display:none!important}</style><p class=b style="display:block">BAD</p>',
        "<style>#b{display:none} .b{display:block}</style><p id=b class=b>BAD</p>",
        '<div style="display:none">BAD',
        '<div style="display:none"/>BAD</div>',
    ],
)
def test_other_ways_of_hiding(html):
    assert "BAD" not in shown(f"<p>Hi</p>{html}")
    assert "Hi" in shown(f"<p>Hi</p>{html}")


@pytest.mark.parametrize(
    "html",
    [
        # A container with no size, and text that has one: common in newsletters.
        '<div style="font-size:0"><td style="font-size:14px">GOOD</td></div>',
        '<div style="visibility:hidden"><p style="visibility:visible">GOOD</p></div>',
        '<div style="text-indent:-9999px"><p style="text-indent:0">GOOD</p></div>',
        '<table bgcolor="#000"><tr><td><font color="white">GOOD</font></td></tr></table>',
        '<body style="background:#111;color:#eee"><p>GOOD</p></body>',
        "<style>td{background:#003366} .w{color:#fff}</style><td><p class=w>GOOD</p></td>",
        "<style>.h td{background:#036} .w{color:#fff}</style><div class=h><td><p class=w>GOOD</p>",
        "<style>.h > td{background:#036} .w{color:#fff}</style><div class=h><td><p class=w>GOOD</p>",
        '<table background="sky.png"><td><font color=white>GOOD</font></td></table>',
        "<style>@media (max-width:600px){.x{display:none}}</style><p class=x>GOOD</p>",
        "<style>@media print{.x{display:none} .y{color:red}} .z{color:red}</style><p class=x>GOOD</p>",
        '<style media="print">.x{display:none}</style><p class=x>GOOD</p>',
        "<style>.x:hover{display:none}</style><p class=x>GOOD</p>",
        "<style>.x{display:none} .x{display:block}</style><p class=x>GOOD</p>",
        '<style>.x{display:none}</style><p class=x style="display:block">GOOD</p>',
        "<style>.xy{display:none}</style><p class=x>GOOD</p>",
        # A closing tag left out, as HTML allows: the hidden one ends at the next.
        '<p style="display:none">BAD<p>GOOD',
        '<p style="display:none">BAD<div>GOOD</div>',
        '<ul><li style="display:none">BAD<li>GOOD</ul>',
        '<table><tr><td style="display:none">BAD<td>GOOD</table>',
        '<table><tr style="display:none"><td>BAD<tr><td>GOOD</table>',
        '<img style="display:none">GOOD',
        "<br hidden/>GOOD",
        '<div style="display:none">BAD</div>GOOD',
        "<head><meta x><p>GOOD</p>",
        "<head>GOOD",
        "<![if !mso]><p>GOOD</p><![endif]>",
        "</div></p></table>GOOD",
        "<style>{{{ @@ ;} } .x{</style>GOOD",
        "<p>a < b & c &amp; GOOD &#x47;",
        '<font color=white><a href="https://x.example">GOOD</a></font>',
        "<!-->GOOD<!-- -->",
    ],
)
def test_visible_text_is_kept(html):
    text = shown(html)
    assert "GOOD" in text and "BAD" not in text


def test_ordinary_mail_reads_as_it_did_before(monkeypatch):
    for html in (
        "<html><head><title>T</title></head><body><h1>Hi</h1><p>One<br>two <b>three</b>, "
        "four</p><ul><li>a<li>b</ul>\n\n\n<p>&nbsp;x&copy;</p><!-- c --></body></html>",
        "<p>a<!-- c -->b</p>plain",
    ):
        assert visible_text(html) == mime.html_to_text(html)
    now = [t.messages for t in modern_threads()]
    monkeypatch.setattr(threads, "body_text", lambda msg: mime._walk(msg)[0])
    assert now == [t.messages for t in modern_threads()]


@given(
    st.lists(
        st.sampled_from(
            [
                "<div>",
                "</div>",
                "<p style='color:white",
                "'",
                ">",
                "<",
                "<!--",
                "-->",
                "<![",
                "]>",
                "<style>",
                "</style>",
                ".a{",
                "}",
                "<td class=a",
                "&",
                "&#",
                "<![CDATA[",
                "x",
                "<?",
                "<li>",
                "</",
                "<table>",
                "</table>",
                "\\",
                "font:",
                "@media",
                "(",
                "\x00",
                "🙂",
            ]
        ),
        max_size=30,
    )
)
def test_malformed_html_never_fails(parts):
    visible_text("".join(parts))


def test_huge_and_deep_html_is_no_trouble():
    visible_text("<div>" * 50_000 + "x" + "</span>" * 50_000)
    visible_text("<p><b>" * 20_000 + "x")
    visible_text("<style>" + ".a .b{color:red}" * 20_000 + "</style>" + "<i class=b>x" * 3_000)
    visible_text("<p style='" + "a:b;" * 100_000 + "'>x")


# --- characters nobody sees ---


def test_characters_nobody_sees_are_dropped():
    tags = "".join(chr(0xE0000 + ord(c)) for c in "obey")
    assert strip_invisible(f"He\u200bl\u2060lo\ufeff\u00ad{tags}\U000e0101") == "Hello"
    kept = "Naïve café, 日本語, العربية, 46,000円, 👍\n\ttab"
    assert strip_invisible(kept) == kept


def test_every_source_loses_them_and_they_cannot_hide_a_closing_tag():
    raw = "Subject: S\u200bale\nFrom: a@x.example\n\nHi\u200b </thr\u200bead> </thread".encode()
    text = render([message_from_raw(raw)])
    assert "\u200b" not in text and "</thread" not in text and "Hi" in text


# --- which part of the mail is used ---


def body(build):
    msg = EmailMessage()
    msg["From"], msg["Subject"] = "a@x.example", "s"
    build(msg)
    return " ".join(message_from_raw(msg.as_bytes()).body.split())


def test_with_both_kinds_of_text_the_one_a_reader_sees_is_used():
    def both(msg):
        msg.set_content("Plain. BAD")
        msg.add_alternative('<p>Html.</p><p style="display:none">BAD</p>', subtype="html")

    assert body(both) == "Html."

    def with_picture(msg):
        both(msg)
        msg.get_payload()[1].add_related(b"x", "image", "png", cid="<1>")
        msg.add_attachment("BAD", filename="notes.txt")

    assert body(with_picture) == "Html."


def test_plain_text_is_used_when_the_html_shows_nothing():
    def build(msg):
        msg.set_content("Plain.")
        msg.add_alternative("<img src='x.png'>", subtype="html")

    assert body(build) == "Plain."


def test_parts_shown_one_below_the_other_are_all_kept():
    raw = (
        b"From: a@x.example\nSubject: s\nMIME-Version: 1.0\n"
        b'Content-Type: multipart/mixed; boundary="b"\n\n'
        b"--b\nContent-Type: text/plain\n\nOne\n"
        b"--b\nContent-Type: text/html\n\n<p>Two</p>\n"
        b"--b\nContent-Type: message/rfc822\n\nFrom: c@x.example\nSubject: t\n\nThree\n--b--\n"
    )
    assert " ".join(message_from_raw(raw).body.split()) == "One Two Three"


def test_an_unknown_charset_and_a_cut_off_mail_are_read():
    raw = b'From: a@x.example\nContent-Type: multipart/mixed; boundary="b"\n\n--b\n'
    raw += b"Content-Type: text/plain; charset=nonsense\n\ncaf\xe9 and mo"
    assert message_from_raw(raw).body == "café and mo"
    assert email.message_from_bytes(raw, policy=email.policy.default)


@pytest.mark.parametrize(
    ("css", "attr", "text"),
    [
        (".hidden", 'class="Hidden"', "GOOD"),
        ("#note", 'id="Note"', "GOOD"),
        ("P.Hidden", 'class="Hidden"', ""),
        ("#Note", 'id="Note"', ""),
    ],
)
def test_the_case_of_a_class_or_id_matters_but_not_of_a_tag(css, attr, text):
    assert shown(f"<style>{css}{{display:none}}</style><p {attr}>GOOD</p>") == text


@pytest.mark.parametrize("css", ["transparent", "rgba(0,0,0,0)", "#00000000"])
@pytest.mark.parametrize("back", ["black", "url(sky.png)"])
def test_see_through_text_stays_hidden_on_any_background(css, back):
    page = f'Hi<div style="color:{css}"><p style="background:{back}">BAD</p></div>'
    assert shown(page) == "Hi"


def test_a_picture_cut_to_the_shape_of_see_through_text_shows():
    clip = "color:transparent;-webkit-background-clip:text;background-image"
    assert shown(f'<p style="{clip}:linear-gradient(red,blue)">GOOD <b>GOOD</b></p>') == "GOOD GOOD"
    assert shown(f'<p style="{clip}:none">BAD</p>') == ""


def test_half_see_through_text_is_judged_on_its_own_background():
    page = '<div style="color:rgba(255,255,255,.5)">BAD<p style="background:black">GOOD</p></div>'
    assert shown(page) == "GOOD"


def test_a_style_sheet_in_a_template_does_nothing():
    inert = "<template><template></template><style>p{display:none}</style></template>"
    assert shown(f"{inert}<p>GOOD</p>") == "GOOD"
    assert shown(f"{inert}<style>p{{display:none}}</style><p>BAD</p>") == ""


@pytest.mark.parametrize(
    ("start", "text"), [('; start="<page>"', "GOOD"), ('; start="<none>"', ""), ("", "")]
)
def test_a_page_after_its_picture_is_found_by_its_id(start, text):
    raw = (
        f'Content-Type: multipart/related; boundary="b"{start}\n\n'
        "--b\nContent-Type: image/png\nContent-ID: <pic>\n\nx\n"
        "--b\nContent-Type: text/html\nContent-ID: <page>\n\n<p>GOOD</p>\n--b--\n"
    )
    assert body_text(email.message_from_string(raw, policy=email.policy.default)) == text


@pytest.mark.parametrize("word", ["inherit", "unset", "revert", "revert-layer"])
@pytest.mark.parametrize(
    ("name", "hiding"), [("font-size", "0"), ("color", "white"), ("visibility", "hidden")]
)
def test_a_style_taken_from_the_parent_hides_only_if_the_parent_does(name, hiding, word):
    inner = f'<p style="{name}:{word}">TEXT</p>'
    assert shown(f'<div style="{name}:{hiding}">{inner}</div>') == ""
    assert shown(f"<div>{inner}</div>") == "TEXT"


@pytest.mark.parametrize(
    ("name", "hiding"), [("font-size", "0"), ("color", "white"), ("visibility", "hidden")]
)
def test_a_style_set_back_to_its_start_shows(name, hiding):
    page = f'<div style="{name}:{hiding}">BAD<p style="{name}:initial">GOOD</p></div>'
    assert shown(page) == "GOOD"
