"""Every command an agent runs, on mail full of canaries: none may reach the
terminal, whatever goes wrong."""

import json
import logging
import sys
import warnings

import pytest
from fakeaws import CANARY, Aws, error, mailbox

from summaryspike import bedrock, cli, mark, work
from summaryspike.config import CONTESTANTS
from summaryspike.rehearse import answers
from summaryspike.threads import Message, Thread

SEQUENCE = ["preflight", "smoke", "sample", "price", "tune", "tune-show", "freeze", "hidden"]
SEQUENCE += ["hidden-show", "hidden-verdict", "screen-run", "@screen", "run", "judge"]
SEQUENCE += ["@mark", "enron-show", "report"]
EXTRA = {"hidden-verdict": ["--followed", "none"], "sample": ["--force"]}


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
                if name == "@mark":
                    _saved["run-done"] = _saved[name]
                quiet = {"@screen": mark.screen, "@mark": mark.mark}[name]
                saved, sys.stdout = sys.stdout, cli.safety._Nowhere()
                try:
                    quiet(cli.live(cli.argparse.Namespace(command="mark")).ctx, answers())
                finally:
                    sys.stdout = saved
            else:
                assert cli.main([name, *EXTRA.get(name, [])]) == 0, name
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
    assert cli.main([command, *EXTRA.get(command, [])]) == 0
    out, err = capfd.readouterr()
    assert CANARY not in out + err and aws.account not in out + err
    assert out and not err
    if command == "sample":  # the canary test means something: the mail was read and saved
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
    "sample": ["scan", "query", "get_object", "put_object"],
    "price": ["get_object", "list_objects_v2"],
    "tune": ["converse", "put_object"],
    "freeze": ["put_object"],
    "hidden": ["converse"],
    "hidden-verdict": ["get_object"],
    "screen-run": ["converse", "get_object", "put_object"],
    "run": ["converse", "get_object", "put_object", "list_objects_v2"],
    "judge": ["converse", "get_object", "put_object"],
    "enron-show": ["get_object"],
    "report": ["get_object"],
}


