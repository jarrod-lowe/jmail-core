from collections import Counter

from summaryspike import sample
from summaryspike.config import CONTESTANTS, MARK_SETS, SAMPLE, TUNING
from summaryspike.sample import Info
from summaryspike.threads import Message, Thread

KINDS = ("personal", "transactional", "bulk")
CYCLE = [1, 1, 1, 3, 4, 7, 8, 12, 15]


class Source:
    """Threads made on demand; remembers which were read."""

    def __init__(self, sizes, domain=lambda i: f"d{i}.com", kind=lambda i: KINDS[i % 3]):
        self.sizes, self.domain, self.kind, self.loaded = sizes, domain, kind, []

    def index(self):
        return {f"ref{i}": Info(n, self.kind(i), self.domain(i)) for i, n in enumerate(self.sizes)}

    def load(self, ref):
        self.loaded.append(ref)
        i = int(ref[3:])
        words = "word " * (8_000 if self.sizes[i] == 15 and i % 4 == 0 else 5)
        body = "wir haben nicht und die der" if i % 7 == 0 else f"the plan is {words}"
        body += " Please pay $5." if i % 3 == 0 else ""
        message = Message("a@x.com", [], 1, f"s{i}", body, self.kind(i))
        return Thread([message] * self.sizes[i])


def both(n=100, **kw):
    return {"mail": Source(CYCLE * n, **kw), "enron": Source(CYCLE * n)}


def test_the_table_adds_up():
    assert sum(sum(p.kinds.values()) for p in SAMPLE) == 200
    assert sum(p.mark_whole for p in SAMPLE) == 27
    assert sum(p.mark_whole + p.mark_incremental for p in SAMPLE) == MARK_SETS == 40
    assert sum(p.incremental for p in SAMPLE) == 40 and sum(p.screen for p in SAMPLE) == 5
    assert sum(sum(p.kinds.values()) for p in TUNING) == 20 and len(CONTESTANTS) == 6
    by_source = Counter()
    for p in SAMPLE:
        by_source[p.source, p.length == "1"] += p.mark_whole + p.mark_incremental
    assert by_source == {("mail", True): 22, ("mail", False): 6, ("enron", False): 12}


def test_waterfill():
    assert sample.waterfill(10, {"a": 1, "b": 9, "c": 9}) == {"a": 1, "b": 5, "c": 4}
    assert sample.waterfill(10, {"a": 1, "b": 2}) == {"a": 1, "b": 2}


def test_the_whole_sample():
    out, threads = sample.draw(both(), SAMPLE, seed=1)
    rows = out["threads"]
    assert Counter((r["source"], r["part"]) for r in rows) == {
        ("mail", "1"): 110,
        ("mail", "2+"): 30,
        ("enron", "2-5"): 25,
        ("enron", "6-10"): 15,
        ("enron", "11+"): 20,
    }
    singles = Counter(r["kind"] for r in rows if r["part"] == "1")
    assert singles == {"personal": 37, "transactional": 37, "bulk": 36}
    assert sum(r["very_long"] for r in rows) >= 5
    assert sum(r["lang"] not in ("en", "und") for r in rows) >= 10
    assert sum(r["action"] for r in rows) >= 60
    assert out["short"] == {}
    assert len(out["screen"]) == 5 and not set(out["screen"]) & {r["id"] for r in rows}
    assert set(threads) == {r["id"] for r in rows} | set(out["screen"])
    # Nothing kept with the sample says anything of the mail.
    assert not any(word in str(out) for word in ("ref", ".com", "plan"))
    assert out["mailbox"]["threads"] == 900 and out["mailbox"]["messages"] == 100 * sum(CYCLE)
    assert sum(out["mailbox"]["mix"].values()) == 900


def test_the_same_seed_gives_the_same_sample():
    a = sample.draw(both(60), SAMPLE, seed=1)[0]
    assert a == sample.draw(both(60), SAMPLE, seed=1)[0]
    assert a != sample.draw(both(60), SAMPLE, seed=2)[0]


def test_real_conversations_come_before_notification_threads():
    kind = lambda i: "personal" if i % 90 == 3 else "transactional"  # noqa: E731
    out, _ = sample.draw(both(kind=kind), SAMPLE, seed=1)
    threads = [r for r in out["threads"] if r["part"] == "2+"]
    assert sum(r["kind"] == "personal" for r in threads) >= 9 and len(threads) == 30


def test_one_domain_supplies_at_most_a_tenth_of_the_owners_part():
    seen = []
    sources = both(domain=lambda i: "big.com" if i % 10 else f"d{i}.com")
    chosen = sample.draw(sources, SAMPLE, seed=1, spy=seen.extend)[0]
    big = [r for r in seen if r["source"] == "mail" and r["domain"] == "big.com"]
    assert len(big) == 14
    assert sum(chosen["short"].values()) > 0 and "big.com" not in str(chosen)


def test_mail_providers_are_counted_by_sender():
    assert sample.domain_of("ann@gmail.com") == "ann@gmail.com"
    assert sample.domain_of("alerts@mail.example.com") == "mail.example.com"


def test_shortfalls_are_said_not_hidden():
    sources = {"mail": Source([1] * 400), "enron": Source([3] * 40)}
    out, _ = sample.draw(sources, SAMPLE, seed=1)
    assert out["short"]["mail 2+"] == 30 and out["short"]["enron 11+"] == 20
    assert out["short"]["very long"] == 5


def test_missing_kinds_are_made_up_from_the_others():
    out, _ = sample.draw(both(kind=lambda i: "personal"), SAMPLE, seed=1)
    assert sum(r["part"] == "1" for r in out["threads"]) == 110
    assert "mail 1" not in out["short"]


def test_only_so_many_candidates_are_read():
    sources = {"mail": Source([1] * 5000), "enron": Source([3])}
    sample.draw(sources, SAMPLE, seed=1, scan=100)
    assert len(set(sources["mail"].loaded)) <= 300


def test_incremental_and_marking_sets():
    out, _ = sample.draw(both(), SAMPLE, seed=1)
    by_id = {r["id"]: r for r in out["threads"]}
    inc = out["incremental"]
    assert len(set(inc)) == 40 and sum(by_id[i]["messages"] > 10 for i in inc) >= 20
    assert all(by_id[i]["messages"] >= 3 for i in inc)
    assert sum(by_id[i]["source"] == "enron" for i in inc) >= 30
    marks = out["marking"]
    assert Counter(x["mode"] for x in marks) == {"whole": 27, "incremental": 13}
    assert len({x["id"] for x in marks}) == 40
    assert Counter(by_id[x["id"]]["source"] for x in marks) == {"mail": 28, "enron": 12}
    kinds = Counter(by_id[x["id"]]["kind"] for x in marks if by_id[x["id"]]["part"] == "1")
    assert sorted(kinds.values()) == [7, 7, 8]
    assert not any(by_id[x["id"]]["very_long"] for x in marks)
    assert all(x["id"] in inc for x in marks if x["mode"] == "incremental")


def test_a_short_part_is_made_up_from_others_when_marking():
    sources = {"mail": Source([1] * 400), "enron": Source([3] * 50 + [7] * 30 + [12] * 30)}
    out, _ = sample.draw(sources, SAMPLE, seed=1)
    assert len(out["marking"]) == 40 and len(out["incremental"]) == 40
