"""The owner's comparison: which five threads, and the blind choice."""

from collections import Counter

import pytest

from summaryspike import mark, sample, work
from summaryspike.config import CONTESTANTS, MODELS
from summaryspike.safety import SafeError
from summaryspike.sample import Info
from summaryspike.store import MemoryStore
from summaryspike.threads import Message, Thread
from summaryspike.work import Ctx, order

PROMPT = work.current_prompt()
TEXT = "The committee will meet on Thursday to choose the paint for the shed. " * 3


class Mail:
    """Threads by reference; remembers which were read."""

    def __init__(self, infos, empty=()):
        self.infos, self.empty, self.loaded = infos, set(empty), []

    def index(self):
        return self.infos

    def load(self, ref):
        self.loaded.append(ref)
        body = " Hi. \n" if ref in self.empty else TEXT
        return Thread([Message("a@x.com", [], 1, "s", body)] * self.infos[ref].size)


def mailbox(personal=9, transactional=99, bulk=99, notices=30, talks=3, domain="{}.com"):
    out = {}
    for kind, n in (("personal", personal), ("transactional", transactional), ("bulk", bulk)):
        out |= {f"{kind}{i}": Info(1, kind, domain.format(f"{kind}{i}")) for i in range(n)}
    out |= {f"notice{i}": Info(4, "personal", "robot.com") for i in range(notices)}
    out |= {f"talk{i}": Info(3, "personal", f"talk{i}.com", 2) for i in range(talks)}
    return out


def test_one_of_each_and_as_little_read_as_possible():
    mail = Mail(mailbox())
    found, threads = sample.choose(mail, seed=1)
    assert Counter(r["part"] for r in found["threads"]) == sample.LOOK
    assert found["short"] == {} and len(mail.loaded) == 5 == len(threads)
    assert sum(ref.startswith("talk") for ref in mail.loaded) == 1  # not a robot's notices
    assert set(threads) == {r["id"] for r in found["threads"]} == {t.id for t in threads.values()}
    assert not any(word in str(found) for word in (".com", "talk", "committee"))


def test_a_seed_always_gives_the_same_five_and_another_gives_others():
    picks = []
    for seed in (1, 1, 2):
        mail = Mail(mailbox())
        ids = set(sample.choose(mail, seed)[1])
        picks.append((mail.loaded, ids))
    assert picks[0] == picks[1] and set(picks[0][0]) != set(picks[2][0])
    assert not picks[0][1] & picks[2][1]  # so answers on one can't pass for the other's


def test_no_domain_twice_even_for_a_shared_provider():
    infos = mailbox(talks=1, domain="{}@gmail.com") | {"last": Info(1, "bulk", "only.com")}
    mail = Mail(infos)
    found, _ = sample.choose(mail, seed=1)
    domains = [infos[ref].domain.rpartition("@")[2] for ref in mail.loaded]
    assert len(domains) == len(set(domains)) == len(found["threads"]) < 5
    assert found["short"]["threads in all"] == 5 - len(domains)


def test_a_short_group_is_filled_from_another_and_said():
    found, threads = sample.choose(Mail(mailbox(personal=0, talks=0, notices=0)), seed=1)
    assert len(threads) == 5
    assert found["short"] == {"personal": 1, "conversation": 1}


def test_a_thread_of_notices_is_better_than_none_but_is_said():
    mail = Mail(mailbox(talks=0))
    found, _ = sample.choose(mail, seed=1)
    assert any(ref.startswith("notice") for ref in mail.loaded)
    assert found["short"] == {"conversation between people": 1}


def test_near_empty_mail_is_skipped():
    infos = mailbox(personal=2, talks=1)
    empty = {"personal0", "talk0"}
    mail = Mail(infos, empty)
    found, threads = sample.choose(mail, seed=1)
    assert len(threads) == 5 and "personal1" in mail.loaded
    assert all("committee" in t.messages[0].body for t in threads.values())
    assert found["short"] == {"conversation between people": 1}


def test_only_so_many_are_read_when_all_are_empty():
    infos = mailbox()
    mail = Mail(infos, infos)
    with pytest.raises(SafeError, match="no thread"):
        sample.choose(mail, seed=1)
    assert len(mail.loaded) <= sample.TRIES * 9


# --- the owner's command ---


IDS = ["s1-1", "s1-2"]


