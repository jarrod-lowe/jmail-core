"""Core: what is stored, the answers to questions, and carrying out what the rules asked for.

Everything is in memory. `prepare` runs the rules, and `commit` checks that no answer has changed.
"""

import json
from datetime import date, timedelta

from rulespike.exchange import exchange
from rulespike.handler import run_groups

YOURS = "yours"
WAITING = ("listen", "desk", "think", "day")
HIDDEN = ("spam", "trash")
PLACES = ("inbox", "now", "archive", *WAITING, *HIDDEN)
FURTHEST = 400  # days ahead, whatever a module says


class Core:
    def __init__(self, modules, first, yours, last, contacts=()):
        self.modules = {}
        for module in modules:
            self.register(module)
        self.groups = [
            {"name": "first", "rules": first, "stopEndsEverything": True},
            {"name": YOURS, "rules": yours, "stopEndsEverything": False},
            {"name": "last", "rules": last, "stopEndsEverything": True},
        ]
        self.contacts = list(contacts)
        self.threads, self.messages, self.tags = {}, {}, {}
        self.runs, self.log = [], []

    def register(self, module):
        name, questions = module["manifest"]["name"], module["manifest"]["questions"]
        own = all(q.startswith(f"thread by {name}.") for q in questions)
        if name == "my" or name in self.modules or (module["plugin"] and not own):
            raise ValueError(f"{name}: the name is taken, or it asks about what isn't its own")
        self.modules[name] = module

    # --- a message arrives ---

    def receive(self, mail):
        return self.commit(self.prepare(mail))

    def prepare(self, mail):
        """Run the rules. Nothing is stored, so two messages can be prepared side by side."""
        message = {k: v for k, v in mail.items() if k != "verified"}
        message["claimedDomain"] = mail["claimedFrom"].rpartition("@")[2]
        if mail["verified"]:
            message |= {"from": mail["claimedFrom"], "domain": message["claimedDomain"]}
        draft = {"message": message, "results": {}, "failed": set(), "reruns": 0}
        self.run_rules(draft)
        return draft

    def run_rules(self, draft):
        draft["asked"] = []
        draft["actions"] = run_groups(
            self.groups, lambda name, args, actions: self.call(draft, name, args, actions)
        )

    def commit(self, draft):
        """Store the message. If any answer has changed since, run all the rules again first."""
        message = draft["message"]
        if message["id"] in self.messages:
            return None
        while any(self.answer(message, q, so_far) != a for q, so_far, a in draft["asked"]):
            draft["reruns"] += 1
            self.run_rules(draft)
        plan = self.decide(message, draft["actions"], draft["failed"])
        self.store(message, plan)
        return plan | {"reruns": draft["reruns"]}

    # --- modules, and their questions ---

    def call(self, draft, name, args, actions):
        """A module's values: kept ones, if every answer they came from is still the same."""
        message, so_far = draft["message"], list(actions)

        def ask(question):
            answer = self.answer(message, question, so_far)
            asked.append((question, so_far, answer))
            return answer

        key = json.dumps([name, self.modules[name]["manifest"]["version"], args], sort_keys=True)
        values, before = draft["results"].get(key, ({}, None))
        asked = []
        if before is None or any(ask(question) != answer for question, answer in before):
            asked, values = [], {}
            self.runs.append((message["id"], name))
            try:
                values = exchange(self.modules[name], message, args, ask)
            except Exception as error:
                draft["failed"].add(name)
                self.log.append(f"{name}: {type(error).__name__}: {error}")
            draft["results"][key] = (values, [(q, a) for q, _, a in asked])
        draft["asked"] += asked
        return values

    def answer(self, message, question, actions):
        find, by, value = question["find"], question["by"], question["is"]
        if find == "contact":
            return self.contact(value)
        if find == "youWrote":
            thread = self.threads.get(value, {"messages": []})
            return any(self.messages[m]["by"] == "you" for m in thread["messages"])
        if find == "decided":
            plan = self.decide(message, actions)
            return {"isNew": plan["isNew"], "place": {"place": plan["place"]}}
        if by == "message.id":
            found = self.messages[value]["thread"] if value in self.messages else None
        else:
            found = self.live(self.tags.get((by, value)))
        # Always a thread: one that isn't there yet has a name of its own.
        return {"thread": {"thread": found or f"new:{by}={value}"}, "isNew": found is None}

    def live(self, thread_id):
        """A thread in spam can't be joined, so a tag that leads there leads nowhere."""
        thread = self.threads.get(thread_id)
        return thread_id if thread and thread["place"] != "spam" else None

    def contact(self, address):
        """An exact address beats a whole domain, which doesn't include its subdomains."""
        address = address.casefold()
        for wanted in (address, "@" + address.rpartition("@")[2]):
            found = [c for c in self.contacts if wanted in c["addresses"]]
            if found:
                groups = sorted({g for c in found for g in c["groups"]})
                return {"count": len(found), "groups": [{"group": g} for g in groups]}
        return {"count": 0, "groups": []}

    # --- what the actions come to. This only reads ---

    def decide(self, message, actions, failed=()):
        def every(verb):
            return [a for a in actions if a["do"] == verb]

        def value(action, name="value", default=None):
            return action["with"].get(name, {"value": default})["value"]

        def picked(action, kind):
            """What the action points at. Text from a message is never a target."""
            target = value(action)
            return target.get(kind) if isinstance(target, dict) else None

        joined = self.join(message, every("joinThread"), picked)
        chosen_by_you = bool(joined) and joined["group"] == YOURS
        target = picked(joined, "thread") if joined else None
        thread = self.threads.get(target)
        plan = {
            "thread": target if thread else None,
            "isNew": thread is None,
            "chosenByYou": chosen_by_you,
            "used": [joined] if joined else [],
        }

        finishes = {picked(a, "rule"): a for a in every("finish")}
        steps = [s for s in thread["steps"] if not s["done"]] if thread else []
        plan["finish"] = [s for s in steps if s["by"] in finishes]
        still_open = {s["by"] for s in steps if s not in plan["finish"]}
        plan["add"] = []
        for action in every("addMessage"):
            if picked(action, "type") == "next-step" and action["rule"] not in still_open:
                still_open.add(action["rule"])
                step = {"text": value(action, "text"), "by": action["rule"], "done": False}
                plan["add"].append(step)
                plan["used"].append(action)

        kept = not chosen_by_you or bool(thread and thread["kept"])
        plan["kept"], can_sweep = kept, not kept and not still_open
        place = self.place(message, thread, every("moveTo"), picked, value, can_sweep)
        plan["place"], plan["day"], mover = place
        plan["labels"] = {picked(a, "label") for a in every("addLabel")} - {None}
        plan["used"] += [a for a in every("addLabel") if picked(a, "label")]
        plan["used"] += [a for a in every("finish") if plan["finish"]] + ([mover] if mover else [])
        plan["tags"] = [
            (key, str(arg["value"]))
            for action in every("tagThread")
            for name, arg in action["with"].items()
            if (key := tag_key(name, arg)) and (action["group"] != YOURS or "from" in message)
        ]
        later = next(iter(every("moveLater")), None)
        plan["later"] = None
        allowed = later and picked(later, "place") in ("archive", "trash")
        if allowed and plan["place"] in ("inbox", "now") and (thread is None or can_sweep):
            plan["later"] = {"place": picked(later, "place"), "hours": value(later, "hours")}
        plan["read"] = bool(every("markRead"))
        plan["senderKind"] = next((value(a) for a in every("senderKind")), None)
        summary = next(iter(every("summary")), None)
        plan["summary"] = (value(summary) or value(summary, "text")) if summary else "none"
        plan["notify"] = next((value(a) for a in every("notify")), False)
        chosen = [a for verb in ("summary", "notify", "moveLater") for a in every(verb)[:1]]
        plan["used"] += [a for a in chosen if a["group"] == YOURS]

        plan["used"].sort(key=actions.index)

        if plan["summary"] == "ai" and self.might_be_private(failed):
            plan["summary"] = "none"
        if plan["place"] in HIDDEN:
            plan |= {"add": [], "labels": set(), "notify": False}
        if plan["place"] == "spam":
            plan |= {"tags": [], "summary": "none"}
        return plan

    def join(self, message, actions, picked):
        """The first `joinThread` that can be done. None leaves the message in a new thread."""
        for action in actions:
            target = picked(action, "thread")
            if action["group"] == YOURS and "from" not in message:
                continue  # a stranger could forge their way in
            if target and (target.startswith("new:") or self.live(target)):
                return action
        return None

    def place(self, message, thread, actions, picked, value, can_sweep):
        """Where the thread goes, its day, and the action that chose. See ORGANISING.md,
        "When your rule moves a thread"."""
        now = thread["place"] if thread else None
        for action in actions:
            to, day = picked(action, "place"), value(action, "day")
            if to not in PLACES or (to == "day" and not usable_day(message, day)):
                continue
            day = day if to == "day" else None
            if now is None:
                return to, day, action
            stays = now, thread["day"], action
            if to in HIDDEN:
                return stays  # only a new thread starts there
            if action["group"] != YOURS or now in ("archive", "trash"):
                return to, day, action
            if to == "archive" and value(action, "wholeThread", False) and can_sweep:
                return to, day, action
            if now in WAITING and to in ("inbox", "now"):
                continue  # "Answers" decides
            return stays
        return (now, thread["day"], None) if thread else ("inbox", None, None)

    def might_be_private(self, failed):
        """A module failed, and one of your rules that uses it could have said "none"."""
        return any(
            any(step.get("run") in failed for step in rule["steps"])
            and {"do": "summary", "with": {"value": "none"}} in rule["steps"]
            for group in self.groups
            for rule in group["rules"]
        )

    # --- writing ---

    def new_thread(self, place, thread_id=None):
        thread_id = thread_id or f"th_{len(self.threads) + 1}"
        empty = {"messages": [], "labels": set(), "steps": [], "tags": set(), "kept": False}
        self.threads[thread_id] = empty | {"place": place, "day": None, "later": None}
        return thread_id

    def store(self, message, plan):
        thread_id = plan["thread"] = plan["thread"] or self.new_thread(plan["place"])
        thread = self.threads[thread_id]
        thread["messages"].append(message["id"])
        self.messages[message["id"]] = {
            "by": "them",
            "thread": thread_id,
            "read": plan["read"],
            "message": message,
            "chosenByYou": plan["chosenByYou"],
        }
        for tag in plan["tags"]:
            self.tag(tag, thread_id, may_move=plan["chosenByYou"])
        for step in plan["finish"]:
            step["done"] = True
        thread["steps"] += plan["add"]
        thread["labels"] |= plan["labels"]
        thread |= {"place": plan["place"], "day": plan["day"], "later": plan["later"]}
        # Whatever was kept has been dealt with once the thread is archived.
        thread["kept"] = plan["kept"] and plan["place"] != "archive"

    def tag(self, tag, thread_id, may_move):
        """A tag leads to one thread. It moves only for a message that your rule put there."""
        old = self.live(self.tags.get(tag))
        if old and old != thread_id and not may_move:
            return
        if old:
            self.threads[old]["tags"].discard(tag)
        self.tags[tag] = thread_id
        self.threads[thread_id]["tags"].add(tag)

    # --- what the user does, and time passing ---

    def you_write(self, thread_id, message_id):
        self.threads[thread_id]["messages"].append(message_id)
        self.threads[thread_id] |= {"kept": True, "later": None}
        self.messages[message_id] = {"by": "you", "thread": thread_id, "read": True}

    def you_move(self, thread_id, place):
        self.threads[thread_id] |= {
            "place": place,
            "day": None,
            "later": None,
            "kept": place != "archive",
        }

    def hours_pass(self, hours):
        for thread in self.threads.values():
            if thread["later"] and thread["later"]["hours"] <= hours:
                thread |= {"place": thread["later"]["place"], "later": None}


def tag_key(name, arg):
    """`tagThread order.number` takes its key from the reference, by the module's real name. The
    only other keys are the user's own, `my.` something."""
    return arg["source"] if name == "value" else name if name.startswith("my.") else None


def usable_day(message, day):
    if not isinstance(day, str):
        return False
    today = date.fromisoformat(message["arrived"])
    return today < date.fromisoformat(day) <= today + timedelta(days=FURTHEST)
