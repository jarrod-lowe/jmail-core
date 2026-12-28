"""The pre-send trigger: rules that run when you press Send, and can hold the message."""

import pytest
from test_check import MANIFESTS

from rulespike import core as core_module
from rulespike.check import problems
from rulespike.handler import run_rules
from rulespike.modules import module, parts
from rulespike.notation import parse, show, to_json
from rulespike.setup import CONTACTS, IDS, load
from rulespike.walks import BLOCKED, EMAIL, SHOP, SISTER, Walk, crashes, swap

SOFT, FIRM = "forgot-file", "everyone"
FORGOT, CLUB = "Please see attached.", {"to": ["everyone@club.example"]}


def write(text="Hello", rules=None, **more):
    """A draft in your sister's thread. `rules` are in the notation, without the `when`."""
    yours = load("pre-send") if rules is None else parse(f"when message.preSend\n{rules}")
    setup = {k: more.pop(k) for k in ("replace", "off", "plugins_off", "contacts") if k in more}
    walk = Walk("", yours=yours, **setup)
    thread = walk.mail("", SISTER, "Hello")["thread"]
    walk.core.you_draft(thread, "d1", **{"type": EMAIL, "text": text} | more)
    return walk.core


def held(answer):
    return {hold["rule"]: hold["allowSendAnyway"] for hold in answer["held"]}


# --- one list for each trigger ---


def test_when_is_on_every_rule_and_said_once_in_the_notation():
    text = 'rule a "A"\n  run message message=trigger.message\n\nwhen message.preSend\n\n'
    text += (
        'rule b "B"\n  run message message=trigger.message\n'
        '\nrule c "C"\n  run message message=trigger.message'
    )
    rules = parse(text)
    assert [r["when"] for r in rules] == ["message.arrives", "message.preSend", "message.preSend"]
    assert show(rules) == text
    assert '{"id": "b", "when": "message.preSend", "name": "B"' in to_json(rules)
    back = [rules[1], rules[0]]
    assert parse(show(back)) == back


@pytest.mark.parametrize("line", ["when", "when a.b c.d", "when now", 'when "a.b"'])
def test_when_takes_one_trigger(line):
    with pytest.raises(ValueError, match="line 1"):
        parse(line)


def test_each_trigger_runs_only_its_own_list(monkeypatch):
    seen = []

    def spy(rules, *more):
        rules = list(rules)
        seen.append([rule["id"] for rule in rules])
        return run_rules(rules, *more)

    monkeypatch.setattr(core_module, "run_rules", spy)
    core = write("Hello")
    arrives = seen.copy()
    assert not {SOFT, FIRM, "send"} & {name for ids in arrives for name in ids}
    assert core.you_send("d1")["sent"]
    assert seen[len(arrives) :] == [
        [FIRM, SOFT, "blocked-people"],
        ["send"],
        ["keep-place", "out-of-spam", "new-thread-of-yours", "summarise-yours"],
        ["saved-no-thread", "saved-no-place", "saved-not-left-in-trash"],
    ]


# --- holding, and sending anyway ---


def test_with_nothing_to_hold_it_goes():
    core = write("Hello")
    assert core.you_send("d1") == {"sent": True, "held": []}
    assert core.messages["d1"]["by"] == "you"
    assert "d1" in core.threads[core.messages["d1"]["thread"]]["messages"]
    assert core.drafts == {}


def test_a_soft_hold_can_be_sent_anyway():
    core = write(FORGOT)
    text = "You mention an attachment, but there isn't one."
    hold = {"rule": SOFT, "text": text, "allowSendAnyway": True}
    assert core.you_send("d1") == {"sent": False, "held": [hold]}
    assert "d1" in core.drafts and "d1" not in core.messages
    assert held(core.you_send("d1")) == {SOFT: True}  # only pressing Send again
    assert core.you_send("d1", anyway=True)["sent"]


def test_a_firm_hold_cant():
    core = write(**CLUB)
    for anyway in (False, True, False):
        answer = core.you_send("d1", anyway=anyway)
        assert (held(answer), answer["sent"]) == ({FIRM: False}, False)


def test_both_at_once_are_both_returned_and_the_firm_one_decides():
    core = write(FORGOT, **CLUB)
    assert held(core.you_send("d1")) == {SOFT: True, FIRM: False}
    # The soft one gives way, and the firm one doesn't.
    assert held(core.you_send("d1", anyway=True)) == {FIRM: False}


