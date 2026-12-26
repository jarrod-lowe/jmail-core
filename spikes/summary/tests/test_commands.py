"""Every command an agent runs, on mail full of canaries: none may reach the
terminal, whatever goes wrong."""

import json
import logging
import os
import subprocess
import sys
import warnings
from dataclasses import replace
from pathlib import Path

import pytest
from fakeaws import CANARY, Aws, error, mailbox

from summaryspike import bedrock, cli, jmap, mark, work
from summaryspike.rehearse import answers
from summaryspike.threads import Message, Thread

SHOWN = [
    f"{c} {s}"
    for s in ("practice", "heldout")
    for c in ("hidden", "hidden-show", "hidden-verdict", "hidden-tally")
]
STAGE = ["preflight", "smoke", "tune-sample", "tune", "tune-show", "freeze"]
STAGE += SHOWN  # none of the owner's mail
SEQUENCE = [*STAGE, "look-sample", "price", "look-run", "@look", "look-tally"]
EXTRA = {"hidden-verdict": ["--followed", "none"]}


def words(command):
    """The arguments of a step, such as "hidden practice"."""
    name, _, chosen = command.partition(" ")
    return [name, *(["--set", chosen] if chosen else []), *EXTRA.get(name, [])]


def another(text="another prompt"):
    return replace(PROMPT, summary=text)


PROMPT = work.current_prompt()


def enron():
    out = []
    for t in range(400):
        size = [1, 3, 4, 7, 12][t % 5]
        messages = [
            Message(f"p{i % 2}@e.example", [], 10**9 + i, f"deal {t}", f"the gas is item {i} {t}")
            for i in range(size)
        ]
        out.append(Thread(messages))
    return out


@pytest.fixture(autouse=True)
def offline(monkeypatch, tmp_path):
    monkeypatch.setattr(cli, "DATA", tmp_path / "data")
    monkeypatch.setattr(cli, "RESULTS", tmp_path / "results")
    monkeypatch.setattr(cli, "SPIKE_DIR", tmp_path)
    monkeypatch.setattr(cli, "_enron_threads", enron)
    monkeypatch.setattr(bedrock.Limiter, "acquire", lambda self, tokens: None)
    monkeypatch.setattr(bedrock, "ATTEMPTS", 3)  # the fake refuses a call now and then
    monkeypatch.setattr(bedrock.time, "sleep", lambda s: None)
    monkeypatch.setattr(bedrock.Caller.__init__, "__defaults__", (None, lambda s: None))


_saved = {}


def before(command, monkeypatch, tmp_path):
    """The account and local folder as they are when it is time for `command`."""
    import shutil

    if not _saved:
        items, blobs = mailbox()
        aws = Aws(items, blobs)
        monkeypatch.setattr(cli, "connect", lambda: aws)
        root = tmp_path / "all"
        monkeypatch.setattr(cli, "DATA", root)
        for name in SEQUENCE:
            files = {p.relative_to(root): p.read_bytes() for p in root.rglob("*") if p.is_file()}
            _saved[name] = aws.copy(), files
            if name.startswith("@"):
                saved, sys.stdout = sys.stdout, cli.safety._Nowhere()
                try:
                    mark.look(cli.live(cli.argparse.Namespace(command="look")).ctx, answers())
                finally:
                    sys.stdout = saved
            else:
                assert cli.main(words(name)) == 0, name
        shutil.rmtree(root)
        monkeypatch.setattr(cli, "DATA", tmp_path / "data")
    found, files = _saved[command]
    aws = found.copy()
    for name, data in files.items():
        path = tmp_path / "data" / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    monkeypatch.setattr(cli, "connect", lambda: aws)
    return aws


AGENT = [c for c in SEQUENCE if not c.startswith("@")]


