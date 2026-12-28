"""Each walk-through that `make demo` prints."""

import pytest

from rulespike import walks
from rulespike.build import STOP, do, pick
from rulespike.setup import TWO_LABELS, load, two_plugins

TWO = {"yours": two_plugins(), "contacts": TWO_LABELS}
WATCH, FIX, PAY = "Watch for order", "Fix the build", "Pay the power bill"


def column(walk, name):
    return [row[name] for row in walk.rows]


def threads(walk):
    """1, 2, 2 and so on, in the order that they first appear."""
    seen = list(dict.fromkeys(column(walk, "thread")))
    return [seen.index(thread) + 1 for thread in column(walk, "thread")]


@pytest.mark.parametrize("make", [walks.order, walks.order_two_plugins])
def test_an_order_across_two_senders(make):
    walk = make()
    assert threads(walk) == [1, 1, 1, 1]
    assert column(walk, "place") == ["inbox", "inbox", "inbox", "archive"]
    assert column(walk, "todo") == [[WATCH], [WATCH], [WATCH], []]
    assert walk.rows[-1]["done"] == 1
    assert column(walk, "notify") == [True, True, True, False]
    assert walk.rows[-1]["summary"] == '"Delivered"'
    assert walk.rows[-1]["labels"] == ["shopping"]


def test_except_from_family_and_except_about_an_order():
    walk = walks.exceptions()
    assert column(walk, "notify") == [False, True, False, False]
    assert column(walk, "place") == ["inbox", "inbox", "archive", "inbox"]


def test_a_shop_that_uses_a_list_is_not_a_newsletter():
    shop, newsletter = walks.order_by_list().rows
    assert (shop["place"], shop["labels"]) == ("inbox", ["shopping"])
    assert (newsletter["place"], newsletter["labels"]) == ("archive", ["reading"])
    assert not newsletter["notify"]


def test_a_question_midway_doesnt_keep_the_thread():
    walk = walks.question()
    assert threads(walk) == [1] * 5
    assert walk.rows[2]["rules"][0] == "Replies to you"
    assert (walk.rows[-1]["place"], walk.rows[-1]["todo"]) == ("archive", [])


def test_two_orders_from_one_shop_stay_apart():
    walk = walks.two_orders()
    assert threads(walk) == [1, 2, 2, 2]
    first, second = walk.core.threads["th_2"], walk.core.threads["th_3"]
    assert (first["place"], second["place"]) == ("inbox", "archive")
    done = [bool(walk.core.messages[m, "order-placed"]["done"]) for m in ("m1", "m2")]
    assert done == [False, True]


def test_two_at_the_same_moment_share_a_thread():
    walk = walks.same_moment()
    assert threads(walk) == [1, 1]
    assert column(walk, "reruns") == [0, 1]
    assert walk.rows[-1]["todo"] == [WATCH]
    # Only what asked about threads ran twice. Nothing else was paid for again.
    runs = [name for message, name in walk.core.runs if message == "m2"]
    assert runs.count("order") == 2
    assert runs.count("contacts") == 1
    assert runs.count("message") == 4  # before and after the join, each time the rules ran


@pytest.mark.parametrize("setup", [{}, TWO])
def test_the_courier_may_write_before_the_shop(setup):
    walk = walks.courier_first(**setup)
    assert threads(walk) == [1, 2, 1, 1]
    assert (walk.rows[-1]["place"], walk.rows[-1]["todo"]) == ("archive", [])


def test_an_order_in_two_parcels_waits_for_both():
    walk = walks.two_parcels()
    assert threads(walk) == [1] * 6
    assert walk.core.threads["th_2"]["tags"] == {
        ("order.number", "ct_shop/1001"),
        *(
            (f"order.{key}", f"TRK-A{n}")
            for key in ("tracking", "deliveredTracking")
            for n in (1, 2)
        ),
    }
    assert column(walk, "todo") == [[WATCH]] * 5 + [[]]
    assert column(walk, "place") == ["inbox"] * 5 + ["archive"]


def test_with_two_plugins_the_first_parcel_finishes_the_order():
    """`courier` can't see the user's own tags, so it can't know of a second parcel."""
    walk = walks.two_parcels(**TWO)
    assert threads(walk) == [1] * 6
    tags = walk.core.threads["th_2"]["tags"]
    assert {("my.parcel", "TRK-A1"), ("my.parcel", "TRK-A2")} <= tags
    assert column(walk, "place")[3:] == ["archive", "inbox", "archive"]


def test_a_shop_that_writes_from_everywhere():
    walk = walks.many_addresses()
    assert threads(walk) == [1, 1, 1, 2]
    assert (walk.rows[-1]["place"], walk.rows[-1]["labels"]) == ("inbox", [])


def test_a_broken_rule_stops_no_other():
    walk = walks.broken_rule()
    assert threads(walk) == [1, 1]
    assert walk.rows[0]["rules"] == [
        "Order placed",
        "Orders",
        "Summarise",
        "Notify",
        "No place yet",
    ]
    assert all("rule bad: " in row["log"][0] for row in walk.rows)


def test_a_new_shop_needs_only_the_address_book():
    walk = walks.new_shop()
    assert threads(walk) == [1, 2, 3, 3, 3]  # both have an order 1001
    assert column(walk, "labels")[1:3] == [[], ["shopping"]]
    assert walk.core.messages["m1", "order-placed"]["done"] is None


