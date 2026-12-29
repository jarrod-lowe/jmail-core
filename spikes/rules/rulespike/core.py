"""Core: what is stored, the answers to questions, and carrying out what the rules asked for.

Everything is in memory. `prepare` runs the rules for new mail, and `commit` checks that no answer
has changed. For what you write, `you_send` and `you_save` do it all.
"""

import json
from copy import deepcopy
from datetime import datetime, timedelta
from math import ceil

from rulespike.exchange import IDS, PARTS, Refused, exchange, is_id
from rulespike.handler import run_rules
from rulespike.senders import domains
from rulespike.types import ARRIVES, MOVED, PRE_SEND, SAVED, TIME, TYPES, can_add

BY_REPLY = "findThread.thread"  # where a reply header leads, whoever sent it
HIDDEN = ("spam", "trash")
PLACES = ("inbox", "now", "archive", "listen", "desk", "think", "day", *HIDDEN)
# A field of a message that `setMessage` can set: what it may be, and what counts if several rules
# set it. A new field is one more row.
FIELDS = {
    "read": {"kind": "yesNo", "allowed": (True,), "combine": any},
    "senderKind": {
        "kind": "text",
        "allowed": ("person", "organisation", "bulk", "notification", "unknown"),
        "combine": lambda values: next(iter(values), None),
    },
}
# The summarisers built in are these and `text`, your own. "none" keeps the text from all others.
STANDARD, NONE = {"summariser": "standard"}, {"summariser": "none"}
SUMMARISERS = ("standard", "none", "text")
# Labels that core makes. They are about mail, so none goes on a person.
BUILT_IN_LABELS = ("flagged", "unread", "sent", "drafts", "all")
# When the clock starts, which is also when a day starts in this account, and the hours in a day.
# The clock is in the account's time zone, and the spike has no summer time.
START, DAY = datetime(2027, 3, 1, 7), 24
FURTHEST = 400  # days ahead that a timer can be set, whatever a module says
# What an action's argument holds, if its name doesn't say so.
HOLDS = {"next": "place", "at": "time"}
ON_MESSAGE = ("setMessage", "holdMessage", "sendMessage")
GUARDED = ("holdMessage", "deleteForGood")
LOOKS = 2  # threads that a message's rules can look at, besides its own
MOST = 2  # messages added because of one that arrives, and finished


class TooMany(Refused):
    """One thread more than the rules can look at."""