def test_editing_clears_the_mark():
    core = write(FORGOT, **CLUB)
    core.you_send("d1", anyway=True)
    assert core.drafts["d1"]["sendAnyway"]
    assert held(core.you_send("d1")) == {FIRM: False}  # it stays, until you edit the draft
    core.you_draft(core.drafts["d1"]["wantedThread"]["id"], "d1", type=EMAIL, text=FORGOT)
    assert not core.drafts["d1"]["sendAnyway"]
    assert held(core.you_send("d1")) == {SOFT: True}


HOLDS = 'rule {} "R"\n run message message=trigger.message\n holdMessage text="No"{}\n'


def test_core_never_compares_the_two_and_never_skips_a_hold():
    """`allowSendAnyway` is only what the client is told. The `if` is what lets it go."""
    says_yes = write(rules=HOLDS.format("r", " allowSendAnyway=true"))
    says_nothing = write(rules=HOLDS.format("r", ""))
    for core in (says_yes, says_nothing):  # neither checks, so each holds it again
        for anyway in (False, True, True):
            assert held(core.you_send("d1", anyway=anyway)) == {"r": True}
    says_no = write(
        rules=HOLDS.format("r", " allowSendAnyway=false").replace(
            " holdMessage", " if message.sendAnyway isNot true\n holdMessage"
        )
    )
    assert held(says_no.you_send("d1")) == {"r": False}
    assert says_no.you_send("d1", anyway=True)["sent"]


def test_saying_yes_without_checking_can_be_saved():
    (rule,) = parse(
        f'when message.preSend\nrule r "R"\n run message message=trigger.message\n'
        f" if message.hasFile is false\n{HOLD}"
    )
    rule["steps"][-1]["args"]["allowSendAnyway"] = True
    assert problems(rule, MANIFESTS, IDS) == []


def test_the_list_runs_once_for_each_press(monkeypatch):
    ran = []

    def spy(rules, *more):
        ran.append(1)
        return run_rules(rules, *more)

    monkeypatch.setattr(core_module, "run_rules", spy)
    core = write(FORGOT)
    for anyway in (False, True):
        ran.clear()
        core.you_send("d1", anyway=anyway)
        # Your list and then core's own. Once it goes, the two for what you save as well.
        assert len(ran) == (4 if anyway else 2)


# --- who it goes to ---

MANY = (
    'rule many "Many"\n run message message=trigger.message\n'
    ' if message.toCount atLeast 10\n holdMessage text="Many"'
)


@pytest.mark.parametrize(("cc", "goes"), [(5, True), (6, False)])
def test_how_many_it_goes_to(cc, goes):
    """To, Cc and Bcc together, and nobody twice."""
    to, copies = ["a@x.example", "b@x.example"], [f"c{n}@x.example" for n in range(cc)]
    core = write(rules=MANY, to=to, cc=copies, bcc=["A@x.example", "d@x.example", "e@x.example"])
    assert core.you_send("d1")["sent"] == goes


@pytest.mark.parametrize("field", ["to", "cc", "bcc"])
def test_an_address_counts_wherever_it_is_and_only_whole(field):
    assert held(write(**{field: ["x@y.example", "Everyone@Club.example"]}).you_send("d1")) == {
        FIRM: False
    }
    assert write(**{field: ["not-everyone@club.example"]}).you_send("d1")["sent"]


def test_the_same_for_mail_that_arrives():
    text = (
        'rule r "R"\n run message message=trigger.message\n'
        ' if message.toCount is 2\n if message.to contains "a@x.example"'
    )
    walk = Walk("", yours=parse(f"{text}\n labelThread label=lb_x"))
    for to, labels in ((["A@x.example"], ["x"]), (["b@x.example"], []), ([], [])):
        assert walk.mail("", SHOP, "Hello", to=to, cc=["c@x.example"])["labels"] == labels


