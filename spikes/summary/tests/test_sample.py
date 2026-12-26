from collections import Counter

from summaryspike import sample
from summaryspike.config import CONTESTANTS, TUNING
from summaryspike.sample import Info
from summaryspike.threads import Message, Thread

KINDS = ("personal", "transactional", "bulk")
CYCLE = [1, 1, 1, 3, 4, 7, 8, 12, 15]


class Source:
    """Threads made on demand. Every tenth is empty."""

    def __init__(self, sizes):
        self.sizes = sizes

    def index(self):
        return {f"ref{i}": Info(n, KINDS[i % 4 % 3], f"d{i}.com") for i, n in enumerate(self.sizes)}

    def load(self, ref):
        i = int(ref[3:])
        return Thread([Message("a@x.com", [], 1, f"s{i}", "" if i % 10 == 0 else "the plan")])


def test_the_tuning_threads():
    assert sum(TUNING.values()) == 20 and len(CONTESTANTS) == 5
    out, threads = sample.draw(Source(CYCLE * 20), TUNING, seed=1)
    assert Counter(r["part"] for r in out["threads"]) == TUNING and out["short"] == {}
    assert {r["kind"] for r in out["threads"]} == {"personal"}  # conversations first
    assert [r["id"] for r in out["threads"]] == list(threads) == [t.id for t in threads.values()]
    assert all(t.messages[0].body for t in threads.values())
    assert not any(word in str(out) for word in ("ref", ".com", "plan"))


def test_the_same_seed_gives_the_same_threads():
    draws = [sample.draw(Source(CYCLE * 20), TUNING, seed)[1] for seed in (1, 1, 2)]
    assert draws[0] == draws[1] != draws[2]


def test_shortfalls_are_said_not_hidden():
    out, _ = sample.draw(Source([1] * 30 + [3] * 4), TUNING, seed=1)
    assert out["short"] == {"2-5": 4, "6-10": 3, "11+": 3}


def test_mail_providers_are_counted_by_sender():
    assert sample.domain_of("ann@gmail.com") == "ann@gmail.com"
    assert sample.domain_of("alerts@mail.example.com") == "mail.example.com"