@pytest.fixture
def ctx():
    store = MemoryStore()
    store.put_json("frozen.json", vars(PROMPT))
    store.put_json("sample.json", {"seed": 1, "short": {}, "threads": [{"id": i} for i in IDS]})
    for tid in IDS:
        body = "\x1b[2J" + "\n".join(f"line {n} of {tid}" for n in range(2000))
        thread = Thread([Message("ann@x.com", [], 10**9, "Paint", body)], tid)
        store.put_json(f"threads/{tid}.json", thread.to_json())
        for m in CONTESTANTS:
            found = {"text": f"\x1b[2JSummary {len(m)}.", "prompt": PROMPT.sha}
            store.put_json(f"look/{tid}/{m}.json", found)
    return Ctx(store, MemoryStore(), None)


def script(*said):
    left = list(said)

    def ask(question):
        if not left:
            raise EOFError
        return left.pop(0)

    return ask


def letters(tid, *models):
    return "".join("ABCDE"[order(tid, CONTESTANTS, "look").index(m)] for m in models)


def answers(ctx):
    return {i: ctx.store.get_json(f"answers/{i}.json") for i in IDS}


def test_the_look(ctx, capsys):
    one = letters(IDS[0], "qwen", "nova-lite").lower(), letters(IDS[0], "nova-micro")
    mark.look(ctx, script(*one, letters(IDS[1], "qwen"), ""))
    saved = answers(ctx)[IDS[0]]
    assert (saved["best"], saved["bad"]) == (["nova-lite", "qwen"], ["nova-micro"])
    out = capsys.readouterr().out
    assert "\x1b" not in out  # an email can't control the terminal
    shown, _, end = out.partition("Times best")
    assert not any(m.name in shown or m.key in shown for m in MODELS.values())  # blind
    assert shown.count("Summary A:") == 2 and shown.count("===") > 2
    assert all(f in shown for f in ("ann@x.com", "Subject: Paint", "Date: Sunday 09 September"))
    rows = {ln[:24].strip(): ln[24:].split() for ln in end.splitlines()}
    assert rows["Qwen3 Next 80B"] == ["2", "0"] and rows["Nova Micro"] == ["0", "1"]


def test_every_answer_is_saved_at_once_and_it_goes_on_from_there(ctx, capsys):
    with pytest.raises(EOFError):
        mark.look(ctx, script("A"))
    assert "bad" not in answers(ctx)[IDS[0]] and answers(ctx)[IDS[1]] is None
    with pytest.raises(EOFError):
        mark.look(ctx, script("B"))  # the second question: which are wrong
    first = answers(ctx)[IDS[0]]
    assert len(first["best"]) == len(first["bad"]) == 1 and first["best"] != first["bad"]
    capsys.readouterr()
    mark.look(ctx, script("", ""))
    assert "Thread 1 of 2" not in capsys.readouterr().out and answers(ctx)[IDS[0]] == first
    mark.look(ctx, script())  # nothing left to ask, but the totals again
    assert "Times best" in capsys.readouterr().out


def test_a_slip_can_be_put_right(ctx, capsys):
    tid = IDS[0]
    best = letters(tid, "qwen")
    mark.look(ctx, script("F", "A!", "A", "again", best, best, "", "", ""))
    assert answers(ctx)[tid]["best"] == ["qwen"] and answers(ctx)[tid]["bad"] == []
    assert capsys.readouterr().out.count("both") == 1


def test_a_long_thread_is_shortened_unless_asked_for(ctx, capsys):
    mark.look(ctx, script("", "", "", ""))
    assert "line 1999 of s1-1" not in capsys.readouterr().out
    ctx.store.delete("answers/s1-1.json")
    mark.look(ctx, script("more", "", ""))
    assert "line 1999 of s1-1" in capsys.readouterr().out


def test_nothing_is_shown_until_every_summary_is_there(ctx, capsys):
    ctx.store.delete("look/s1-2/qwen.json")
    with pytest.raises(SafeError, match="make look-run"):
        mark.look(ctx, script())
    assert capsys.readouterr().out == ""


def test_answers_on_another_prompts_summaries_are_asked_again(ctx, capsys):
    ctx.store.put_json("answers/s1-1.json", {"prompt": "old", "best": ["qwen"], "bad": []})
    work.look_tally(ctx)
    assert "0 of 2 threads" in capsys.readouterr().out
    mark.look(ctx, script("", "", "", ""))
    assert answers(ctx)["s1-1"]["best"] == []
