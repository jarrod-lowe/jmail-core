"""evaluate.m3_cases as it was before corpustext (commit 76f371d), kept only
to check that the near-linear version builds exactly the same cases. It is
quadratic: run it on small corpora only."""

import random
import re
from collections import Counter, defaultdict
from typing import Any

from searchspike.metadata import indexed_text, indexed_view
from searchspike.sampling import near_duplicate_clusters


def _words(text: str) -> list[str]:
    return re.findall(r"[a-zà-ÿ]{3,}", (text or "").lower())


def doc_freq(recs: list[dict[str, Any]]) -> Counter[str]:
    df: Counter[str] = Counter()
    for r in recs:
        df.update(set(_words(r.get("subject", "") + " " + r.get("body", ""))))
    return df


def m3_cases(
    ctx, recs, want: dict[str, int], exclude: set[str], seed_offset: int
) -> dict[str, list[dict[str, Any]]]:
    """Known-item cases for the classes in `want`, avoiding targets in `exclude`.

    `exclude` limits only which messages become targets: excluded messages are
    still in the index, so document frequencies, near-duplicate clusters and
    the messages holding a phrase or address are counted over all of them.
    """
    rng = random.Random(ctx.cfg.seed + seed_offset)
    # Words, phrases and addresses come from the indexed text only: one past
    # the 32 KiB body cut would be an unanswerable query, a false red.
    jmap = [indexed_view(r) for r in recs if r.get("set") == "jmap" and r.get("body")]
    needles = [indexed_view(r) for r in recs if r.get("set") == "needles"]
    df = doc_freq(jmap + needles)
    clusters = near_duplicate_clusters(jmap) if jmap else {}
    targets = [r for r in jmap if r["key"] not in exclude]
    cases: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for r in rng.sample(targets, k=len(targets)) if "rare_word" in want else []:
        if len(cases["rare_word"]) >= want["rare_word"]:
            break
        words = [
            w for w in set(_words(r["subject"] + " " + r["body"])) if df[w] == 1 and len(w) > 4
        ]
        if words:
            word = sorted(words)[0]
            # A near duplicate counts only if it holds the word too (plan, M4:
            # every cluster hit satisfies what is identifying in the query).
            cluster = clusters.get(r["key"], {r["key"]})
            hits = {r["key"]} | {
                x["key"]
                for x in jmap
                if x["key"] in cluster and word in _words(x["subject"] + " " + x["body"])
            }
            cases["rare_word"].append({"target": r["key"], "query": word, "hits": sorted(hits)})
    for r in rng.sample(targets, k=len(targets)) if "phrase" in want else []:
        if len(cases["phrase"]) >= want["phrase"]:
            break
        toks = _words(r["body"])
        for i in range(len(toks) - 1):
            a, b = toks[i], toks[i + 1]
            if df[a] >= 20 and df[b] >= 20:
                phrase = f"{a} {b}"
                holders = [x["key"] for x in jmap if phrase in " ".join(_words(x["body"]))]
                if 1 <= len(holders) <= 3:
                    cases["phrase"].append(
                        {"target": r["key"], "query": f'"{phrase}"', "hits": holders}
                    )
                    break
    by_class = defaultdict(list)
    for n in needles:
        if n["key"] not in exclude:
            by_class[n.get("needle_class")].append(n)
    # Email addresses: half from real mail bodies, the rest from the needles.
    real_emails: list[dict[str, Any]] = []
    for r in targets if "email" in want else []:
        if len(real_emails) >= want["email"] // 2:
            break
        for addr in re.findall(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+", r["body"]):
            holders = [x["key"] for x in jmap if addr in x["body"]]
            if len(holders) <= 3:
                real_emails.append({"target": r["key"], "query": addr.lower(), "hits": holders})
                break
    quota = {c: want.get(c, 0) for c in ("codes", "email", "stemming", "non_english")}
    if "email" in want:
        quota["email"] = want["email"] - len(real_emails)
    for cls in ("codes", "email", "stemming", "non_english"):
        if cls not in want:
            continue
        for n in rng.sample(by_class[cls], k=min(quota[cls], len(by_class[cls]))):
            if cls == "stemming":
                q = n["needle_query"].split()[0]
                hits = [n["key"]]
            elif cls == "non_english":
                # Every needle whose indexed text holds the shared query word
                # answers it equally: ground truth by content, not by class.
                q = n["needle_query"]
                hits = [x["key"] for x in needles if q.lower() in indexed_text(x).lower()]
            else:
                q, hits = n["needle_query"], [n["key"]]
            cases[cls].append({"target": n["key"], "query": q, "hits": hits, "lang": n.get("lang")})
    if real_emails:
        cases["email"] += real_emails
    return dict(cases)
