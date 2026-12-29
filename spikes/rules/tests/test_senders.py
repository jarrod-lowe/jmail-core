"""The address book, the labels on people, and what one of them can do to the others."""

from copy import deepcopy

import pytest

from rulespike.build import READ, do, pick, ref, rule, run, when
from rulespike.senders import can_be_a_contact
from rulespike.setup import CONTACTS
from rulespike.walks import COURIER, SHOP, SISTER, Walk

BOOKS = "hello@books.example"
WITH_BOOKS = [
    *CONTACTS,
    {"id": "ct_books", "addresses": ["@books.example"], "labels": ["lb_orders"]},
]


@pytest.mark.parametrize(
    ("sender", "has_label"),
    [
        ("orders@shop.example", True),
        ("dispatch@shop.example", True),
        ("NoReply@Shop.example", True),
        ("orders@evil-shop.example", False),
        ("orders@shop.example.evil.example", False),
        ("orders@email.shop.example", True),
        ("orders@a.b.shop.example", True),
        ("orders@shop-mail.example", True),  # the shop's other domain
        ("orders@example", False),
        ("shop.example@evil.example", False),
    ],
)
def test_a_contact_can_be_a_whole_domain(sender, has_label):
    row = Walk("").mail("", sender, "Order 1001", "Thank you.")
    assert row["labels"] == (["shopping"] if has_label else [])


def test_an_exact_address_beats_its_domain():
    exact = {"id": "ct_news", "addresses": ["news@shop.example"], "labels": []}
    walk = Walk("", contacts=[*CONTACTS, exact])
    assert walk.mail("", "news@shop.example", "Order 1001")["labels"] == []
    assert walk.mail("", "orders@shop.example", "Order 1001")["labels"] == ["shopping"]


def test_an_exact_domain_beats_the_one_above_it():
    exact = {"id": "ct_news", "addresses": ["@news.shop.example"], "labels": []}
    walk = Walk("", contacts=[*CONTACTS, exact])
    assert walk.mail("", "a@news.shop.example", "Order 1001")["labels"] == []
    assert walk.mail("", "a@x.news.shop.example", "Order 1001")["labels"] == []
    assert walk.mail("", "a@email.shop.example", "Order 1001")["labels"] == ["shopping"]


@pytest.mark.parametrize(
    ("contact", "sender", "allowed", "matches"),
    [
        ("@hosting.example", "a@hosting.example", False, False),
        ("@hosting.example", "a@one.hosting.example", False, False),
        ("@one.hosting.example", "a@one.hosting.example", True, True),
        ("@one.hosting.example", "a@mail.one.hosting.example", True, True),
        ("@one.hosting.example", "a@two.hosting.example", True, False),
        ("@freemail.example", "stranger@freemail.example", False, False),
        ("friend@freemail.example", "friend@freemail.example", True, True),
        ("@example", "a@anything.example", False, False),
    ],
)
def test_a_shared_domain_is_nobodys(contact, sender, allowed, matches):
    """Refused when it is saved, and matching nothing if it is there anyway."""
    assert can_be_a_contact(contact) == allowed
    walk = Walk("", contacts=[{"id": "ct", "addresses": [contact], "labels": ["lb_orders"]}])
    assert walk.mail("", sender, "Order 1001")["labels"] == (["shopping"] if matches else [])


def test_a_forged_sender_has_no_labels():
    row = Walk("").mail("", SHOP, "Order 1001", "Thank you.", verified=False)
    assert (row["labels"], row["todo"]) == ([], [])


@pytest.mark.parametrize(
    "address", ["dispatch@shop.example", "post@email.shop.example", "care@shop-mail.example"]
)
def test_any_address_of_the_shops_contact_finds_the_order(address):
    walk = Walk("")
    one = walk.mail("", SHOP, "Order 1001", "Thank you.")
    two = walk.mail("", address, "Order 1001", "Any trouble?")
    assert one["thread"] == two["thread"]


def test_with_no_issuer_there_is_no_number():
    """A number alone would mix two shops, so `order` gives none."""
    text = [
        rule(
            "r",
            run("order", message=ref("trigger.message"), issuer=ref("contacts.id")),
            when("order.isOrder", "missing"),
            do("labelThread", label=pick("lb_x")),
        )
    ]
    walk = Walk("", yours=text)
    row = walk.mail("", SHOP, "Order 1001")
    assert (row["labels"], row["log"]) == (["x"], [])
    assert "order" not in [name for _, name in walk.core.runs]


