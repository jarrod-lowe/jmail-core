import io
import json

import pytest

from searchspike.checkpoint import MemoryStore
from searchspike.llm import BudgetExceeded, Llm, parse_json_reply


class FakeBedrock:
    def __init__(self, replies, usage=(1000, 100)):
        self.replies = list(replies)
        self.usage = usage
        self.bodies = []
        self.model_ids = []

    def invoke_model(self, modelId, body, **kw):
        self.model_ids.append(modelId)
        self.bodies.append(json.loads(body))
        text = self.replies.pop(0)
        out = {
            "content": [{"type": "text", "text": text}],
            "usage": {"input_tokens": self.usage[0], "output_tokens": self.usage[1]},
        }
        return {"body": io.BytesIO(json.dumps(out).encode())}


def make(client, cap=3.0, store=None):
    return Llm(
        client,
        model_id="arn:profile/au.x",
        store=store or MemoryStore(),
        ledger="state/llm-stage1.json",
        price_in=0.11,
        price_out=0.55,
        cap_usd=cap,
        effort="low",
    )


def test_request_shape_and_cost():
    c = FakeBedrock(["hello"])
    llm = make(c)
    assert llm.complete("prompt", cache_key="q1") == "hello"
    body = c.bodies[0]
    assert body["anthropic_version"] == "bedrock-2023-05-31"
    assert body["messages"][0]["content"] == "prompt"
    assert body["output_config"] == {"effort": "low"}
    assert "temperature" not in body
    assert c.model_ids == ["arn:profile/au.x"]
    assert llm.spent_usd == pytest.approx(1000 * 0.11e-6 + 100 * 0.55e-6)


def test_saved_result_not_paid_twice():
    store = MemoryStore()
    c = FakeBedrock(["first"])
    make(c, store=store).complete("p", cache_key="q1")
    c2 = FakeBedrock([])
    llm2 = make(c2, store=store)
    assert llm2.complete("p", cache_key="q1") == "first"
    assert c2.bodies == []
    assert llm2.spent_usd > 0  # ledger persisted


def test_cap_stops_before_calling():
    c = FakeBedrock(["a", "b"], usage=(10_000_000, 0))
    llm = make(c, cap=1.5)
    llm.complete("p", cache_key="1")
    with pytest.raises(BudgetExceeded):
        llm.complete("p", cache_key="2")
    assert len(c.bodies) == 1


def test_parse_json_reply():
    assert parse_json_reply('Sure:\n```json\n{"query": "x"}\n```') == {"query": "x"}
    assert parse_json_reply('{"a": [1, 2]} trailing') == {"a": [1, 2]}
    with pytest.raises(ValueError):
        parse_json_reply("no json here")


def test_reply_cut_off_at_max_tokens_is_counted():
    class Cut(FakeBedrock):
        def invoke_model(self, modelId, body, **kw):
            resp = super().invoke_model(modelId, body, **kw)
            out = json.loads(resp["body"].read())
            out["stop_reason"] = "max_tokens"
            return {"body": io.BytesIO(json.dumps(out).encode())}

    llm = make(Cut(['{"a": 1', '{"b": 2}']))
    llm.complete("p1", cache_key="a")
    assert llm.ledger["truncated"] == 1


def test_bedrock_validation_error_is_permanent():
    from botocore.exceptions import ClientError

    from searchspike.aws import PermanentAwsError

    class Bad(FakeBedrock):
        def invoke_model(self, modelId, body, **kw):
            raise ClientError(
                {
                    "Error": {"Code": "ValidationException", "Message": "bad effort"},
                    "ResponseMetadata": {"HTTPStatusCode": 400},
                },
                "InvokeModel",
            )

    with pytest.raises(PermanentAwsError, match="bad effort"):
        make(Bad([])).complete("p", cache_key="a")