class Core:
    def __init__(self, modules, rules, after, contacts=(), labels=(), off=()):
        """`rules` has the account's rules in their order. Those with the same `when` are one list.
        `after` has core's own, which run once those are done, so that no `stop` skips them."""
        self.rules, self.after, self.modules = rules, after, {}
        for module in modules:
            self.register(module)
        self.contacts, self.labels = [], set(labels)  # the labels of the user's own
        for contact in contacts:
            self.add_contact(contact)
        self.threads, self.messages, self.tags, self.drafts = {}, {}, {}, {}
        self.deleted = set()  # by a rule, so that a repeat doesn't bring it back
        self.runs, self.log = [], []
        self.made = 0  # threads so far, as an ID is never used again
        self.off = set(off)  # plugins the operator turned off, for every account
        self.hours = 0  # the clock

    def register(self, module):
        name = module["manifest"]["name"]
        if (
            name in ("my", "trigger", "joinThread")
            or name.startswith("my-")
            or name in self.modules
        ):
            raise ValueError(f"{name}: the name is taken")
        for arg in module["manifest"]["args"].values() if module["plugin"] else ():
            if set(arg.get("reads", ())) - set(PARTS.get(arg["kind"], ())):
                raise ValueError(f"{name}: it reads what can't be read")
        self.modules[name] = module

    def add_contact(self, contact):
        for label in contact["labels"]:
            if label not in self.labels:
                raise ValueError(f"{label} can't go on a person: it isn't a label of your own")
        if len(contact["labels"]) > 9:
            raise ValueError("a person has at most 9 labels")
        self.contacts.append(contact)

    @property
    def now(self):
        return moment(self.hours)

    # --- a message arrives ---

    def receive(self, mail):
        """A repeated delivery runs nothing. `commit` looks again, as two can come at once."""
        return None if self.is_here(mail["id"]) else self.commit(self.prepare(mail))

    def is_here(self, message_id):
        """However it got here, and even if a rule has deleted it. So a copy of what you sent, to
        yourself or by a stranger, runs nothing either."""
        return message_id in self.messages or message_id in self.deleted

    def prepare(self, mail):
        """Run the rules. Nothing is stored, so two messages can be prepared side by side."""
        message = {k: v for k, v in mail.items() if k != "verified"}
        message["claimedDomain"] = mail["claimedFrom"].rpartition("@")[2]
        if mail["verified"]:
            message |= {"from": mail["claimedFrom"], "domain": message["claimedDomain"]}
        return self.run_new(message | {"when": ARRIVES})

    def run_new(self, message, looked=()):
        """`to` is everybody it goes to, each once: To, Cc and Bcc."""
        to = [
            address.casefold() for name in ("to", "cc", "bcc") for address in message.get(name, ())
        ]
        to = list(dict.fromkeys(to))
        message = {"arrived": self.now[:10]} | message | {"to": to, "toCount": len(to)}
        draft = {"message": message, "results": {}, "failed": set(), "reruns": 0}
        draft["before"] = set(looked)
        self.run(draft)
        return draft

    def run(self, draft):
        draft["asked"], draft["broken"], draft["looked"] = [], [], draft["before"]
        about = draft["message"].get("about")
        own = {"thread": about} if about else {"message": draft["message"]["id"]}
        draft["trigger"] = {k: {"id": v} for k, v in own.items()} | {"now": self.now}

        def on_error(rule, error):
            draft["broken"].append(rule)
            self.log.append(f"rule {rule['id']}: {type(error).__name__}: {error}")

        draft["actions"] = list(draft["message"].get("chosen", ()))  # when you pressed Send
        when = draft["message"]["when"]
        rules = iter(self.rules_on(when))
        for some in (rules, [rule for rule in self.after if rule["when"] == when]):
            so_far = list(draft["actions"])
            try:
                draft["actions"] += run_rules(
                    some,
                    lambda name, args, actions, so_far=so_far: self.call(
                        draft, name, args, so_far + actions
                    ),
                    on_error,
                    draft["trigger"],
                    lambda verb, actions, so_far=so_far: self.gives(draft, verb, so_far + actions),
                )
            except Exception as error:
                # Nothing that these asked for counts.
                draft["failed"].add("the handler")
                self.log.append(f"the handler: {type(error).__name__}: {error}")
            # Nothing that breaks may stop your mail, or lose it. So these don't count if their rule
            # broke, or used a module that failed, as `missing` is true of what that didn't say.
            broken = {
                rule["id"]
                for rule in self.rules_on(when)
                if rule in draft["broken"] or uses(rule, draft["failed"])
            }
            draft["actions"] = [
                a for a in draft["actions"] if a["do"] not in GUARDED or a["rule"] not in broken
            ]
        draft["skipped"] = list(rules)  # what a `stop` left

    def rules_on(self, when):
        """The list for one trigger, without those that are off."""
        return [rule for rule in self.rules if rule.get("when") == when and is_on(rule)]

    def gives(self, draft, verb, actions):
        """What an action gives the steps below it: `joinThread.thread`, which is the thread that
        the message is now in, even if a rule above put it there."""
        if verb != "joinThread":
            return {}
        question = {"find": "soFar", "by": "message", "is": draft["message"]["id"]}
        answer = self.answer(draft["message"], question, actions)
        draft["asked"].append((question, actions, answer))
        return {k: v for k, v in answer.items() if k == "thread"}

    def commit(self, draft):
        """Store the message. If any answer has changed since, run all the rules again first. If a
        thread has moved, the rules for that are run too, and all is saved together."""
        message = draft["message"]
        if self.is_here(message["id"]):
            return None
        about, sense = message.get("about"), "the handler" not in draft["failed"]
        if about and self.threads.get(about, {}).get("time") != message["time"]:
            return None  # it has moved since
        try:
            while any(self.answer(message, q, so_far) != a for q, so_far, a in draft["asked"]):
                draft["reruns"] += 1
                self.run(draft)
            plan = self.decide_all(draft)
        except Exception as error:
            # An action that makes no sense, so none count. `decide` still gives it both.
            self.log.append(f"the actions: {type(error).__name__}: {error}")
            plan, sense = self.decide(message, []), False

        def save():
            if about:
                self.time_came(about, plan, not sense or draft["broken"] or draft["failed"])
            else:
                self.store(message, plan)

        # What is refused goes by where the thread ends up, so that is worked out before saving.
        also = self.try_move(plan, save, draft["looked"]) if sense and plan["moved"] else None
        if also:
            refuse(plan, also["place"])
        save()
        if also:
            self.change(plan["thread"], also)
            plan["used"] += also["used"]
            plan["deleted"] = plan["deleted"] or also["deleted"]
            plan["notify"] = not also["deleted"] and (plan["notify"] or also["notify"])
        return plan | {"reruns": draft["reruns"]}

    def decide_all(self, draft):
        """What a list came to. For a thread, nothing is deleted if anything broke, as that may have
        been a rule that keeps it."""
        actions = draft["actions"]
        if "about" in draft["message"] and (draft["broken"] or draft["failed"]):
            actions = [a for a in actions if a["do"] != "deleteForGood"]
        return self.decide(draft["message"], actions, draft)

    def try_move(self, plan, save, looked):
        """What `thread.moved` comes to, on a copy with this plan saved. None if there is no
        thread left."""
        names = ("threads", "messages", "tags", "deleted", "made")
        real, thread = {name: getattr(self, name) for name in names}, plan["thread"]
        vars(self).update(deepcopy(real))
        try:
            save()
            there = plan["thread"] in self.threads
            return self.has_moved(plan["thread"], looked) if there else None
        finally:
            vars(self).update(real)
            plan["thread"] = thread

    def has_moved(self, thread_id, looked=()):
        """Run `thread.moved` once, in the same commit as the move. A move that these rules make
        doesn't run it again. If they break, the move stands."""
        draft = self.run_new(self.about(thread_id, MOVED), looked)
        try:
            plan = self.decide_all(draft)
        except Exception as error:
            self.log.append(f"the actions: {type(error).__name__}: {error}")
            plan = self.decide(draft["message"], [])
        return plan

    # --- modules, and their questions ---

    def call(self, draft, name, args, actions):
        """A module's values: kept ones, if every answer they came from is still the same."""
        message, so_far, manifest = draft["message"], list(actions), self.modules[name]["manifest"]
        wants = manifest["args"]
        if not self.right_kinds(args, {k: arg["kind"] for k, arg in wants.items()}):
            draft["failed"].add(name)
            self.log.append(f"{name}: an argument is of the wrong kind")
            return {}
        if any(arg.get("needed") and k not in args for k, arg in wants.items()):
            return {}  # its value is missing. That isn't a failure
        args = {k: v["value"] for k, v in args.items()}

        def ask(question):
            self.look(draft, question, so_far)
            answer = self.answer(message, question, so_far)
            asked.append((question, so_far, answer))
            return answer

        key = json.dumps([name, manifest["version"], args], sort_keys=True)
        values, before = draft["results"].get(key, ({}, None))
        asked = []
        try:
            if before is None or any(ask(question) != answer for question, answer in before):
                asked, values = [], {}
                if self.modules[name]["plugin"] and name in self.off:
                    raise Refused("it is turned off")
                self.runs.append((message["id"], name))
                values = exchange(self.modules[name], args, ask)
                draft["results"][key] = (values, [(q, a) for q, _, a in asked])
        except Exception as error:
            draft["failed"].add(name)
            self.log.append(f"{name}: {type(error).__name__}: {error}")
            values = {}
            if not isinstance(error, TooMany):  # as it can look once the message is in the thread
                draft["results"][key] = ({}, [])  # no answers to compare, so it stays failed
        draft["asked"] += asked
        return values

    def look(self, draft, question, actions):
        """The commit checks each thread that was looked at, so there can't be many."""
        thread_id = question["is"]
        about_one = question["by"] == "thread" or question["find"] == "tags"
        if not about_one or thread_id not in self.threads:
            return
        looked = draft["looked"] | {thread_id}
        if len(looked) > LOOKS:
            own = self.decide(draft["message"], actions)["joined"].get("thread", {}).get("id")
            if len(looked - {own}) > LOOKS:
                raise TooMany(
                    f"it would look at more than {LOOKS} threads besides the message's own"
                )
        draft["looked"] = looked

    def right_kinds(self, args, kinds):
        """Whether each argument holds what it should. An ID doesn't say what it is the ID of. If a
        module gave it, the module's manifest does. If the user picked it, the argument does."""

        def right(found, kind):
            value, source = found["value"], found["source"]
            if kind == "key":
                return source is None and is_your_key(value)  # never text from a message
            if kind == "addresses" and isinstance(value, list):
                return all(isinstance(address, str) for address in value)
            if kind == "time" and source:
                return self.kind_of(source) in ("time", "date")  # a date is when that day starts
            if kind not in IDS:
                return not isinstance(value, dict | list)
            return is_id(value) and (source is None or self.kind_of(source) == kind)

        return all(right(found, kinds.get(name)) for name, found in args.items())

    def kind_of(self, source):
        module, _, key = source.partition(".")
        if module in ("trigger", "joinThread"):
            return "time" if key == "now" else key  # the others are named for their kind
        return self.modules[module]["manifest"]["values"].get(key)

    def answer(self, message, question, actions):
        find, by, value = question["find"], question["by"], question["is"]
        if find == "parts":
            everything = self.thread_now(message, value, actions) if by == "thread" else message
            if by == "message" and value != message["id"]:
                raise Refused("that isn't the message that these rules are for")
            return {k: v for k, v in everything.items() if k in question["reads"]}
        if find == "contact":
            return self.contact(value)
        if find == "tags":
            tags = self.threads.get(value, {"tags": ()})["tags"]
            # A thread taken out of spam may still list a tag that has since moved on.
            return sorted(v for key, v in tags if key == by and self.tags[key, v] == value)
        if find == "youWrote":
            thread = self.threads.get(value, {"messages": []})
            wrote = (self.messages[m] for m in thread["messages"])
            return any(m["by"] == "you" and not m["private"] for m in wrote)
        wanted = message.get("wantedThread")  # what you write asks for a thread
        wanted = wanted if wanted and wanted["id"] in self.threads else None
        if find == "soFar":
            held = {"held": True} if holds(self.usable(message, actions)[1]) else {}
            asks = {"wantedThread": wanted} if wanted else {}
            return self.decide(message, actions)["joined"] | asks | held
        if by == "message.id":
            known = self.messages.get(value, {"private": True})
            # Nothing finds suspect mail, wherever it went, or what is in spam. An answer that names
            # those goes by an older one it names. And yours has the thread it asks for.
            unfit = known["private"] or known["message"]["suspect"] or message["when"] != ARRIVES
            found = None if unfit else self.live(known["thread"])
        else:
            found = self.live(self.tags.get((by, value)))
        # Always a thread: one that isn't there yet has a name of its own.
        return {"thread": {"id": found or f"new:{by}={value}"}, "isNew": found is None}

    def thread_now(self, message, thread_id, actions):
        """A thread, as the rules above have left it if it is the one that the message is in."""
        plan = self.decide(message, actions)
        if plan["joined"] != {"thread": {"id": thread_id}}:
            if thread_id not in self.threads:
                new = thread_id == "new" or thread_id.startswith("new:")
                return {"id": thread_id, "isNew": True, "labels": []} if new else {}
            plan = self.decide(self.about(thread_id, TIME), [])
        return {"id": thread_id, "isNew": plan["isNew"]} | plan["decided"]

    def live(self, thread_id):
        """A thread in spam can't be joined, so a tag that leads there leads nowhere."""
        thread = self.threads.get(thread_id)
        return thread_id if thread and thread["place"] != "spam" else None

    def contact(self, addresses):
        """Who one address belongs to, or everybody that a list of them does."""
        each = [addresses] if isinstance(addresses, str) else addresses
        found = {c["id"]: c for address in each for c in self.people_at(address.casefold())}
        labels = sorted({n for c in found.values() for n in c["labels"]} & self.labels)
        only = {"id": next(iter(found))} if len(found) == 1 else {}
        return only | {"count": len(found), "labels": [{"id": n} for n in labels]}

    def people_at(self, address):
        """The most exact match wins: the address, then its domain, then each domain above."""
        for wanted in (address, *(f"@{d}" for d in domains(address))):
            if found := [c for c in self.contacts if wanted in c["addresses"]]:
                return found
        return []

    # --- what the actions come to. This only reads ---

    def usable(self, message, actions):
        """The join that counts, and the actions that can be done. Each needs all its arguments, and
        acts on the message that the rules are for, or the thread that this is in."""
        about, whole = message.get("about"), []
        for action in actions:
            args = action["args"]
            missing = any(v["value"] is None for v in args.values())
            if not missing and self.right_kinds(args, {n: HOLDS.get(n, n) for n in args}):
                whole.append(action)
        mine = None if about else {"id": message["id"]}

        def on_it(action):
            return mine and value(action, "message") == mine

        joined = self.join(message, [a for a in whole if a["do"] == "joinThread" and on_it(a)])
        thread = value(joined, "thread") if joined else about and {"id": about}

        def aimed(action):
            verb, args = action["do"], action["args"]
            if verb == "joinThread" or "message" in args:
                return on_it(action)
            allowed = verb not in ON_MESSAGE and (about or verb != "deleteForGood")
            return bool(thread and allowed) and value(action, "thread") == thread

        # `none` keeps the text back whatever thread it names, or if there was none yet.
        return joined, [a for a in actions if says_no_summary(a) or (a in whole and aimed(a))]

    def decide(self, message, actions, draft=None):
        joined, actions = self.usable(message, actions)

        def every(verb):
            return [a for a in actions if a["do"] == verb]

        if gone := every("deleteForGood")[:1]:
            # Core's own rules are only for a message that stays.
            own = {rule["id"] for rule in self.after}
            actions = [a for a in actions if a["rule"] not in own]
            joined = joined if joined in actions else None

        target = picked(joined, "thread") if joined else message.get("about")
        # A rule knew that it belongs there. A reply header, or starting a new thread, isn't that.
        # Nor is anything that you wrote, so that takes no tag from another thread.
        yours = message["when"] != ARRIVES
        by_reply = joined and joined["args"]["thread"]["source"] == BY_REPLY
        rule_knew = bool(joined) and target != "new" and not (by_reply or yours)
        thread = self.threads.get(target)
        plan = {
            "thread": target if thread else None,
            "isNew": thread is None,
            "ruleKnew": rule_knew,
            "used": [joined] if joined else [],
        }

        finishes = {}  # for each rule, the first to finish what it added
        for action in every("finishMessages"):
            finishes.setdefault(picked(action, "rule"), action["rule"])
        held = {m: self.messages[m] for m in thread["messages"]} if thread else {}
        still_open = [m for m in held if is_open(held[m])]
        # What the user reopened is only for them to finish.
        for_rules = [m for m in still_open if not held[m].get("reopened")]
        finish = [m for m in for_rules if held[m]["by"] in finishes][:MOST]
        plan["finish"] = {m: finishes[held[m]["by"]] for m in finish}
        still_open = [held[m] for m in still_open if m not in plan["finish"]]
        plan["add"] = {}  # one from a rule at most, which with the message makes its ID
        for action in every("addMessage"):
            rule, kind = action["rule"], picked(action, "type")
            if not can_add(kind) or rule in plan["add"] or len(plan["add"]) == MOST:
                continue
            until_done = TYPES[kind]["untilDone"]
            # It waits for its last one to be done. One that is never done is added once, ever.
            before = still_open if until_done else held.values()
            if any(m["by"] == rule and m["private"] for m in before):
                continue
            new = {"type": kind, "text": value(action, "text"), "private": True, "by": rule}
            plan["add"][rule] = new | ({"done": None} if until_done else {})
            plan["used"].append(action)
        still_open += filter(is_open, plan["add"].values())

        plan["place"], mover = self.place(thread, every("moveThread"))
        # What the modules `message` and `thread` say: only what is really decided, not what
        # core falls back on.
        plan["joined"] = {"thread": {"id": target}} if target else {}
        plan["moved"] = thread is None or plan["place"] != thread["place"]
        plan["time"], timer = self.timer(every("setTimer"))
        plan["decided"] = {"place": {"id": plan["place"]}} if thread or mover else {}
        # A move cancels the timer there was, unless one is set here.
        old = thread["time"] if thread and not plan["moved"] else None
        if time := plan["time"] or old:
            plan["decided"]["timer"] = moment(time["due"])
            plan["decided"] |= {"next": {"id": time["next"]}} if time["next"] else {}
        unread = any(not m.get("read", True) for m in held.values())
        plan["decided"] |= {"hasUnread": unread, "hasOpen": bool(still_open)}
        plan["isFallback"] = target is None or (thread is None and mover is None)
        chosen = {}  # for each label, the first rule to put it on or take it off
        for action in actions:
            if (
                action["do"] in ("labelThread", "unlabelThread")
                and picked(action, "label") in self.labels
            ):
                chosen.setdefault(picked(action, "label"), action)
        labels = {k: a["rule"] for k, a in chosen.items() if a["do"] == "labelThread"}
        plan["labels"], plan["unlabel"] = labels, set(chosen) - set(labels)
        on = self.labels_of(thread or {"labels": {}}, plan)
        plan["decided"]["labels"] = [{"id": label} for label in sorted(on)]
        plan["used"] += list(chosen.values())
        plan["used"] += [a for a in every("finishMessages") if plan["finish"]] + (
            [mover] if mover else []
        )
        plan["tags"] = [
            (key, str(value(action, "value")))
            for action in every("tagThread")
            if (key := tag_key(action["args"]))
            and (yours or "from" in message)
            and not message["suspect"]
        ]
        sets = [(k, v["value"]) for a in every("setMessage") for k, v in a["args"].items()]
        plan["fields"] = {
            name: field["combine"]([v for k, v in sets if k == name and v in field["allowed"]])
            for name, field in FIELDS.items()
        }
        asked = [
            (summary, a)
            for a in every("summariseThread")
            if (summary := summary_of({k: v["value"] for k, v in a["args"].items()}))
        ]
        # `none` wins wherever its rule is, and otherwise the first does.
        plan["summary"], by = min(asked, key=lambda s: s[0] != NONE, default=(NONE, None))
        plan["notify"] = next((value(a, "phone") for a in every("notify")), False)
        plan["used"] += [a for a in (by, *every("notify")[:1], timer) if a]

        plan["used"] = sorted(plan["used"] + gone, key=actions.index)

        if plan["fields"]["read"]:
            plan["notify"] = False
        nothing_to_read = plan["summary"] == STANDARD and not message.get("canSummarise", True)
        if nothing_to_read or (draft and self.might_be_private(draft)):
            plan["summary"] = NONE
        refuse(plan, plan["place"])
        plan["deleted"] = bool(gone)
        if gone:
            plan |= {"isFallback": False, "notify": False, "summary": NONE}
            plan["used"] = plan["used"] if thread else gone
        return plan

    def join(self, message, actions):
        """The first `joinThread` that can be done. None leaves the message in a new thread."""
        yours = message["when"] != ARRIVES
        for action in actions:
            target = picked(action, "thread")
            if yours and target in self.threads:
                return action  # in spam too, as only somebody else's message can't join there
            if message["suspect"] and target in self.threads:
                continue  # whatever became of the "Suspect mail" rule
            if target and (target == "new" or target.startswith("new:") or self.live(target)):
                return action
        return None

    def place(self, thread, actions):
        """Where the thread goes, and the action that chose: the first that can be done. It takes
        the whole thread, from any place, so a careful rule looks at the thread first."""
        for action in actions:
            if (to := picked(action, "place")) in PLACES:
                return to, action
        return thread["place"] if thread else "inbox", None

    def timer(self, actions):
        """The first timer that can be set, and the action that set it."""
        for action in actions:
            due, to = hours_at(value(action, "at")), picked(action, "next")
            if due is not None and due <= self.hours + FURTHEST * DAY and to in (None, *PLACES):
                return {"due": due, "next": to, "by": action["rule"]}, action
        return None, None

    def might_be_private(self, draft):
        """A rule could have said `summariser=none`, but it broke, used a module that failed, or was
        below a `stop`."""
        silent = draft["broken"] + draft["skipped"]
        return any(
            says_none(rule)
            for rule in self.rules_on(draft["message"]["when"])
            if rule in silent or uses(rule, draft["failed"])
        ) or draft["message"].get("sayNone", False)

    # --- writing ---

    def new_thread(self, place, thread_id=None):
        self.made += 1
        thread_id = thread_id or f"th_{self.made}"
        self.threads[thread_id] = {"messages": [], "labels": {}, "tags": set()}
        self.put(self.threads[thread_id], place)
        return thread_id

    def store(self, message, plan):
        if plan["deleted"]:
            self.deleted.add(message["id"])
            if not plan["thread"]:
                return  # it would have started one
        thread_id = plan["thread"] = plan["thread"] or self.new_thread(plan["place"])
        thread = self.threads[thread_id]
        yours = message["when"] == SAVED
        if not plan["deleted"]:
            thread["messages"].append(message["id"])
            kind = TYPES[message["type"]["id"]] if yours else {"private": False, "untilDone": False}
            self.messages[message["id"]] = {
                "by": "you" if yours else "them",
                "private": kind["private"],
                "thread": thread_id,
                **plan["fields"],
                "summary": plan["summary"],
                "message": message,
                "rules": list(dict.fromkeys(a["rule"] for a in plan["used"])),
                **({"read": True, "text": message["text"]} if yours else {}),
                **({"done": None} if kind["untilDone"] else {}),
            }
        for tag in plan["tags"]:
            self.tag(tag, thread_id, may_move=plan["ruleKnew"])
        for finished, rule in plan["finish"].items():
            self.messages[finished]["done"] = {"by": rule, "at": self.hours}
        for rule, added in plan["add"].items():
            # Not text, so no email can arrive with the same ID.
            self.messages[message["id"], rule] = added | {"thread": thread_id}
            thread["messages"].append((message["id"], rule))
        thread["labels"] = self.labels_of(thread, plan)
        self.move(thread, plan)

    def labels_of(self, thread, plan):
        """A label says who put it on. A rule never takes off yours, or makes it its own."""
        off = plan["unlabel"]
        return plan["labels"] | {
            k: by for k, by in thread["labels"].items() if k not in off or by == "you"
        }

    def put(self, thread, place):
        """The only way that a thread changes place. THIS CANCELS ITS TIMER, whoever moves it. Who
        moves it can set another at once: `move` for a rule, and `you_move` for you."""
        thread |= {"place": place, "since": self.hours, "time": None}

    def move(self, thread, plan):
        if plan["moved"]:
            self.put(thread, plan["place"])
        thread["time"] = plan["time"] or thread["time"]

    def change(self, thread_id, plan):
        """What the rules for a thread did to it."""
        thread = self.threads[thread_id]
        if plan["deleted"]:
            self.deleted |= set(thread["messages"])
            return self.you_delete(thread_id)
        thread["labels"] = self.labels_of(thread, plan)
        self.move(thread, plan)

    def time_came(self, thread_id, plan, again):
        """It is over, even if no rule moved the thread. But if something broke, it stays, to be
        tried `again`, unless the thread has moved."""
        self.change(thread_id, plan)
        if plan["deleted"] or plan["moved"] or plan["time"]:
            return
        if again:
            plan["notify"] = False  # it would be sent each time
        else:
            self.threads[thread_id]["time"] = None

    def tag(self, tag, thread_id, may_move):
        """A tag leads to one thread. It moves only if a rule knew where the message belongs."""
        old = self.live(self.tags.get(tag))
        if old and old != thread_id and not may_move:
            return
        if old:
            self.threads[old]["tags"].discard(tag)
        self.tags[tag] = thread_id
        self.threads[thread_id]["tags"].add(tag)

    # --- what the user does, and time passing ---

    def you_draft(self, thread_id, draft_id, **fields):
        """Write a draft, or edit it, which clears the mark that says to send it anyway. It asks for
        the thread you wrote it in, or for none."""
        plain = {"subject": "", "text": "", "quoted": "", "hasFile": False, "sendAnyway": False}
        plain |= {"id": draft_id, "suspect": False, "automatic": False}
        wants = {"wantedThread": {"id": thread_id}} if thread_id else {}
        self.drafts[draft_id] = plain | fields | wants

    def you_send(self, draft_id, anyway=False):
        """Press Send, or "Send anyway" on what was held, and let the time to cancel go by."""
        if (answer := self.press(draft_id, anyway))["sent"]:
            self.go(draft_id)
        return answer

    def press(self, draft_id, anyway=False):
        """Run the rules before sending. If none holds it, what they chose is written on it."""
        draft = self.drafts[draft_id]
        if not TYPES[draft["type"]["id"]]["sends"]:
            raise ValueError(f"{draft_id} isn't a type that sends")
        draft |= {"sendAnyway": draft["sendAnyway"] or anyway, "chosen": []}
        ran = self.run_new(draft | {"when": PRE_SEND})
        held = holds(ran["actions"])
        if sent := not held and any(a["do"] == "sendMessage" for a in ran["actions"]):
            draft |= {"chosen": ran["actions"], "sayNone": self.might_be_private(ran)}
        return {"sent": sent, "held": held}

    def go(self, draft_id):
        """The time to cancel is over. Run the rules for what you save, and commit."""
        self.commit(self.run_new(self.drafts.pop(draft_id) | {"when": SAVED}))

    def you_save(self, thread_id, message_id, **fields):
        """Save what nobody else sees, such as a note."""
        if TYPES[fields["type"]["id"]]["sends"]:
            raise ValueError(f"{message_id} is a type that sends")
        self.you_draft(thread_id, message_id, **fields)
        self.go(message_id)

    def you_move(self, thread_id, place, at=None, next=None):
        """Move it, with a timer if you want one: `at` is a date or a moment, and `next` a place.
        They come together, so that the rules for a move see both. THE MOVE CANCELS ANY TIMER THERE
        WAS, but moving it to where it is already changes nothing. The answer has what undoes it,
        and what the rules for a move did."""
        thread, time = self.threads[thread_id], None
        old = thread["time"] or {}
        before = {"place": thread["place"], "next": old.get("next")}
        before["at"] = moment(old["due"]) if old else None
        if at:
            time = {"due": hours_at(at), "next": next, "by": "you"}
        moved = place != thread["place"]
        self.move(thread, {"moved": moved, "place": place, "time": time})
        did = {"used": [], "notify": False, "deleted": False}
        if moved:
            plan = self.has_moved(thread_id)
            self.change(thread_id, plan)
            did = {name: plan[name] for name in did}
        return did | {"undo": before}

    def you_set_timer(self, thread_id, at=None, next=None):
        """Set it, in place of any there was, or clear it."""
        time = {"due": hours_at(at), "next": next, "by": "you"} if at else None
        self.threads[thread_id]["time"] = time

    def you_delete(self, thread_id):
        """For good, with its messages. A draft that was written in it stays."""
        for message_id in self.threads.pop(thread_id)["messages"]:
            del self.messages[message_id]

    def you_label(self, thread_id, label):
        self.threads[thread_id]["labels"][label] = "you"

    def you_finish(self, message_id):
        if is_open(self.messages[message_id]):
            self.messages[message_id]["done"] = {"by": "you", "at": self.hours}

    def you_reopen(self, message_id):
        message = self.messages[message_id]
        if message.get("done"):
            message |= {"done": None, "reopened": True}

    def hours_pass(self, hours):
        """Run the rules once for each thread whose time has come, the first to be due first."""
        self.hours += hours
        times = [(k, t["time"]["due"]) for k, t in self.threads.items() if t["time"]]
        due = sorted((t for t in times if t[1] <= self.hours), key=lambda t: t[1])
        return [self.commit(self.prepare_time(thread_id)) for thread_id, _ in due]

    def prepare_time(self, thread_id):
        return self.run_new(self.about(thread_id, TIME))

    def about(self, thread_id, when):
        """What stands for the message when the rules are for a thread."""
        what = {"id": (when, thread_id), "when": when, "about": thread_id, "suspect": False}
        return what | {"time": self.threads[thread_id]["time"]}


