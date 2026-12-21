import pytest

from searchspike.config import STAGE_CAPS, Config, ConfigError


def env(**kw):
    base = {
        "SPIKE_BUCKET": "b",
        "SPIKE_VECTOR_BUCKET": "vb",
        "JMAP_BLOB_BUCKET": "blobs",
        "JMAP_ACCOUNT_ID": "auto",
        "LLM_MODEL_ID": "au.anthropic.claude-haiku-5-5",
    }
    base.update(kw)
    return base


def test_defaults():
    c = Config.from_env(env())
    assert c.region == "ap-southeast-2"
    assert c.index == "spike-main"
    assert c.embed_model_id == "amazon.titan-embed-text-v2:0"
    assert c.embed_tpm == 280_000
    assert c.vectors == "real"


@pytest.mark.parametrize(
    "missing",
    ["SPIKE_BUCKET", "SPIKE_VECTOR_BUCKET", "JMAP_BLOB_BUCKET", "JMAP_ACCOUNT_ID", "LLM_MODEL_ID"],
)
def test_missing_is_an_error(missing):
    e = env()
    del e[missing]
    with pytest.raises(ConfigError, match=missing):
        Config.from_env(e)


def test_llm_must_be_au_profile():
    with pytest.raises(ConfigError, match=r"au\."):
        Config.from_env(env(LLM_MODEL_ID="global.anthropic.claude-haiku-5-5"))
    arn = "arn:aws:bedrock:ap-southeast-2:000000000000:inference-profile/au.anthropic.x"
    assert Config.from_env(env(LLM_MODEL_ID=arn)).llm_model_id == arn


def test_bad_vectors_value():
    with pytest.raises(ConfigError):
        Config.from_env(env(VECTORS="fake"))


def test_caps():
    assert STAGE_CAPS == {
        "stage1": 8.0,
        "stage2a": 10.0,
        "stage2b": 15.0,
        "confirm-a": 10.0,
        "confirm-b": 15.0,
    }


def test_stage_config_points_confirmations_at_fresh_indexes():
    from searchspike.cli import stage_config

    cfg = Config.from_env(env())
    assert stage_config(cfg, "stage2a").index == "spike-main"
    assert stage_config(cfg, "confirm-a").index == "spike-confirm-a"
    assert stage_config(cfg, "confirm-b").index == "spike-confirm-b"
    with pytest.raises(ConfigError):
        stage_config(Config.from_env(env(VECTORS="synthetic")), "confirm-a")


def test_llm_effort_unset_defaults_to_low():
    assert Config.from_env(env()).llm_effort == "low"
    assert Config.from_env(env(LLM_EFFORT="medium")).llm_effort == "medium"


def test_llm_effort_set_but_empty_omits_the_parameter():
    # The runbook's recovery if Bedrock rejects output_config.effort.
    assert Config.from_env(env(LLM_EFFORT="")).llm_effort == ""


@pytest.mark.parametrize(
    "var",
    [
        "AWS_REGION",
        "SPIKE_INDEX",
        "JMAP_TABLE",
        "EMBED_MODEL_ID",
        "EMBED_TPM",
        "LLM_PRICE_IN",
        "LLM_PRICE_OUT",
        "SPIKE_SEED",
        "VECTORS",
        "COLD_PROBES",
        "COLD_SLEEP_S",
    ],
)
def test_other_overrides_set_but_empty_are_errors_not_defaults(var):
    # An explicitly empty override is a mistake: never fall back quietly.
    with pytest.raises(ConfigError, match=var):
        Config.from_env(env(**{var: ""}))


def test_unparseable_number_is_a_config_error():
    with pytest.raises(ConfigError, match="EMBED_TPM"):
        Config.from_env(env(EMBED_TPM="lots"))


@pytest.mark.parametrize("value,sent", [(None, {"effort": "low"}), ("", None)])
def test_llm_request_body_follows_llm_effort(value, sent):
    from searchspike import evaluate
    from searchspike.checkpoint import MemoryStore
    from searchspike.pipeline import Ctx
    from tests.test_llm import FakeBedrock

    e = env() if value is None else env(LLM_EFFORT=value)
    ctx = Ctx(cfg=Config.from_env(e), store=MemoryStore())
    fake = FakeBedrock(["ok"])
    ctx._clients["bedrock-runtime"] = fake
    evaluate.llm_for(ctx, "stage1").complete("p", cache_key="k")
    assert fake.bodies[0].get("output_config") == sent
