"""The walk-throughs. `make demo` prints them, and the tests check their rows."""

from datetime import timedelta

from rulespike import modules
from rulespike.build import READ, STOP, do, on, pick, ref, rule, run, when
from rulespike.core import DAY, START, is_open
from rulespike.setup import CONTACTS, TWO_LABELS, load, new_core, two_plugins
from rulespike.types import PRE_SEND

EMAIL, NOTE = {"id": "email"}, {"id": "note"}
BLOCKED = {"id": "ct_pest", "addresses": ["@pest.example"], "labels": ["lb_blocked"]}
SHOP, COURIER = "orders@shop.example", "track@courier.example"
CI, NAS = "builds@ci.example", "backup@nas.example"
POWER, SISTER = "bills@power.example", "sister@family.example"
WINNER = "Winner! Act now and we could all go away."  # the spam plugin gives this 92


class Walk:
    def __init__(self, title, note="", **setup):
        self.title, self.note, self.rows = title, note, []
        self.core = new_core(**setup)

    def draft(self, sender, subject, text="", day=0, **extra):
        plain = {
            "id": f"m{len(self.rows) + 1}",
            "type": EMAIL,
            "claimedFrom": sender,
            "verified": True,
            "suspect": False,
            "automatic": False,
            "subject": subject,
            "text": text,
            "references": [],
            "arrived": (START + timedelta(days=day)).date().isoformat(),
        }
        return self.core.prepare(plain | extra)

    def mail(self, what, sender, subject, text="", **extra):
        return self.commit(what, self.draft(sender, subject, text, **extra))

    def commit(self, what, draft):
        return self.show(what, self.core.commit(draft), draft["message"]["id"])

    def hours(self, what, hours):
        for plan in self.core.hours_pass(hours):
            self.show(what, plan, None)

    def day_of(self, thread):
        if thread["place"] == "day" and thread["time"]:
            return (START + timedelta(days=thread["time"]["due"] // DAY)).date().isoformat()

    def show(self, what, plan, message_id):
        rules = dict.fromkeys(self.name(a["rule"]) for a in plan["used"])
        return self.row(
            what,
            plan["thread"],
            message=message_id,
            rules=[*rules, *(["Core itself"] if plan["isFallback"] else [])],
            summary=""
            if message_id is None
            else f'"{plan["summary"]["text"]}"'
            if "text" in plan["summary"]
            else plan["summary"]["summariser"],
            notify=plan["notify"],
            reruns=plan["reruns"],
            **({"deleted": True} if plan["deleted"] else {}),
        )

    def name(self, rule_id):
        rules = [*self.core.rules, *self.core.after]
        return next(r["name"] for r in rules if r["id"] == rule_id)

    def you(self, what, act, thread, *args):
        said = act(thread, *args)
        did = said if isinstance(said, dict) else {"used": [], "notify": False}
        rules = list(dict.fromkeys(self.name(a["rule"]) for a in did["used"]))
        return self.row(what, thread, rules=rules, summary="", notify=did["notify"])

    def send(self, what, draft_id, thread=None, anyway=False, **fields):
        """Press Send, after writing or editing the draft if there are `fields`."""
        before = self.core.drafts.get(draft_id, {}).get("wantedThread", {}).get("id")
        if fields:
            self.core.you_draft(thread or before, draft_id, type=EMAIL, **fields)
        answer = self.core.you_send(draft_id, anyway)
        if answer["sent"]:
            return self.written(what, draft_id, **answer)
        rules = [self.name(hold["rule"]) for hold in answer["held"]]
        return self.row(what, thread or before, rules=rules, summary="", notify=False, **answer)

    def written(self, what, message_id, **more):
        """What became of something you sent or saved."""
        kept = self.core.messages[message_id]
        rules = [self.name(rule) for rule in kept["rules"]]
        how = kept["summary"]["summariser"]
        return self.row(what, kept["thread"], rules=rules, summary=how, notify=False, **more)

    def write(self, thread, message_id, private=False, **fields):
        """Write a note, or an email and send it. The answer is the thread it is in."""
        if private:
            self.core.you_save(thread, message_id, type=NOTE, **fields)
        else:
            self.core.you_draft(thread, message_id, type=EMAIL, **fields)
            assert self.core.you_send(message_id)["sent"]
        return self.core.messages[message_id]["thread"]

    def row(self, what, thread_id, **more):
        nothing = {"place": "", "time": None, "labels": {}, "messages": []}
        thread = self.core.threads.get(thread_id, nothing)
        messages = [self.core.messages[m] for m in thread["messages"]]
        logged = sum(len(row["log"]) for row in self.rows)
        state = {
            "place": thread["place"],
            "day": self.day_of(thread),
            "labels": sorted(label.removeprefix("lb_") for label in thread["labels"]),
            "todo": [m["text"] for m in messages if is_open(m)],
            "done": sum(bool(m.get("done")) for m in messages),
            "log": self.core.log[logged:],
        }
        self.rows.append({"what": what, "thread": thread_id, **state, **more})
        return self.rows[-1]


def put(core, thread, place, day="2027-03-20"):
    """You move it. To put it off, that is `day` with a timer to bring it back."""
    return core.you_move(thread, place, *((day, "now") if place == "day" else ()))


def order_steps(walk):
    walk.mail("Shop confirms 1001", SHOP, "Order 1001", "Thank you for your order.")
    walk.mail("Shop sends it", SHOP, "Order 1001 is on its way", "Tracking TRK-A1.", day=1)
    walk.mail("Courier has it", COURIER, "Parcel TRK-A1", "It is on its way.", day=2)
    walk.mail("Courier: delivered", COURIER, "Parcel TRK-A1", "It has been delivered.", day=3)
    return walk


def order():
    return order_steps(Walk("An order, from two senders"))


def order_two_plugins():
    note = "`order` and `courier` don't know about each other. my.parcel connects them."
    setup = {"yours": two_plugins(), "contacts": TWO_LABELS}
    return order_steps(Walk("The same, with two plugins", note, **setup))


def order_by_list():
    walk = Walk("A shop that sends through a mailing list")
    walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.", list="shop-mail")
    walk.mail("A newsletter", "news@garden.example", "Spring", "Seeds.", list="garden")
    return walk


def question():
    walk = Walk(
        "You ask the shop a question midway",
        "You wrote in it, and it is archived with the rest. Only what is open keeps it.",
    )
    first = walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you for your order.")
    walk.you("You ask: when?", walk.write, first["thread"], "you1")
    answer = "Order 1001 should leave on Tuesday."
    walk.mail("Shop answers", SHOP, "Re: Order 1001", answer, references=["you1"])
    walk.mail("Shop sends it", SHOP, "Order 1001 is on its way", "TRK-A1")
    walk.mail("Courier: delivered", COURIER, "Parcel TRK-A1", "It has been delivered.")
    return walk


def two_orders():
    walk = Walk("Two orders at once from one shop")
    for number in (1001, 1002):
        walk.mail(f"Shop confirms {number}", SHOP, f"Order {number}", "Thank you.")
    walk.mail("Shop sends 1002", SHOP, "Order 1002 is on its way", "TRK-B2")
    walk.mail("Courier: B2 delivered", COURIER, "Parcel TRK-B2", "It has been delivered.")
    return walk


def same_moment():
    note = "Both are prepared before either is stored. The second finds an answer changed."
    walk = Walk("Two emails about one order at the same moment", note)
    one = walk.draft(SHOP, "Order 1001", "Thank you.", id="m1")
    two = walk.draft(SHOP, "Order 1001", "Your receipt.", id="m2")
    walk.commit("Confirmation", one)
    walk.commit("Receipt, at once", two)
    return walk


def courier_first(**setup):
    note = "The tag follows the message that your rule joined, so delivery finds the order."
    walk = Walk("The courier writes before the shop does", note, **setup)
    walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("Courier has it", COURIER, "Parcel TRK-A1", "It is on its way.")
    walk.mail("Shop sends it", SHOP, "Order 1001 is on its way", "TRK-A1")
    walk.mail("Courier: delivered", COURIER, "Parcel TRK-A1", "It has been delivered.")
    return walk


def two_parcels(**setup):
    note = "The order is done only when every parcel that was tagged has been delivered."
    walk = Walk("One order in two parcels", note, **setup)
    walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("Shop sends one", SHOP, "Order 1001 is on its way", "TRK-A1")
    walk.mail("Shop sends two", SHOP, "Order 1001 is on its way", "TRK-A2")
    walk.mail("Courier: A1 delivered", COURIER, "Parcel TRK-A1", "It has been delivered.")
    walk.mail("Courier has A2", COURIER, "Parcel TRK-A2", "It is on its way.")
    walk.mail("Courier: A2 delivered", COURIER, "Parcel TRK-A2", "It has been delivered.")
    return walk


def many_addresses():
    note = "One contact holds both of the shop's domains, and so every subdomain."
    walk = Walk("A shop that writes from everywhere, and sells", note)
    walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("From a subdomain", "post@email.shop.example", "Order 1001 is on its way", "TRK-A1")
    walk.mail("From another domain", "care@shop-mail.example", "About order 1001", "Any trouble?")
    walk.mail("A sale, by a list", "news@email.shop.example", "Sale!", "Half price.", list="sale")
    return walk


def new_shop():
    note = "Only the address book changes. Both shops have an order 1001."
    walk = Walk("A second shop, given the Orders label", note)
    walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("Books, not yet added", "hello@books.example", "Order 1001", "Thank you.")
    walk.core.add_contact(
        {"id": "ct_books", "addresses": ["@books.example"], "labels": ["lb_orders"]}
    )
    walk.mail("Books, once added", "hello@books.example", "Order 1001", "Thank you.")
    walk.mail("Books, other address", "post@books.example", "Order 1001 is on its way", "TRK-K1")
    walk.mail("Courier: K1 delivered", COURIER, "Parcel TRK-K1", "It has been delivered.")
    return walk


def builds():
    walk = Walk("A build fails, fails again, passes, and fails next week")
    for what, result, day in (
        ("Fails", "failed", 0),
        ("Fails again", "failed", 0),
        ("Passes", "passed", 1),
        ("Fails next week", "failed", 8),
    ):
        walk.mail(what, CI, f"Build {result} on main", day=day)
    return walk


PASSED = [
    rule(
        "passed",
        READ,
        when("message.from", "is", "builds@ci.example"),
        run("build", message=ref("trigger.message")),
        when("build.result", "is", "passed"),
        do("joinThread", thread=ref("build.thread")),
        do("finishMessages", rule=pick("build-failed")),
        do("moveThread", place=pick("archive")),
        do("deleteForGood"),
        STOP,
        name="Build passed, and deleted",
    )
]


def deletes():
    note = "It finishes the step, and archives the thread. With no thread, none is made."
    walk = Walk("A pass that deletes itself", note, yours=PASSED + load("yours"))
    walk.mail("Fails", CI, "Build failed on main")
    walk.mail("Passes", CI, "Build passed on main")
    walk.mail("Another passes", CI, "Build passed on docs")
    return walk


def pass_first():
    walk = Walk("The pass arrives before the failure", "The next step is left for you to finish.")
    walk.mail("Passes", CI, "Build passed on main")
    walk.mail("Fails, late", CI, "Build failed on main")
    return walk


def backups():
    walk = Walk("Backups, in a thread you picked")
    walk.mail("Fine", NAS, "Backup succeeded")
    walk.mail("Failed", NAS, "Backup failed", day=1)
    walk.mail("Fine again", NAS, "Backup succeeded", day=2)
    walk.mail("Not verified", NAS, "Backup succeeded", day=3, verified=False)
    return walk


def bills():
    walk = Walk("Bills, with good and bad dates")
    amount = "Amount due $120."
    for what, due in (
        ("Due in 20 days", " Due 2027-03-21."),
        ("Due in 2099", " Due 2099-01-01."),
        ("Due last year", " Due 2026-03-01."),
        ("No date", ""),
        ("Due tomorrow", " Due 2027-03-02."),
    ):
        walk.mail(what, POWER, "Your bill", amount + due)
    walk.mail("2099, by a list", POWER, "Your bill", f"{amount} Due 2099-01-01.", list="power")
    walk.mail("Not a bill, by a list", POWER, "Outage", "On Sunday.", list="power")
    return walk


def sister():
    walk = Walk("Your sister's email scores 92", contacts=[*CONTACTS])
    walk.mail("In your contacts", SISTER, "Holiday", WINNER)
    walk.mail("Forged", SISTER, "Holiday", WINNER, verified=False)
    walk.mail("Forged, scores 0", SISTER, "Holiday", "Send money.", verified=False)
    walk.core.contacts.clear()
    walk.mail("Not in your contacts", SISTER, "Holiday", WINNER)
    return walk


def forged_shop():
    walk = Walk("Somebody forges the shop, with a real order number")
    walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("Forged", SHOP, "Order 1001", "It has been delivered. TRK-A1", verified=False)
    walk.mail("Shop sends it", SHOP, "Order 1001 is on its way", "TRK-A1")
    return walk


def others():
    walk = Walk("The clinic, a login code, a newsletter, and suspect mail")
    walk.mail("Clinic, not verified", "desk@clinic.example", "Results", "...", verified=False)
    walk.mail("Login code", "login@bank.example", "Your code is 123456")
    walk.hours("An hour later", 1)
    walk.mail("Newsletter", "news@garden.example", "Spring", "Seeds.", list="garden")
    walk.mail("Suspect", SISTER, "Hello", "...", suspect=True, verified=False)
    return walk


# --- modules that misbehave ---


def crashes(*_):
    raise RuntimeError("broken")


def times_out(args, answers):
    raise TimeoutError("took more than 2 seconds")


def forbidden(args, answers):
    return {"questions": [modules.ask("thread", "build.branch", "ci.example/main")]}


def invents_thread(args, answers):
    return {"result": {"thread": {"id": "th_backups"}}}


def swap(name, run):
    """The module `name`, with another function inside."""
    all_modules = modules.BUILT_IN + modules.PLUGINS
    old = next(m for m in all_modules if m["manifest"]["name"] == name)
    return old | {"run": run}


def bad_modules():
    out = []
    for bad, note in (
        (crashes, "crashes"),
        (times_out, "times out"),
        (forbidden, "asks about another module's tags"),
        (invents_thread, "makes up a thread's ID"),
    ):
        walk = Walk(f"`order` {note}", replace=[swap("order", bad)])
        walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.", list="shop-mail")
        out.append(walk)
    walk = Walk("`bill` crashes, and the bill came by a list", replace=[swap("bill", crashes)])
    walk.mail("A bill", POWER, "Your bill", "Amount due $120.", list="power")
    return [*out, walk]


EXCEPT = [
    rule(
        "quiet",
        READ,
        run("contacts", email=ref("message.from")),
        when("contacts.labels", "containsNot", pick("lb_family")),
        do("notify", phone=False),
        description="Nothing reaches the phone, except from family.",
    ),
    rule(
        "sales",
        READ,
        run("contacts", email=ref("message.from")),
        when("contacts.labels", "contains", pick("lb_orders")),
        run("email", message=ref("trigger.message")),
        when("email.list", "exists"),
        when("message.subject", "containsNot", "order", "refund"),
        do("moveThread", place=pick("archive")),
        description="A shop's mailing list is archived, except when it is about an order.",
    ),
]


def exceptions():
    note = "Each exception is one more `if`, with containsNot."
    walk = Walk(
        "Quiet except from family, and sales except about an order",
        note,
        yours=EXCEPT,
    )
    walk.mail("A stranger", "new@stranger.example", "Hello")
    walk.mail("Your sister", SISTER, "Hello")
    walk.mail("A sale", SHOP, "Half price", list="shop-mail")
    walk.mail("An order, by a list", SHOP, "Order 1001", "Thank you.", list="shop-mail")
    return walk


def broken_rule():
    note = "One stored step makes no sense. That rule ends there, and the others run."
    broken = [{"id": "bad", "when": "message.arrives", "name": "Bad", "steps": [{"if": []}]}]
    walk = Walk("A rule that breaks", note, yours=[*broken, *load("yours")])
    first = walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("A reply", SHOP, "Re: Order 1001", "...", references=[first["message"]])
    return walk


def before_sending():
    note = "A second trigger, with a list of its own. A rule holds the message before it goes."
    walk = Walk("You press Send", note, yours=load("pre-send"), contacts=[*CONTACTS, BLOCKED])
    thread = walk.mail("Your sister", SISTER, "Hello")["thread"]
    forgot = "The photos are attached. Please see attached."
    walk.send("You forget the file", "d1", thread, text=forgot)
    walk.send("Sent anyway", "d1", anyway=True)
    walk.send("You forget again", "d2", thread, text=forgot)
    walk.send("With the file added", "d2", text=forgot, hasFile=True)
    walk.send("Only she says it", "d3", thread, text="Lovely!", quoted=forgot)
    everyone = ["Everyone@club.example"]
    walk.send("To the whole club", "d4", thread, text="Hello all", cc=everyone)
    walk.send("That one, anyway", "d4", anyway=True)
    walk.send("Both", "d5", thread, text=forgot, bcc=everyone)
    friends = {"to": [SISTER, "aunt@family.example"], "bcc": ["pest@post.pest.example"]}
    walk.send("Somebody blocked, in Bcc", "d6", thread, text="Our news", **friends)
    walk.send("Sent to them anyway", "d6", anyway=True)
    for one in walk.core.rules:
        if one["when"] == "message.preSend":
            one["steps"].insert(0, {"if": []})
    walk.send("The rules are broken", "d4")
    return walk


def about_the_boat(thread):
    return rule(
        "boat",
        READ,
        when("message.subject", "startsWith", "Boat:"),
        do("joinThread", thread=pick(thread)),
        do("labelThread", label=pick("lb_x")),
    )


def writing():
    note = "A third list, for what you send or save. A rule puts it in its thread."
    walk = Walk("What you write", note, yours=[])
    first = walk.mail("Your sister", SISTER, "Hello")
    thread = first["thread"]
    walk.send("You answer", "y1", thread, text="Hi")
    walk.mail("She answers", SISTER, "Re: Hello", references=[first["message"], "y1"])
    walk.write(thread, "n1", private=True, text="Her birthday is soon")
    walk.written("A note in her thread", "n1")
    walk.send("Something new", "y2", text="Hi all")
    boat = walk.core.new_thread("archive")
    walk.core.rules += on(PRE_SEND, about_the_boat(boat))
    forgot = {"subject": "Boat: photos", "text": "See attached."}
    walk.send("About the boat, from her thread", "y3", thread, subject="Boat: paint", text="Red?")
    walk.send("Boat, held", "y4", thread, **forgot)
    walk.send("Boat, sent anyway", "y4", anyway=True)
    walk.core.you_move(thread, "trash")
    walk.send("In trash", "y5", thread, text="One more thing")
    walk.core.you_draft(thread, "y6", type=EMAIL, text="And another")
    walk.core.you_delete(thread)
    walk.send("Its thread was deleted", "y6")
    return walk


def time_comes():
    note = "Two lists for a thread: when its timer comes, and when it has moved. Trash has 30 days."
    walk = Walk("A day comes, and then 30 more", note)
    thread = walk.mail("Your sister", SISTER, "Hello")["thread"]
    walk.you("You choose 5 March", walk.core.you_move, thread, "day", "2027-03-05", "now")
    walk.hours("5 March", 4 * DAY)
    walk.you("You put it in trash", walk.core.you_move, thread, "trash")
    walk.hours("30 days later", 30 * DAY)
    return walk


def no_rules():
    walk = Walk("Only the starting rules", yours=[])
    first = walk.mail("Shop confirms", SHOP, "Order 1001", "Thank you.")
    walk.mail("Newsletter", "news@garden.example", "Spring", "Seeds.", list="garden")
    walk.mail("A reply", SHOP, "Re: Order 1001", "...", references=[first["message"]])
    return walk


def all_walks():
    single = (
        order,
        order_two_plugins,
        order_by_list,
        question,
        two_orders,
        same_moment,
        writing,
        time_comes,
        courier_first,
        two_parcels,
        many_addresses,
        new_shop,
        builds,
        deletes,
        pass_first,
        backups,
        bills,
        sister,
        forged_shop,
        others,
        no_rules,
        broken_rule,
        exceptions,
        before_sending,
    )
    return [walk() for walk in single] + bad_modules()