def refuse(plan, place):
    """Take out of a plan what a thread in this place can't have."""
    if place in HIDDEN:
        plan |= {"add": {}, "labels": {}, "notify": False}
    if place == "spam":
        plan["tags"] = []


def value(action, name):
    return action["args"].get(name, {"value": None})["value"]


def picked(action, kind):
    return (value(action, kind) or {}).get("id")


def holds(actions):
    """Every hold. `allowSendAnyway` is only passed on, for the client to offer that or not."""
    asked = [a for a in actions if a["do"] == "holdMessage"]
    found = [(a["rule"], value(a, "text"), value(a, "allowSendAnyway")) for a in asked]
    return [
        {"rule": rule, "text": text, "allowSendAnyway": offer is not False}
        for rule, text, offer in found
        if isinstance(text, str)
    ]


def is_on(rule):
    return rule.get("enabled", True) is not False


def tag_key(args):
    """A tag's key comes from the reference, by the module's real name. The only other keys are
    the user's own, `my.` something."""
    if "key" in args:
        return args["key"]["value"]
    return args["value"]["source"] if "value" in args else None


def is_your_key(key):
    return isinstance(key, str) and key.startswith("my.")


def is_open(message):
    """Whether it has something left to do. Only a type with `untilDone` has `done`, which is None,
    or who finished it and when."""
    return "done" in message and message["done"] is None