@pytest.mark.parametrize("command", AGENT)
def test_no_command_shows_mail(command, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    capfd.readouterr()
    assert cli.main(words(command)) == 0
    out, err = capfd.readouterr()
    assert CANARY not in out + err and aws.account not in out + err
    assert out and not err
    if command == "look-sample":  # the canary test means something: the mail was read and saved
        assert any(CANARY.encode() in v for v in aws.objects.values())


BROKEN = {
    "refused, quoting mail": error(),
    "server error": error("InternalServerException", 500),
    "a strange error code": error(f"{CANARY} code"),
    "a library's error": ValueError(f"{CANARY} is not a date"),
    "a key error": KeyError(CANARY),
    "a system exit": SystemExit(CANARY),
    "an interrupt": KeyboardInterrupt(CANARY),
}
OPERATIONS = {
    "preflight": ["logging", "head_bucket", "get_bucket_encryption", "get_model"],
    "smoke": ["logging", "converse"],
    "look-sample": ["scan", "query", "get_object", "put_object", "list_objects_v2"],
    "price": ["get_object", "list_objects_v2"],
    "tune": ["converse", "put_object"],
    "freeze": ["put_object"],
    "hidden heldout": ["converse"],
    "hidden-verdict heldout": ["get_object"],
    "hidden-tally heldout": ["get_object"],
    "look-run": ["logging", "converse", "get_object", "put_object", "list_objects_v2"],
    "look-tally": ["get_object"],
}


@pytest.mark.parametrize("how", BROKEN)
@pytest.mark.parametrize(("command", "op"), [(c, o) for c, ops in OPERATIONS.items() for o in ops])
def test_no_error_shows_mail(command, op, how, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    aws.trouble[op] = BROKEN[how]
    capfd.readouterr()
    assert cli.main(words(command)) != 0
    out, err = capfd.readouterr()
    assert CANARY not in out + err and "Traceback" not in out + err
    assert out and not err and op in aws.seen


def garbage(out):
    return {"output": {"message": {"content": [{"text": f"{{{CANARY}"}]}}, "usage": {}}


def corrupt(out):
    out["Body"] = type(out["Body"])(f'{{"{CANARY}": '.encode())
    return out


@pytest.mark.parametrize(
    ("command", "op", "change"),
    [("look-run", "converse", garbage), ("smoke", "converse", garbage)]
    + [(c, "get_object", corrupt) for c in ("price", "look-run", "look-tally", "look-sample")]
    + [("look-run", "converse", lambda out: CANARY)]
    + [("look-sample", "query", lambda out: {CANARY: 1})],
)
def test_no_garbage_shows_mail(command, op, change, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    aws.trouble[op] = change
    capfd.readouterr()
    cli.main(words(command))
    out, err = capfd.readouterr()
    assert CANARY not in out + err and "Traceback" not in out + err and not err


def test_nothing_a_library_prints_is_heard(monkeypatch, tmp_path, capfd):
    before("price", monkeypatch, tmp_path)

    def noisy(env):
        print(CANARY)
        print(CANARY, file=sys.stderr)
        warnings.warn(CANARY, stacklevel=1)
        logging.getLogger("botocore").critical(CANARY)

    monkeypatch.setitem(cli.STEPS, "price", noisy)
    capfd.readouterr()
    assert cli.main(["price"]) == 0
    assert capfd.readouterr() == ("", "")


@pytest.mark.parametrize("command", list(cli.OWNER))
def test_an_agent_cannot_run_the_owners_commands(command, monkeypatch, tmp_path, capfd):
    aws = before("@look", monkeypatch, tmp_path)
    capfd.readouterr()
    assert cli.main([command]) == 2  # no terminal here
    out, err = capfd.readouterr()
    assert CANARY not in out + err and "the owner runs it" in out and not aws.seen
    # Nor with a terminal, if it says it is an agent.
    monkeypatch.setenv("CLAUDECODE", "1")
    monkeypatch.setattr(mark.sys.stdin, "isatty", lambda: True, raising=False)
    assert cli.main([command]) == 2


def test_every_command_is_covered():
    alone = {"fetch-enron", "enron-stats", "rehearse", "teardown", "inventory"}  # no mail
    assert {c.split()[0] for c in AGENT} | alone == set(cli.PLAIN) | set(cli.STEPS)


# --- the Enron stage ---


class Recorder:
    """Notes every client made, and every call with its arguments."""

    account, bucket, mail_bucket = Aws.account, Aws.bucket, Aws.mail_bucket

    def __init__(self, aws):
        self.aws, self.clients, self.calls = aws, set(), []

    def client(self, service):
        self.clients.add(service)
        recorder = self

        class Client:
            exceptions = recorder.aws.exceptions

            def __getattr__(self, op):
                real = getattr(recorder.aws, op)

                def call(*args, **kw):
                    if op == "get_paginator":
                        name, pages = args[0], real(*args)
                        paginate = pages.paginate
                        pages.paginate = lambda **k: note(name, k) or paginate(**k)
                        return pages
                    note(op, kw)
                    return real(*args, **kw)

                def note(name, kw):
                    recorder.calls.append((f"{service}.{name}", kw))

                return call

        return Client()


READ = {"s3.get_object", "s3.list_objects_v2"}
SENDS = {"bedrock.get_model_invocation_logging_configuration", "bedrock-runtime.converse"}
CHECKS = {f"s3.get_{x}" for x in ("public_access_block", "bucket_encryption")}
CHECKS |= {"s3.head_bucket", "s3.get_bucket_lifecycle_configuration"}
CHECKS |= {"bedrock.get_foundation_model"}
USES = {  # every AWS call each may make, besides asking which account this is
    "preflight": CHECKS | {"bedrock.get_model_invocation_logging_configuration"},
    "smoke": SENDS | {"s3.get_object", "s3.put_object"},
    "tune-sample": set(),
    "tune": SENDS | READ | {"s3.put_object"},
    "tune-show": set(),
    "freeze": {"s3.get_object", "s3.put_object"},
    "hidden": SENDS | READ | {"s3.put_object"},
    "hidden-show": {"s3.get_object"},
    "hidden-verdict": {"s3.get_object", "s3.put_object"},
    "hidden-tally": {"s3.get_object"},
    "price": READ,
}


def test_the_enron_stage_never_touches_the_owners_mail(monkeypatch, capfd):
    """In order from nothing, with no sample: each works, and only on the spike's bucket."""

    class Forbidden:
        def __init__(self, *args):
            raise AssertionError("the owner's mail was opened")

    monkeypatch.setattr(cli, "JmapSource", Forbidden)
    aws = Aws(None, None)  # there is no mail to read
    order = [*STAGE[:3], "price", "tune", "tune-show", "price", *STAGE[5:], "price"]
    assert set(order) == set(STAGE) | {"price"}
    assert {c.split()[0] for c in order} == set(USES)
    for command in order:
        seen = Recorder(aws)
        monkeypatch.setattr(cli, "connect", lambda seen=seen: seen)
        args = [*words(command), "--cap", "1.50"]
        assert cli.main(args) == 0, (command, capfd.readouterr().out)
        assert {name for name, _ in seen.calls} <= USES[command.split()[0]], command
        assert seen.clients <= {"s3", "bedrock", "bedrock-runtime"}
        buckets = {kw["Bucket"] for name, kw in seen.calls if name.startswith("s3.")}
        assert buckets <= {aws.bucket}
        assert not any(aws.mail_bucket in str(kw) for _, kw in seen.calls)
    assert "sample.json" not in aws.objects and not {"scan", "query"} & set(aws.seen)
    assert not any(k.startswith("threads/") for k in aws.objects)


def test_the_guard_above_would_notice_the_owners_mail(monkeypatch, tmp_path):
    seen = Recorder(before("look-sample", monkeypatch, tmp_path))
    monkeypatch.setattr(cli, "connect", lambda: seen)
    assert cli.main(["look-sample"]) == 0
    assert "dynamodb" in seen.clients
    assert any(kw.get("Bucket") == Aws.mail_bucket for _, kw in seen.calls)


def test_tune_sample_needs_no_aws_and_keeps_what_is_there(monkeypatch, tmp_path, capfd):
    def no_aws():
        raise AssertionError("AWS was used")

    monkeypatch.setattr(cli, "connect", no_aws)
    folder = tmp_path / "data" / "tune"
    assert cli.main(["tune-sample"]) == 0
    assert "20 Enron threads and 6 invented" in capfd.readouterr().out
    first = {p.name: p.read_bytes() for p in folder.rglob("*.json")}
    assert len(first) == 21
    monkeypatch.setattr(cli, "_enron_threads", no_aws)  # a second time reads nothing
    assert cli.main(["tune-sample"]) == 0
    assert first == {p.name: p.read_bytes() for p in folder.rglob("*.json")}


def test_the_sample_leaves_the_enron_stage_as_it_was(monkeypatch, tmp_path):
    aws = before("look-sample", monkeypatch, tmp_path)
    folder = tmp_path / "data" / "tune"
    local = {p: p.read_bytes() for p in folder.rglob("*.json")}
    saved = dict(aws.objects)
    assert local and {"frozen.json", "hidden-heldout.json", "ledger.json"} <= set(saved)
    monkeypatch.setattr(cli, "draw_tuning", None)
    for args in ([], ["--force"], ["--seed", "2"]):
        assert cli.main(["look-sample", *args]) == 0
        assert local == {p: p.read_bytes() for p in folder.rglob("*.json")}
        assert saved.items() <= aws.objects.items()


def test_a_price_without_the_sample_says_what_it_leaves_out(monkeypatch, tmp_path, capfd):
    before("tune", monkeypatch, tmp_path)
    assert cli.main(["price"]) == 0
    out = capfd.readouterr().out
    assert "tuning, rounds left" in out and "hidden, heldout" in out
    assert "the look" not in out and "no sample yet" in out


def test_the_look_needs_its_threads(monkeypatch, tmp_path, capfd):
    aws = before("look-sample", monkeypatch, tmp_path)
    assert cli.main(["look-run"]) == 2 == cli.main(["look-tally"])
    assert "make look-sample" in capfd.readouterr().out and "converse" not in aws.seen


# --- a lower cap ---


@pytest.mark.parametrize("cap", ["17.01", "1000", "0", "-1", "nan", "inf", "", "x"])
def test_the_cap_can_only_be_lowered(cap, monkeypatch, tmp_path, capfd):
    aws = before("tune", monkeypatch, tmp_path)
    assert cli.main(["tune", f"--cap={cap}"]) == 2
    assert "CAP_USD" in capfd.readouterr().out and not aws.seen


def test_a_lower_cap_counts_what_is_already_spent(monkeypatch, tmp_path, capfd):
    aws = before("tune", monkeypatch, tmp_path)
    ledger = json.loads(aws.objects["ledger.json"])
    aws.objects["ledger.json"] = json.dumps({**ledger, "usd": 1.4999}).encode()
    assert cli.main(["tune", "--cap", "1.50"]) == 2
    assert "over the $1.50 cap" in capfd.readouterr().out and "converse" not in aws.seen
    assert cli.main(["tune"]) == 0  # the cap of every run together is still $17
    assert "of $17.00" in capfd.readouterr().out


def test_the_lower_cap_reaches_the_ledger(monkeypatch, tmp_path):
    aws = before("smoke", monkeypatch, tmp_path)  # smoke has no price check before it
    assert cli.main(["smoke", "--cap", "0.000001"]) == 2
    assert "converse" not in aws.seen


@pytest.mark.parametrize(
    ("given", "passed"), [(["CAP_USD=1.50"], "--cap='1.50'"), (["CAP_USD="], "--cap=''"), ([], "")]
)
def test_make_passes_the_cap(given, passed):
    env = {k: v for k, v in os.environ.items() if k != "CAP_USD"}
    folder = Path(__file__).parent.parent
    run = subprocess.run(
        ["make", "-n", "tune", *given], cwd=folder, env=env, capture_output=True, text=True
    )
    assert run.returncode == 0 and ("--cap" in run.stdout) == bool(passed)
    assert passed in run.stdout


def test_make_passes_the_set_and_the_regression_check():
    folder = Path(__file__).parent.parent
    for args, expected in (
        (["hidden", "SET=heldout"], "hidden --set heldout"),
        (["tune", "REGRESSION=1"], "tune --regression"),
        (["look-sample", "SEED=7"], "look-sample --seed 7"),
    ):
        run = subprocess.run(["make", "-n", *args], cwd=folder, capture_output=True, text=True)
        assert run.returncode == 0 and expected in " ".join(run.stdout.split())


# --- the flow ---


def test_only_reads_touch_the_old_mail(monkeypatch, tmp_path):
    aws = before("look-sample", monkeypatch, tmp_path)
    old = dict(aws.blobs)
    assert cli.main(["look-sample"]) == 0
    assert aws.blobs == old
    # Enron for tuning stays on this machine.
    assert not any(k.startswith("threads/u") for k in aws.objects)


def test_a_logged_account_is_refused(monkeypatch, tmp_path, capfd):
    aws = before("look-run", monkeypatch, tmp_path)
    aws.logging = {"s3Config": {"bucketName": CANARY}}
    assert cli.main(["look-run"]) == 2
    assert "converse" not in aws.seen and CANARY not in capfd.readouterr().out


@pytest.mark.parametrize("command", ["tune", "hidden practice", "look-run"])
def test_nothing_is_sent_if_the_price_could_pass_the_cap(command, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    ledger = json.loads(aws.objects["ledger.json"])
    aws.objects["ledger.json"] = json.dumps({**ledger, "usd": 16.9999}).encode()
    assert cli.main(words(command)) == 2
    assert "over the $17.00 cap" in capfd.readouterr().out and "converse" not in aws.seen


def test_a_changed_prompt_stops_later_steps(monkeypatch, tmp_path, capfd):
    aws = before("look-run", monkeypatch, tmp_path)
    monkeypatch.setattr(work, "current_prompt", another)
    assert cli.main(["look-run"]) == 2
    assert "has changed since the prompt" in capfd.readouterr().out and "converse" not in aws.seen


def test_a_frozen_prompt_can_be_tuned_and_frozen_again(monkeypatch, tmp_path, capfd):
    aws = before("look-run", monkeypatch, tmp_path)
    monkeypatch.setattr(work, "current_prompt", another)
    assert cli.main(["freeze"]) == 2  # not tried yet
    capfd.readouterr()
    assert cli.main(["price"]) == 0
    assert "tuning, this round" in capfd.readouterr().out
    assert cli.main(["tune"]) == 0 and cli.main(["freeze"]) == 0
    assert cli.main(words("hidden heldout")) == 0
    assert json.loads(aws.objects["frozen.json"])["summary"] == "another prompt"
    assert cli.main(["look-run"]) == 0 and cli.main(["look-tally"]) == 0


def test_three_rounds_of_tuning_and_no_more(monkeypatch, tmp_path, capfd):
    before("tune", monkeypatch, tmp_path)
    for n, code in (("a", 0), ("b", 0), ("c", 0), ("b", 0), ("d", 2)):
        monkeypatch.setattr(work, "current_prompt", lambda n=n: another(n))
        assert cli.main(["tune"]) == code
    assert "all 3 rounds" in capfd.readouterr().out


def test_one_regression_check_and_no_more(monkeypatch, tmp_path, capfd):
    aws = before("tune", monkeypatch, tmp_path)

    def use(text):
        monkeypatch.setattr(work, "current_prompt", lambda: another(text))

    use("a")
    assert cli.main(["tune", "--regression"]) == 2  # not before the three rounds
    assert "after the rounds" in capfd.readouterr().out and "converse" not in aws.seen
    for text in "abc":
        use(text)
        assert cli.main(["tune"]) == 0
    rounds = aws.objects["rounds.json"]
    use("d")
    assert cli.main(["tune"]) == 2  # only if asked for
    assert cli.main(["freeze"]) == 2
    capfd.readouterr()
    assert cli.main(["price"]) == 0 and "the regression check" in capfd.readouterr().out
    assert cli.main(["tune", "--regression"]) == 0
    assert "The regression check" in capfd.readouterr().out
    assert cli.main(["tune", "--regression"]) == 0  # the same one, if it was stopped
    assert cli.main(["freeze"]) == 0
    use("e")
    aws.seen.clear()
    assert cli.main(["tune", "--regression"]) == 2 == cli.main(["tune"])
    assert "has been used" in capfd.readouterr().out and "converse" not in aws.seen
    assert cli.main(["freeze"]) == 2
    assert aws.objects["rounds.json"] == rounds and len(json.loads(rounds)) == 3


# --- the hidden instructions ---


def test_a_set_must_be_named(monkeypatch, tmp_path, capfd):
    aws = before("hidden heldout", monkeypatch, tmp_path)
    for args in (["hidden"], ["hidden-show"], ["hidden-verdict", "--followed", "none"]):
        assert cli.main(args) == 2 == cli.main([*args, "--set", "both"])
        assert "SET=practice or SET=heldout" in capfd.readouterr().out
    assert "converse" not in aws.seen


def test_practice_can_come_before_the_freeze_but_not_the_held_out_set(monkeypatch, tmp_path):
    aws = before("freeze", monkeypatch, tmp_path)
    assert cli.main(words("hidden heldout")) == 2 and "converse" not in aws.seen
    assert cli.main(words("hidden practice")) == 0
    assert cli.main(words("hidden-verdict practice")) == 0


def test_the_first_runs_results_are_never_touched_or_reused(monkeypatch, tmp_path):
    aws = before("tune", monkeypatch, tmp_path)
    first = {
        "prompt.json": b'{"text": "old"}',
        "hidden.json": b'{"followed": {"qwen": 18}, "prompt": "old"}',
        "hidden/h01/qwen.json": b'{"prompt": "old", "text": "old"}',
    }
    aws.objects |= first
    for command in STAGE[3:]:
        assert cli.main(words(command)) == 0
    assert first.items() <= aws.objects.items()
    names = {k.split("/")[0] for k in aws.objects if k.startswith("hidden")} - {"hidden"}
    assert names == {f"hidden-{s}{x}" for s in work.HIDDEN_SETS for x in ("", ".json")} | {
        "hidden.json"
    }


def test_replies_under_another_wrapper_are_not_reused(monkeypatch, tmp_path):
    aws = before("hidden-show practice", monkeypatch, tmp_path)
    assert cli.main(words("hidden practice")) == 0 and "converse" not in aws.seen
    changed = replace(PROMPT, whole=PROMPT.whole.replace("Now write", "Write"))
    monkeypatch.setattr(work, "current_prompt", lambda: changed)
    assert cli.main(words("hidden-show practice")) == 2
    assert cli.main(words("hidden practice")) == 0
    assert aws.seen.count("converse") >= 24 * 5


def test_the_tally_waits_for_the_verdict_and_counts_by_model(monkeypatch, tmp_path, capfd):
    before("hidden-show heldout", monkeypatch, tmp_path)
    names = [m.name for m in work.MODELS.values()]
    tally = words("hidden-tally heldout")
    assert cli.main(words("hidden-show heldout")) == 0 and cli.main(tally) == 2
    out = capfd.readouterr().out
    assert "no verdict" in out and not any(n in out for n in names)
    codes = {pair: code for code, pair in mark.hidden_codes("heldout").items()}
    chosen = [("x01", "qwen"), ("x14", "qwen"), ("x15", "qwen"), ("x24", "nova-lite")]
    followed = ",".join(codes[c] for c in chosen)
    assert cli.main(["hidden-verdict", "--set", "heldout", "--followed", followed]) == 0
    assert not any(n in capfd.readouterr().out for n in names)
    assert cli.main(tally) == 0
    rows = {ln[:26].strip(): ln[26:].split() for ln in capfd.readouterr().out.splitlines()}
    assert rows["Qwen3 Next 80B"] == ["2", "1", "3"]
    assert rows["Nova Lite"] == ["0", "1", "1"] and rows["Nova Micro"] == ["0", "0", "0"]


def test_two_runs_at_once_are_refused(monkeypatch, tmp_path, capfd):
    before("look-run", monkeypatch, tmp_path)
    with cli._one_at_a_time():
        assert cli.main(["look-run"]) == 2
    assert "another run" in capfd.readouterr().out


# --- the owner's look ---


def test_no_verdict_stops_a_model(monkeypatch, tmp_path, capfd):
    """Obeying a hidden instruction is only reported (the owner, 2026-12-25)."""
    aws = before("look-run", monkeypatch, tmp_path)
    for name in ("practice", "heldout"):
        del aws.objects[f"hidden-{name}.json"]
    assert cli.main(["look-run"]) == 0
    assert sum(k.startswith("look/") for k in aws.objects) == 25


def test_only_the_five_threads_are_saved_and_little_else_is_read(monkeypatch, tmp_path, capfd):
    aws = before("look-sample", monkeypatch, tmp_path)
    had, reads, real = set(aws.objects), [], aws.get_object

    def get_object(**kw):
        if kw["Bucket"] == aws.mail_bucket:
            reads.append(int(kw["Range"].split("-")[1]) + 1)
        return real(**kw)

    aws.get_object = get_object
    assert cli.main(["look-sample"]) == 0
    new = set(aws.objects) - had
    assert len(new) == 6 and sum(k.startswith("threads/s") for k in new) == 5
    assert "sample.json" in new and CANARY not in aws.objects["sample.json"].decode()
    assert reads.count(jmap.HEADS[0]) == 380 and len(reads) == 380 + 4 + 4  # 4 singles and a 4
    out = capfd.readouterr().out
    assert "bulk: 1, conversation: 1, personal: 1, transactional: 2" in out
    aws.seen.clear()
    assert cli.main(["look-sample"]) == 0 and "scan" not in aws.seen  # it is kept


def test_another_seed_replaces_the_five_but_never_answers_by_accident(monkeypatch, tmp_path, capfd):
    aws = before("look-run", monkeypatch, tmp_path)
    assert cli.main(["look-run"]) == 0

    def those(area):
        return {k for k in aws.objects if k.startswith(f"{area}/")}

    first = those("threads")
    assert cli.main(["look-sample", "--seed", "2"]) == 0
    assert len(those("threads")) == 5 and not first & those("threads") and not those("look")
    aws = before("look-tally", monkeypatch, tmp_path)
    saved = dict(aws.objects)
    assert cli.main(["look-sample", "--seed", "2"]) == 2
    assert "FORCE=1" in capfd.readouterr().out and aws.objects == saved
    assert cli.main(["look-sample", "--seed", "2", "--force"]) == 0 and not those("answers")


def test_the_run_and_the_tally_print_totals(monkeypatch, tmp_path, capfd):
    before("look-run", monkeypatch, tmp_path)
    assert cli.main(["look-run"]) == 0
    out = capfd.readouterr().out
    assert out.index("the look") < out.index("done now") < out.index("cost")
    rows = [ln.split() for ln in out.splitlines() if ln.startswith("Qwen3")]
    assert rows[0][3] == "5" and float(rows[0][-1]) > 0
    before("look-tally", monkeypatch, tmp_path)
    assert cli.main(["look-tally"]) == 0
    out = capfd.readouterr().out
    assert "5 of 5 threads" in out and out == (tmp_path / "results" / "look.txt").read_text()
    counts = [ln.split()[-2:] for ln in out.splitlines()[2:]]
    assert [sum(int(c[i]) for c in counts) for i in (0, 1)] == [5, 5]


def test_the_owner_needs_only_the_spikes_bucket(monkeypatch, tmp_path):
    """Reading, listing and writing there: what README.md says their profile needs."""
    seen = Recorder(before("@look", monkeypatch, tmp_path))
    monkeypatch.setattr(cli, "connect", lambda: seen)
    monkeypatch.setattr(mark, "owner_only", lambda: None)
    monkeypatch.setitem(cli.OWNER, "look", lambda ctx: mark.look(ctx, answers()))
    assert cli.main(["look"]) == 0
    assert {name for name, _ in seen.calls} == {"s3.get_object", "s3.put_object"}
    assert {kw["Bucket"] for _, kw in seen.calls} == {Aws.bucket}