def test_builds():
    walk = walks.builds()
    assert threads(walk) == [1] * 4
    assert column(walk, "place") == ["now", "now", "archive", "now"]
    assert column(walk, "todo") == [[FIX], [FIX], [], [FIX]]
    broken = ["broken", "builds"]
    assert column(walk, "labels") == [broken, broken, ["builds"], broken]
    assert walk.rows[-1]["done"] == 1
    assert walk.core.messages["m3"]["read"] and not walk.core.messages["m2"]["read"]


def test_a_pass_that_comes_first_leaves_the_step_open():
    walk = walks.pass_first()
    assert threads(walk) == [1, 1]
    assert (walk.rows[-1]["place"], walk.rows[-1]["todo"]) == ("now", [FIX])


def test_backups_use_the_thread_you_picked():
    walk = walks.backups()
    assert column(walk, "thread")[:3] == ["th_backups"] * 3
    assert column(walk, "place") == ["archive", "now", "archive", "inbox"]
    assert walk.rows[1]["todo"] == ["Fix the backup"] and walk.rows[2]["todo"] == []
    assert walk.rows[3]["thread"] != "th_backups"  # not verified


def test_bills():
    good, *bad, no_bill = walks.bills().rows
    assert (good["place"], good["day"], good["todo"]) == ("day", "2027-03-18", [PAY])
    assert len(bad) == 5
    for row in bad:  # with a list too: "Newsletters" leaves people you know alone
        assert (row["place"], row["day"], row["todo"]) == ("inbox", None, [PAY])
    assert (no_bill["place"], no_bill["todo"]) == ("inbox", [])


def test_your_sister():
    known, forged, forged_well, unknown = walks.sister().rows
    assert (known["place"], known["labels"]) == ("now", ["family"])
    assert (forged["place"], forged["summary"], forged["notify"]) == ("spam", "none", False)
    assert (forged_well["place"], forged_well["labels"]) == ("inbox", [])
    assert unknown["place"] == "spam"


def test_a_forged_shop_gets_nowhere():
    walk = walks.forged_shop()
    assert threads(walk) == [1, 2, 1]
    forged = walk.rows[1]
    assert (forged["labels"], forged["place"]) == ([], "inbox")
    assert walk.core.threads[forged["thread"]]["tags"] == set()
    assert walk.rows[-1]["todo"] == [WATCH]


def test_the_rest():
    clinic, code, later, newsletter, suspect = walks.others().rows
    assert (clinic["place"], clinic["summary"]) == ("inbox", "none")
    assert (code["place"], code["summary"], later["place"]) == ("inbox", "none", "archive")
    assert newsletter["place"] == "archive"
    assert (suspect["place"], suspect["summary"], suspect["notify"]) == ("spam", "none", False)


def test_bad_modules_leave_the_message_where_you_see_it():
    *orders, bill = walks.bad_modules()
    for walk in orders:
        (row,) = walk.rows
        assert (row["place"], row["labels"], len(row["log"])) == ("inbox", [], 1)
        assert row["thread"] != "th_backups"
    assert bill.rows[0]["place"] == "inbox"


def test_with_only_the_starting_rules_everything_is_in_the_inbox():
    walk = walks.no_rules()
    assert column(walk, "place") == ["inbox"] * 3
    assert threads(walk) == [1, 2, 1]


def test_a_description_changes_nothing_that_a_rule_does():
    yours = load("yours")
    changed = [r | {"description": [STOP, do("moveThread", place=pick("trash"))]} for r in yours]
    without = [{k: v for k, v in r.items() if k != "description"} for r in yours]
    assert changed != yours != without
    expected = walks.order().rows
    for rules in (changed, without):
        assert walks.order_steps(walks.Walk("", yours=rules)).rows == expected


def test_what_happens_when_you_press_send():
    walk = walks.before_sending()
    usual = ["Where you wrote it", "Summarise what you write"]
    forgot, club, pest = "Forgotten attachment", "Everyone at the club", "Blocked people"
    assert [
        (r["sent"], r["rules"], [h["allowSendAnyway"] for h in r["held"]]) for r in walk.rows[1:]
    ] == [
        (False, [forgot], [True]),
        (True, usual, []),
        (False, [forgot], [True]),
        (True, usual, []),
        (True, usual, []),
        (False, [club], [False]),
        (False, [club], [False]),
        (False, [club, forgot], [False, True]),
        (False, [pest], [True]),
        (True, usual, []),
        (True, usual, []),
    ]
    assert len(walk.rows[-1]["log"]) == 3


def test_what_happens_to_what_you_write():
    keep, new, usual = "Where you wrote it", "New thread of yours", "Summarise what you write"
    bin_, none = "Not left in Trash", "No thread yet"
    assert [
        (r["what"], r["thread"], r["place"], r["labels"], r["rules"]) for r in walks.writing().rows
    ] == [
        ("Your sister", "th_2", "inbox", [], ["Join", "Summarise", "Notify", "No place yet"]),
        ("You answer", "th_2", "inbox", [], [keep, usual]),
        ("She answers", "th_2", "inbox", [], ["Replies to you", "Summarise", "Notify"]),
        ("A note in her thread", "th_2", "inbox", [], [keep, usual]),
        ("Something new", "th_3", "now", [], [new, usual, none]),
        ("About the boat, from her thread", "th_4", "archive", ["x"], ["Boat", usual]),
        ("Boat, held", "th_2", "inbox", [], ["Forgotten attachment"]),
        ("Boat, sent anyway", "th_4", "archive", ["x"], ["Boat", usual]),
        ("In trash", "th_2", "inbox", [], [keep, usual, bin_]),
        ("Its thread was deleted", "th_5", "now", [], [new, usual, none]),
    ]