def test_a_rule_can_give_the_list_to_a_plugin_or_the_plugin_can_read_it():
    def club(args, answers):
        both = [args["message"]["to"], args["who"]]
        return {"result": {"all": len(both[0]) if both[0] == both[1] else 0, "who": args["who"]}}

    plugin = module(
        club,
        {"all": "number", "who": "addresses"},
        {"who": "addresses", "message": parts("message", "to")},
        plugin=True,
    )
    text = (
        'rule r "R"\n run message message=trigger.message\n'
        " run club message=trigger.message who=message.to\n if club.all is 2\n"
    )
    text += ' if club.who contains "b@x.example"\n holdMessage text="No"'
    core = write(rules=text, to=["a@x.example"], bcc=["b@x.example"], replace=[plugin])
    assert held(core.you_send("d1")) == {"r": True}
    # A list goes only where one is wanted, and what a module says is one has to be.
    text = (
        'rule r "R"\n run message message=trigger.message\n'
        " run order message=trigger.message issuer=message.to\n if order.isOrder missing\n"
    )
    text += ' holdMessage text="No"'
    core = write("Order 1001", text, to=["a@x.example"])
    assert core.you_send("d1")["sent"] and "wrong kind" in core.log[-1]
    text = (
        'rule r "R"\n run contacts email="pest@pest.example"\n'
        " run club message=trigger.message who=contacts.labels\n"
    )
    core = write(rules=text, contacts=[BLOCKED], replace=[plugin])
    core.you_send("d1")
    assert "wrong kind" in core.log[-1]
    bad = module(lambda *_: {"result": {"who": [1]}}, {"who": "addresses"}, plugin=True)
    bad["manifest"]["name"] = "club"
    core = write(
        rules='rule r "R"\n run club\n if club.who exists\n holdMessage text="No"', replace=[bad]
    )
    assert core.you_send("d1")["sent"] and "Refused" in core.log[-1]


def test_a_draft_can_use_a_plugin_that_asks_about_threads():
    core = write(
        "Order 1001",
        (
            'rule r "R"\n run order message=trigger.message issuer="x"\n'
            ' if order.isOrder is true\n holdMessage text="No"'
        ),
    )
    assert held(core.you_send("d1")) == {"r": True}
    assert "find" not in wrong(
        ' run order message=trigger.message issuer="x"\n if order.isOrder is true\n' + HOLD
    )


def test_a_rule_can_see_that_one_above_it_has_held_the_message():
    text = HOLDS.format("a", "") + (
        'rule b "B"\n run message message=trigger.message\n'
        ' if message.held {}\n holdMessage text="b"'
    )
    assert held(write(rules=text.format("exists")).you_send("d1")) == {"a": True, "b": True}
    assert held(write(rules=text.format("missing")).you_send("d1")) == {"a": True}


# --- contacts, for all of them together ---


def test_contacts_answers_for_a_list_together():
    core = write()
    one = core.contact(SISTER)
    assert one == {"id": "ct_sister", "count": 1, "labels": [{"id": "lb_family"}]}
    assert core.contact([SISTER]) == core.contact([SISTER, "new@stranger.example"]) == one
    both = core.contact(
        [SISTER, SHOP, "post@email.shop.example"]
    )  # the shop's addresses are one person
    assert both == {"count": 2, "labels": [{"id": "lb_family"}, {"id": "lb_orders"}]}
    assert core.contact([]) == core.contact(["new@stranger.example"]) == {"count": 0, "labels": []}


@pytest.mark.parametrize("field", ["to", "cc", "bcc"])
def test_somebody_blocked_among_others_is_found(field):
    others = {"to": [SISTER], "cc": ["new@stranger.example"], "bcc": [SHOP]}
    others[field] = [*others[field], "Pest@Post.Pest.example"]
    core = write(contacts=[*CONTACTS, BLOCKED], **others)
    assert held(core.you_send("d1")) == {"blocked-people": True}
    assert core.you_send("d1", anyway=True)["sent"]


def test_if_nobody_in_the_list_is_blocked_it_goes():
    assert write(contacts=[*CONTACTS, BLOCKED], to=[SISTER, SHOP]).you_send("d1")["sent"]
    assert write(contacts=[*CONTACTS, BLOCKED]).you_send("d1")["sent"]


def test_a_draft_to_nobody_has_an_empty_list():
    core = write(rules=MANY.replace("message.toCount atLeast 10", "message.toCount is 0"))
    assert held(core.you_send("d1")) == {"many": True}


def test_a_file_or_only_a_quote_isnt_held():
    assert write(FORGOT, hasFile=True).you_send("d1")["sent"]
    assert write("Thanks!", quoted=FORGOT).you_send("d1")["sent"]


def test_a_note_is_never_sent_so_no_rule_sees_it():
    core = write("Hello", type={"id": "note"})
    runs = list(core.runs)
    with pytest.raises(ValueError, match="isn't a type that sends"):
        core.you_send("d1")
    assert core.runs == runs


