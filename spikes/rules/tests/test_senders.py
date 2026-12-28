"""The address book, its groups, and what a member of a group can do to the others."""

import pytest

from rulespike.setup import CONTACTS
from rulespike.walks import COURIER, SHOP, Walk

BOOKS = "hello@books.example"
WITH_BOOKS = [*CONTACTS, {"addresses": ["@books.example"], "groups": ["gr_orders"]}]


@pytest.mark.parametrize(
    ("sender", "in_group"),
    [
        ("orders@shop.example", True),
        ("dispatch@shop.example", True),
        ("NoReply@Shop.example", True),
        ("orders@evil-shop.example", False),
        ("orders@shop.example.evil.example", False),
        ("orders@mail.shop.example", False),  # a subdomain is added on its own
        ("shop.example@evil.example", False),
    ],
)
def test_a_contact_can_be_a_whole_domain(sender, in_group):
    row = Walk("").mail("", sender, "Order 1001", "Thank you.")
    assert row["labels"] == (["shopping"] if in_group else [])


def test_an_exact_address_beats_its_domain():
    exact = {"addresses": ["news@shop.example"], "groups": []}
    walk = Walk("", contacts=[*CONTACTS, exact])
    assert walk.mail("", "news@shop.example", "Order 1001")["labels"] == []
    assert walk.mail("", "orders@shop.example", "Order 1001")["labels"] == ["shopping"]


def test_a_forged_sender_is_in_no_group():
    row = Walk("").mail("", SHOP, "Order 1001", "Thank you.", verified=False)
    assert (row["labels"], row["steps"]) == ([], [])


def test_a_dispatch_from_the_shops_other_address_finds_the_order():
    walk = Walk("")
    one = walk.mail("", "orders@shop.example", "Order 1001", "Thank you.")
    two = walk.mail("", "dispatch@shop.example", "Order 1001 is on its way", "TRK-A1")
    assert one["thread"] == two["thread"]


def test_a_member_cant_join_anothers_order_by_its_number():
    walk = Walk("", contacts=WITH_BOOKS)
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    for sender in (BOOKS, COURIER):
        row = walk.mail("", sender, "Order 1001", "It has been delivered.")
        assert row["thread"] != order["thread"]
    assert walk.core.threads[order["thread"]]["place"] == "inbox"


def test_harm_a_member_can_finish_anothers_order_by_its_tracking_number():
    """Accepted: you chose who is in the group. The mail is unread, and in every search."""
    walk = Walk("", contacts=WITH_BOOKS)
    order = walk.mail("", SHOP, "Order 1001", "Thank you.")
    walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    row = walk.mail("", BOOKS, "Hello", "TRK-A1 has been delivered.")
    assert (row["thread"], row["place"], row["steps"]) == (order["thread"], "archive", [])
    assert not walk.core.messages[row["message"]]["read"]


def test_harm_a_member_can_draw_a_parcels_mail_to_its_own_order():
    """The price of a tag that moves. Without it, a courier who writes first breaks the order."""
    walk = Walk("", contacts=WITH_BOOKS)
    walk.mail("", SHOP, "Order 1001 is on its way", "TRK-A1")
    theirs = walk.mail("", BOOKS, "Order 7", "Thank you.")
    walk.mail("", BOOKS, "Order 7 is on its way", "TRK-A1")
    assert walk.mail("", COURIER, "TRK-A1", "is on its way")["thread"] == theirs["thread"]


def test_too_much_shown_a_shops_marketing_counts_as_shopping():
    """With a whole domain in the group, "Orders" stops before "Newsletters" can file it."""
    row = Walk("").mail("", "news@shop.example", "Sale!", list="shop-news")
    assert (row["place"], row["labels"]) == ("inbox", ["shopping"])
