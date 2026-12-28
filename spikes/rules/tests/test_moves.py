"""A move takes the whole thread, from any place. A careful rule looks first, as core doesn't."""

import pytest
from test_core import check
from test_saved import STRANGER, her_thread

from rulespike.core import PLACES
from rulespike.notation import parse
from rulespike.setup import CONTACTS, load
from rulespike.walks import CI, EMAIL, SHOP, SISTER, Walk

LOOK = """
  run findThread message=trigger.message
  run thread thread=findThread.thread
  if {}"""
SALE = """
rule sale "Sale"
  run message message=trigger.message
  if message.subject contains "sale"{}
  moveThread place={}"""


def sale(look="", to="archive", before="inbox", read=False, **setup):
    """Your sister wrote, and then somebody answers with a sale, which a rule files."""
    walk = Walk("", yours=parse(SALE.format(LOOK.format(look) if look else "", to)), **setup)
    first = walk.mail("", STRANGER, "Hello")
    walk.core.you_move(first["thread"], before, "2027-03-20")
    walk.core.messages["m1"]["read"] = read
    row = walk.mail("", SHOP, "A sale", references=["m1"])
    assert row["thread"] == first["thread"]
    check(walk)
    return row["place"]


@pytest.mark.parametrize("before", ["inbox", "now", "desk", "day"])
@pytest.mark.parametrize("to", ["archive", "trash", "spam"])
def test_a_danger_a_careless_rule_hides_mail_you_havent_seen(before, to):
    """Core doesn't prevent it. RULES.md says so, under "What core doesn't stop"."""
    assert sale(to=to, before=before) == to


def test_a_careful_one_leaves_it():
    unread = "thread.hasUnread is false"
    assert sale(unread) == "inbox"
    assert sale(unread, read=True) == "archive"  # it doesn't count the sale itself
    shown = "thread.place isNot inbox, now, listen, desk, think, day"
    for before in ("inbox", "desk", "day", "archive", "trash"):
        expected = {"archive": "archive", "trash": "archive", "inbox": "inbox"}
        assert sale(shown, before=before) == expected.get(before, "now")


def test_what_you_or_a_rule_wrote_is_never_unread():
    careful = 'rule note "Note"\n addMessage type=note text="1"' + SALE.format(
        LOOK.format("thread.hasUnread is false"), "archive"
    )
    walk = her_thread(careful)
    walk.core.messages["m1"]["read"] = True
    walk.write("th_2", "y1")
    walk.write("th_2", "n1", private=True)
    assert walk.mail("", SHOP, "A sale", references=["m1"])["place"] == "archive"


def test_has_open_is_about_the_rest_of_the_thread_and_what_the_rules_above_have_done():
    text = """
rule finish "Finish"
  run message message=trigger.message
  if message.subject is "done"
  finishMessages rule=build-failed

rule see "See"
  run findThread message=trigger.message
  joinThread thread=findThread.thread
  run message message=trigger.message
  run thread thread=message.thread
  if thread.hasOpen is true
  labelThread label=lb_x"""
    walk = Walk("", yours=load("yours") + parse(text))
    walk.mail("", CI, "Build failed on main")
    assert walk.mail("", SHOP, "Hello", references=["m1"])["labels"] == ["broken", "builds", "x"]
    walk.core.you_label("th_2", "lb_y")
    walk.core.threads["th_2"]["labels"].pop("lb_x")
    assert "x" not in walk.mail("", SHOP, "done", references=["m1"])["labels"]


def test_the_first_to_choose_still_wins():
    text = 'rule a "A"\n moveThread place=desk\nrule b "B"\n moveThread place=trash'
    assert Walk("", yours=parse(text)).mail("", SHOP, "Hello")["place"] == "desk"


@pytest.mark.parametrize("before", PLACES)
def test_a_delay_is_set_wherever_the_thread_is_and_replaces_its_time(before):
    text = """rule l "L"
  run message message=trigger.message
  if message.subject is "Re"
  moveThreadLater place=trash hours=5"""
    walk = her_thread(text, off=["answers", "back-again"])
    walk.core.you_move("th_2", before, "2027-03-20")
    row = walk.mail("", STRANGER, "Re", references=["m1"])
    if before == "spam":  # a stranger can't join it there
        assert row["thread"] != "th_2"
        return
    thread = walk.core.threads["th_2"]
    assert (row["thread"], thread["time"]) == ("th_2", {"due": 5, "next": "trash", "by": "l"})
    assert thread["place"] == ("inbox" if before == "trash" else before)
    # Another message ends it, unless its own rule sets one.
    walk.core.you_move("th_2", "now")
    walk.mail("", STRANGER, "Re", references=["m1"])
    walk.mail("", STRANGER, "Hello", references=["m1"])
    assert walk.core.threads["th_2"]["time"] is None


@pytest.mark.parametrize("place", ["trash", "spam"])
def test_going_into_trash_again_starts_its_days_again(place):
    core = her_thread(f'rule r "R"\n joinThread thread=th_2\n moveThread place={place}').core
    core.you_move("th_2", "trash")
    core.hours_pass(24)
    core.commit(core.prepare(core.messages["m1"]["message"] | {"id": "m2", "verified": True}))
    assert core.threads["th_2"]["time"]["due"] == 31 * 24


def test_a_blocked_person_in_a_group_conversation_doesnt_take_it_to_spam():
    pest = {"id": "ct_pest", "addresses": ["pest@pest.example"], "labels": ["lb_blocked"]}
    for verified in (True, False):
        walk = Walk("", contacts=[*CONTACTS, pest])
        group = {"to": ["you@home.example", "pest@pest.example", SISTER]}
        first = walk.mail("", SISTER, "The boat", **group)
        walk.core.you_draft(first["thread"], "y1", type=EMAIL, to=[SISTER])
        walk.core.you_send("y1")
        said = {"references": ["m1", "y1"], "verified": verified}
        row = walk.mail("", "pest@pest.example", "Re: The boat", **said, **group)
        assert (row["thread"] != first["thread"], row["place"]) == (True, "spam")
        assert walk.core.threads[first["thread"]]["place"] == "now"
        # And an answer to that by somebody else goes on where it was.
        again = walk.mail("", SISTER, "Re: The boat", references=["m1", "y1", "m2"], **group)
        assert (again["thread"], again["place"]) == (first["thread"], "now")
        check(walk)


# --- joining ---


@pytest.mark.parametrize("verified", [True, False])
def test_anybody_can_be_joined_to_a_thread_you_picked_but_suspect_mail_and_not_in_spam(verified):
    rule = parse('rule r "R"\n joinThread thread=th_backups')
    walk = Walk("", yours=rule, off=["suspect-mail"])
    assert walk.mail("", SHOP, "Hi", verified=verified)["thread"] == "th_backups"
    alone = [walk.mail("", SHOP, "Hi", verified=verified, suspect=True)["thread"]]
    walk.core.you_move("th_backups", "spam")
    alone.append(walk.mail("", SHOP, "Hi", verified=verified)["thread"])
    walk.core.you_delete("th_backups")
    alone.append(walk.mail("", SHOP, "Hi", verified=verified)["thread"])
    assert len({*alone, "th_backups"}) == 4
    check(walk)