# --- when something breaks, it goes ---


@pytest.mark.parametrize("name", ["message", "contacts"])
def test_a_module_that_breaks_holds_nothing(name):
    """`sendAnyway isNot true` holds when `message` has failed. The `if`s below it don't."""
    extra = 'rule c "C"\n run contacts email="a@b.example"\n if contacts.count is 0\n'
    extra += ' holdMessage text="Who?"'
    broken = [swap(name, crashes)]
    assert held(write(FORGOT, extra).you_send("d1")) == {SOFT: True, "c": True}
    answer = write(FORGOT, extra, replace=broken).you_send("d1")
    # What another rule could tell still counts.
    assert held(answer) == ({"c": True} if name == "message" else {SOFT: True})


FAILS = {"replace": [swap("order", crashes)]}, {"plugins_off": ["order"]}


@pytest.mark.parametrize("how", FAILS, ids=["crashes", "is off"])
@pytest.mark.parametrize("condition", ["missing", 'isNot "1234"'])
def test_a_rule_that_only_holds_as_its_plugin_failed_doesnt(condition, how):
    """`missing` and `isNot` are true of what a failed module didn't say."""
    text = (
        'rule o "O"\n run message message=trigger.message\n'
        ' run order message=trigger.message issuer="ct_shop"\n'
    )
    text += f' if order.number {condition}\n holdMessage text="No order" allowSendAnyway=false\n'
    other = (
        'rule h "H"\n run message message=trigger.message\n'
        ' if message.text contains "hi"\n holdMessage text="Hi?"'
    )
    assert held(write("Hello", text + other).you_send("d1")) == {"o": False}
    assert write("Hello", text + other, **how).you_send("d1") == {"sent": True, "held": []}
    assert held(write("Oh hi", text + other, **how).you_send("d1")) == {"h": True}


@pytest.mark.parametrize("bad", [{"if": []}, "not a step", {"run": "nothing-of-that-name"}])
def test_a_rule_that_breaks_holds_nothing_and_stops_no_other(bad):
    core = write(FORGOT)
    (rule,) = [r for r in core.rules if r["id"] == SOFT]
    rule["steps"].insert(0, bad)
    assert core.you_send("d1")["sent"]
    assert f"rule {SOFT}: " in core.log[-1]
    core = write(**CLUB)
    (rule,) = [r for r in core.rules if r["id"] == SOFT]
    rule["steps"].insert(0, bad)
    assert held(core.you_send("d1")) == {FIRM: False}


@pytest.mark.parametrize("bad", [{"if": []}, "not a step", {"run": "nothing-of-that-name"}])
def test_a_rule_that_holds_and_then_breaks_holds_nothing(bad):
    core = write(**CLUB)
    (rule,) = [r for r in core.rules if r["id"] == FIRM]
    rule["steps"].append(bad)
    assert core.you_send("d1") == {"sent": True, "held": []}
    core = write(FORGOT, **CLUB)
    (rule,) = [r for r in core.rules if r["id"] == FIRM]
    rule["steps"].append(bad)
    assert held(core.you_send("d1")) == {SOFT: True}


def test_a_hold_that_makes_no_sense_isnt_one():
    text = (
        'rule r "R"\n run message message=trigger.message\n'
        " holdMessage\n holdMessage text=5\n holdMessage text=now"
    )
    assert write("Hello", text).you_send("d1")["sent"]


def test_if_the_handler_breaks_your_rules_dont_count_and_it_goes(monkeypatch):
    core = write(**CLUB)

    def broken(only_yours):
        def run(rules, *more):
            if only_yours and isinstance(rules, list):
                return run_rules(rules, *more)
            raise RuntimeError("broken")

        return run

    # Without even "Send it", it stays a draft, with nothing held, so you see that it hasn't gone.
    monkeypatch.setattr(core_module, "run_rules", broken(False))
    assert core.you_send("d1") == {"sent": False, "held": []}
    assert "d1" in core.drafts
    monkeypatch.setattr(core_module, "run_rules", broken(True))
    assert core.you_send("d1")["sent"]


def test_no_order_and_no_send_of_your_own_beats_a_hold():
    send = 'rule s "S"\n run message message=trigger.message\n sendMessage\n'
    hold = 'rule h "H"\n run message message=trigger.message\n holdMessage text="No"\n'
    for text in (send + hold, hold + send):
        answer = write("Hello", text).you_send("d1")
        assert (held(answer), answer["sent"]) == ({"h": True}, False)
    assert held(
        write("Hello", f"{hold} stop\n{hold.replace('rule h', 'rule i')}").you_send("d1")
    ) == {"h": True}