def test_a_member_cant_join_anothers_order_by_its_number():
    walk = Walk("", contacts=WITH_BOOKS)
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    for sender in (BOOKS, COURIER):
        row = walk.mail("", sender, "Order 1001", "It has been delivered.")
        assert row["thread"] != order["thread"]
    assert walk.core.threads[order["thread"]]["place"] == "inbox"


def test_harm_a_member_can_finish_anothers_order_by_its_tracking_number():
    """Accepted: you chose who has the label. The mail is unread, and in every search."""
    walk = Walk("", contacts=WITH_BOOKS)
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    row = walk.mail("", BOOKS, "Hello", "TRK-A1 has been delivered.")
    assert (row["thread"], row["place"], row["todo"]) == (order["thread"], "archive", [])
    assert not walk.core.messages[row["message"]]["read"]


def test_harm_a_member_can_draw_a_parcels_mail_to_its_own_order():
    """The price of a tag that moves. Without it, a courier who writes first breaks the order."""
    walk = Walk("", contacts=WITH_BOOKS)
    walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    theirs = walk.mail("", BOOKS, "Order 7", "Thank you.")
    walk.mail("", BOOKS, "Order 7 is on its way", "TRK-A1")
    assert walk.mail("", COURIER, "TRK-A1", "is on its way")["thread"] == theirs["thread"]


def test_a_shops_marketing_isnt_shopping():
    """ "Newsletters" leaves it in the inbox, as the shop is in your contacts."""
    row = Walk("").mail("", "news@shop.example", "Sale!", list="shop-news")
    assert (row["place"], row["labels"]) == ("inbox", [])


# --- labels on people ---


def test_a_label_on_a_person_puts_nothing_on_their_threads():
    walk = Walk("", yours=[])
    assert walk.mail("", SHOP, "Order 1001")["labels"] == []
    text = [
        rule(
            "r",
            READ,
            run("contacts", email=ref("message.from")),
            when("contacts.labels", "contains", pick("lb_orders")),
            do("notify", phone=True),
        )
    ]
    walk = Walk("", yours=text)
    assert walk.mail("", SHOP, "Order 1001")["labels"] == []


def test_no_rule_puts_a_label_on_a_person_or_takes_one_off():
    """The same label on the thread is another matter. What the rule does there stays there."""
    text = [
        rule("on", do("labelThread", label=pick("lb_orders"))),
        rule("off", do("unlabelThread", label=pick("lb_family"))),
    ]
    people = deepcopy(CONTACTS)
    walk = Walk("", yours=text, contacts=people)
    for sender in (SHOP, SISTER, "new@stranger.example"):
        assert walk.mail("", sender, "Hello")["labels"] == ["orders"]
    assert walk.core.contacts == people == CONTACTS


def person(*labels):
    return {"id": "ct", "addresses": [SHOP], "labels": list(labels)}


@pytest.mark.parametrize("label", ["inbox", "flagged", "unread", "lb_unheard_of"])
def test_only_a_label_of_your_own_goes_on_a_person(label):
    with pytest.raises(ValueError, match=f"{label} can't go on a person"):
        Walk("", contacts=[person("lb_x", label)])
    walk = Walk("", contacts=[])
    with pytest.raises(ValueError, match=f"{label} can't go on a person"):
        walk.core.add_contact(person(label))
    assert walk.core.contacts == []


def test_a_person_has_up_to_9_labels():
    walk = Walk("", contacts=[])
    names = [f"lb_{n}" for n in range(10)]
    walk.core.labels |= set(names)
    with pytest.raises(ValueError, match="at most 9"):
        walk.core.add_contact(person(*names))
    walk.core.add_contact(person(*names[:9]))
    assert len(walk.core.contact(SHOP)["labels"]) == 9


def test_a_label_that_has_been_deleted_is_no_longer_on_anybody():
    walk = Walk("", contacts=[person("lb_x", "lb_y")])
    walk.core.labels.remove("lb_y")
    assert walk.core.contact(SHOP)["labels"] == [{"id": "lb_x"}]