def summary_of(args):
    """What a `summariseThread` asks for: its summariser, and the text if that is `text`. None if
    it makes no sense. Saving a rule, carrying it out and `might_be_private` all read it here."""
    how = args.get("summariser")
    if how == {"id": "text"}:
        return {"summariser": "text", "text": args["text"]} if "text" in args else None
    return next((s for s in (STANDARD, NONE) if how == {"id": s["summariser"]}), None)


def uses(rule, failed):
    return any(isinstance(step, dict) and step.get("run") in failed for step in rule["steps"])


def says_none(rule):
    """Whether a rule could keep the text back. One with a step that can't be read might."""
    return any(
        not isinstance(step, dict)
        or (step.get("do") == "summariseThread" and summary_of(step.get("args", {})) == NONE)
        for step in rule["steps"]
    )


def says_no_summary(action):
    args = action["args"] if action["do"] == "summariseThread" else {}
    return summary_of({k: v["value"] for k, v in args.items()}) == NONE


def moment(hours):
    return (START + timedelta(hours=hours)).isoformat(timespec="minutes")


def hours_at(at):
    """When a moment is, on the core's clock. A date is when that day starts."""
    try:
        when = datetime.fromisoformat(at)
    except (TypeError, ValueError):
        return None
    when = when if "T" in at else when.replace(hour=START.hour)
    return ceil((when - START) / timedelta(hours=1))