def test_a_rule_that_is_off_or_for_new_mail_holds_nothing():
    core = write(**CLUB, off=[FIRM])
    assert core.you_send("d1")["sent"]
    walk = Walk(
        "", yours=parse('rule h "H"\n run message message=trigger.message\n holdMessage text="No"')
    )
    first = walk.mail("", SHOP, "Hello")
    assert first["place"] == "inbox"
    walk.core.you_draft(first["thread"], "d1", type=EMAIL, text="Hi")
    assert walk.core.you_send("d1")["sent"]


# --- what fits which trigger ---


def wrong(steps, when="message.preSend"):
    (rule,) = parse(
        f'when {when}\nrule r "R"\n run message message=trigger.message\n'
        f" if message.type is email\n{steps}"
    )
    return " ".join(problems(rule, MANIFESTS, IDS))


HOLD = ' holdMessage text="No"'


@pytest.mark.parametrize(
    ("steps", "why"),
    [
        (" sendMessage", "no action sendMessage"),
        (
            ' run message as m message=trigger.message\n if m.from is "a@b.example"\n' + HOLD,
            "no message.from when",
        ),
        (" if message.suspect is true\n" + HOLD, "no message.suspect when"),
        (" holdMessage", "holdMessage needs text"),
        (' if message.to is "a@b.example"\n' + HOLD, "a list needs contains"),
        (" if message.to contains now\n" + HOLD, "can't be compared"),
        (HOLD + ' allowSendAnyway="no"', "allowSendAnyway must be a yesNo"),
        (f' holdMessage text="{"x" * 201}"', "at most 200"),
        (" holdMessage text=message.subject", "must be written in the rule"),
    ],
)
def test_what_makes_no_sense_before_sending(steps, why):
    assert why in wrong(steps)


@pytest.mark.parametrize(
    ("steps", "why"),
    [
        (HOLD, "no holdMessage when message.arrives"),
        (" sendMessage", "no action sendMessage"),
        (" if message.sendAnyway is true\n notify phone=true", "no message.sendAnyway when"),
        (" if message.held exists\n notify phone=true", "no message.held when"),
        (" if message.wantedThread exists\n notify phone=true", "no message.wantedThread when"),
    ],
)
def test_or_for_new_mail(steps, why):
    assert why in wrong(steps, "message.arrives")


@pytest.mark.parametrize("when", ["message.preSend", "message.saved"])
def test_what_you_write_can_be_joined_with_no_check_of_the_sender(when):
    """And it can do all that a rule for new mail can."""
    steps = ' run order message=trigger.message issuer="ct_shop"\n joinThread thread=order.thread\n'
    steps += " tagThread value=order.number"
    steps += "\n labelThread label=lb_x\n moveThread place=archive\n notify phone=false"
    steps += '\n addMessage type=note text="x"\n summariseThread summariser=none'
    assert wrong(steps, when) == ""
    assert (
        wrong(
            " run message message=trigger.message\n run thread thread=message.thread\n"
            " if thread.place is now\n setMessage read=true"
        )
        == ""
    )
    for value in ("wantedThread", "thread"):
        steps = f" if message.{value} exists\n joinThread thread=message.{value}"
        assert wrong(steps, when) == ""


@pytest.mark.parametrize("steps", [" sendMessage", ' holdMessage text="No"'])
def test_nothing_is_held_once_it_is_saved(steps):
    assert "there is no" in wrong(steps, "message.saved")
    assert "no message.sendAnyway" in wrong(" if message.sendAnyway is true", "message.saved")


def test_what_can_be_saved():
    for rule in load("pre-send") + load("starting"):
        assert problems(rule, MANIFESTS, IDS) == []
    steps = (
        ' run contacts email="a@b.example"\n'
        " if contacts.count is 0\n run bill message=trigger.message\n"
    )
    assert wrong(f"{steps} if bill.isBill is true\n{HOLD}\n{HOLD}") == ""
    assert "no trigger" in wrong(HOLD, "message.eaten")
    (rule,) = parse(
        f'rule r "R"\n run message message=trigger.message\n if message.type is email\n{HOLD}'
    )
    del rule["when"]
    assert "no trigger" in " ".join(problems(rule, MANIFESTS, IDS))