@pytest.mark.parametrize("how", BROKEN)
@pytest.mark.parametrize(("command", "op"), [(c, o) for c, ops in OPERATIONS.items() for o in ops])
def test_no_error_shows_mail(command, op, how, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    aws.trouble[op] = BROKEN[how]
    capfd.readouterr()
    assert cli.main([command, *EXTRA.get(command, [])]) != 0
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
    [("judge", "converse", garbage), ("run", "converse", garbage), ("smoke", "converse", garbage)]
    + [(c, "get_object", corrupt) for c in ("price", "run", "judge", "report", "sample")]
    + [("run", "converse", lambda out: CANARY), ("sample", "query", lambda out: {CANARY: 1})],
)
def test_no_garbage_shows_mail(command, op, change, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    aws.trouble[op] = change
    capfd.readouterr()
    cli.main([command, *EXTRA.get(command, [])])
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
    aws = before("run-done", monkeypatch, tmp_path)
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
    assert set(AGENT) | alone == set(cli.PLAIN) | set(cli.STEPS)


# --- the flow ---


def test_only_reads_touch_the_old_mail(monkeypatch, tmp_path):
    aws = before("sample", monkeypatch, tmp_path)
    old = dict(aws.blobs)
    assert cli.main(["sample", "--force"]) == 0
    assert aws.blobs == old
    # Enron for tuning stays on this machine.
    assert not any(k.startswith("threads/u") for k in aws.objects)


def test_a_logged_account_is_refused(monkeypatch, tmp_path, capfd):
    aws = before("run", monkeypatch, tmp_path)
    aws.logging = {"s3Config": {"bucketName": CANARY}}
    assert cli.main(["run"]) == 2
    assert "converse" not in aws.seen and CANARY not in capfd.readouterr().out


@pytest.mark.parametrize("command", ["tune", "hidden", "screen-run", "run", "judge"])
def test_nothing_is_sent_if_the_price_could_pass_the_cap(command, monkeypatch, tmp_path, capfd):
    aws = before(command, monkeypatch, tmp_path)
    ledger = json.loads(aws.objects["ledger.json"])
    aws.objects["ledger.json"] = json.dumps({**ledger, "usd": 16.9999}).encode()
    assert cli.main([command]) == 2
    assert "over the $17.00 cap" in capfd.readouterr().out and "converse" not in aws.seen


def test_a_changed_prompt_stops_later_steps(monkeypatch, tmp_path, capfd):
    aws = before("run", monkeypatch, tmp_path)
    monkeypatch.setattr(work, "current_prompt", lambda: "another prompt")
    assert cli.main(["run"]) == 2
    assert "changed since it was frozen" in capfd.readouterr().out and "converse" not in aws.seen


def test_a_frozen_prompt_can_be_tuned_and_frozen_again(monkeypatch, tmp_path, capfd):
    aws = before("run", monkeypatch, tmp_path)
    monkeypatch.setattr(work, "current_prompt", lambda: "another prompt")
    assert cli.main(["freeze"]) == 2  # not tried yet
    capfd.readouterr()
    assert cli.main(["price"]) == 0
    assert "tuning, this round" in capfd.readouterr().out
    assert cli.main(["tune"]) == 0 and cli.main(["freeze"]) == 0 and cli.main(["hidden"]) == 0
    assert json.loads(aws.objects["prompt.json"])["text"] == "another prompt"
    assert cli.main(["run"]) == 2  # the owner's screen was for the old prompt


def test_the_report_ignores_what_was_made_for_an_older_prompt(monkeypatch, tmp_path, capfd):
    aws = before("report", monkeypatch, tmp_path)
    assert cli.main(["report"]) == 0
    assert "older prompt" not in capfd.readouterr().out
    old = [k for k in aws.objects if k.startswith("marks/")][:7]
    for key in old:
        aws.objects[key] = json.dumps({**json.loads(aws.objects[key]), "prompt": "old"}).encode()
    for key in [k for k in aws.objects if k.startswith(("judge/", "incremental/"))]:
        aws.objects[key] = json.dumps({**json.loads(aws.objects[key]), "prompt": "old"}).encode()
    assert cli.main(["report"]) == 0
    out = capfd.readouterr().out
    assert "7 marks were for an older prompt and are ignored" in out
    assert "No decision" in out and "0 of 0 | 0 of 0" in out


def test_the_report_names_a_length_it_has_no_sample_of(monkeypatch, tmp_path, capfd):
    aws = before("report", monkeypatch, tmp_path)
    sample = json.loads(aws.objects["sample.json"])
    sample["mailbox"]["mix"]["11+|personal"] = 62
    aws.objects["sample.json"] = json.dumps(sample).encode()
    assert cli.main(["report"]) == 0
    out = capfd.readouterr().out
    assert "no sample of 11+ messages (62 threads)" in out and "too low" in out


def test_three_rounds_of_tuning_and_no_more(monkeypatch, tmp_path, capfd):
    before("tune", monkeypatch, tmp_path)
    for n, code in (("a", 0), ("b", 0), ("c", 0), ("b", 0), ("d", 2)):
        monkeypatch.setattr(work, "current_prompt", lambda n=n: f"prompt {n}")
        assert cli.main(["tune"]) == code
    assert "all 3 rounds" in capfd.readouterr().out


def test_a_sample_is_never_replaced_by_accident(monkeypatch, tmp_path, capfd):
    before("run", monkeypatch, tmp_path)
    assert cli.main(["sample"]) == 2
    assert "FORCE=1" in capfd.readouterr().out


def test_two_runs_at_once_are_refused(monkeypatch, tmp_path, capfd):
    before("run", monkeypatch, tmp_path)
    with cli._one_at_a_time():
        assert cli.main(["run"]) == 2
    assert "another run" in capfd.readouterr().out


def test_the_enron_view_never_includes_the_owners_threads(monkeypatch, tmp_path, capfd):
    aws = before("enron-show", monkeypatch, tmp_path)
    rows = json.loads(aws.objects["sample.json"])["threads"]
    mine = next(r["id"] for r in rows if r["source"] == "mail")
    capfd.readouterr()
    assert cli.main(["enron-show", "--id", mine]) == 0
    assert capfd.readouterr().out == ""


def test_the_judge_never_sees_a_models_name(monkeypatch, tmp_path):
    aws = before("judge", monkeypatch, tmp_path)
    asked = []
    real = aws.models.converse
    aws.models.converse = lambda **kw: asked.append(kw) or real(**kw)
    assert cli.main(["judge"]) == 0
    text = json.dumps([[k["system"], k["messages"]] for k in asked]).lower()
    assert len(asked) >= 200
    assert not any(name in text for name in (*CONTESTANTS, "claude", "nemotron", "nova"))
