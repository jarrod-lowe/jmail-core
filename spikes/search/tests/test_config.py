import dataclasses

import pytest

from searchspike.config import (
    DEFAULT_LLM,
    LLM_PRESETS,
    STAGE_CAPS,
    Config,
    ConfigError,
    llm_preset,
)


def env(**kw):
    base = {
        "SPIKE_BUCKET": "b",
        "SPIKE_VECTOR_BUCKET": "vb",
        "JMAP_BLOB_BUCKET": "blobs",
        "JMAP_ACCOUNT_ID": "auto",
    }
    base.update(kw)
    return base


def test_defaults():
    c = Config.from_env(env())
    assert c.region == "ap-southeast-2"
    assert c.index == "spike-chunks"
    assert c.embed_model_id == "amazon.titan-embed-text-v2:0"
    assert c.embed_tpm == 280_000
    assert c.vectors == "real"


@pytest.mark.parametrize(
    "missing",
    ["SPIKE_BUCKET", "SPIKE_VECTOR_BUCKET", "JMAP_BLOB_BUCKET", "JMAP_ACCOUNT_ID"],
)
def test_missing_is_an_error(missing):
    e = env()
    del e[missing]
    with pytest.raises(ConfigError, match=missing):
        Config.from_env(e)


def test_every_preset_is_an_au_profile():
    for p in LLM_PRESETS.values():
        assert p.profile_id.startswith("au.")
        assert p.foundation_model_id.startswith("anthropic.")


def test_default_model_is_haiku_5_5():
    c = Config.from_env(env())
    assert DEFAULT_LLM == "haiku-5-5"
    assert c.llm == "haiku-5-5"
    assert c.llm_model_id == "au.anthropic.claude-haiku-5-5"


@pytest.mark.parametrize(
    "name,profile,price_in,price_out,effort,cap",
    [
        ("haiku-5-5", "au.anthropic.claude-haiku-5-5", 0.11, 0.55, "low", 3.0),
        ("haiku-4-5", "au.anthropic.claude-haiku-4-5-20251001-v1:0", 1.10, 5.50, "", 16.0),
    ],
)
def test_preset_sets_profile_prices_effort_and_cap(name, profile, price_in, price_out, effort, cap):
    c = Config.from_env(env(SPIKE_LLM=name))
    assert (c.llm, c.llm_model_id) == (name, profile)
    assert (c.llm_price_in, c.llm_price_out) == (price_in, price_out)
    assert c.llm_effort == effort
    assert c.llm_cap_usd == cap


def test_only_the_two_presets_exist():
    assert set(LLM_PRESETS) == {"haiku-5-5", "haiku-4-5"}


@pytest.mark.parametrize("name", ["haiku", "sonnet-4-6", "global.anthropic.claude-haiku-5-5", ""])
def test_unknown_model_name_is_an_error_naming_the_choices(name):
    with pytest.raises(ConfigError, match="haiku-4-5, haiku-5-5"):
        Config.from_env(env(SPIKE_LLM=name))
    with pytest.raises(ConfigError, match="haiku-4-5, haiku-5-5"):
        llm_preset(name)


def test_old_llm_model_id_variable_is_refused():
    # The model used to be Terraform configuration: a stale value must not be
    # ignored quietly, nor pick a model behind the preset's back.
    with pytest.raises(ConfigError, match="SPIKE_LLM"):
        Config.from_env(env(LLM_MODEL_ID="au.anthropic.claude-haiku-5-5"))


def test_price_overrides_apply_on_top_of_a_preset():
    c = Config.from_env(env(SPIKE_LLM="haiku-4-5", LLM_PRICE_IN="1.2", LLM_PRICE_OUT="6"))
    assert (c.llm_price_in, c.llm_price_out) == (1.2, 6.0)
    assert c.llm_model_id == "au.anthropic.claude-haiku-4-5-20251001-v1:0"


def test_haiku_4_5_refuses_an_effort_setting():
    # Haiku 4.5 rejects output_config.effort.
    with pytest.raises(ConfigError, match="LLM_EFFORT"):
        Config.from_env(env(SPIKE_LLM="haiku-4-5", LLM_EFFORT="low"))
    assert Config.from_env(env(SPIKE_LLM="haiku-4-5", LLM_EFFORT="")).llm_effort == ""


def test_au_rule_is_checked_even_for_a_preset(monkeypatch):
    from searchspike import config

    bad = dataclasses.replace(LLM_PRESETS["haiku-5-5"], profile_id="global.anthropic.x")
    monkeypatch.setitem(config.LLM_PRESETS, "haiku-5-5", bad)
    with pytest.raises(ConfigError, match=r"au\."):
        Config.from_env(env())


@pytest.mark.parametrize("value,fresh", [(None, False), ("0", False), ("1", True)])
def test_fresh_switch(value, fresh):
    e = env() if value is None else env(SPIKE_FRESH=value)
    assert Config.from_env(e).fresh is fresh


def test_fresh_switch_must_be_0_or_1():
    with pytest.raises(ConfigError, match="SPIKE_FRESH"):
        Config.from_env(env(SPIKE_FRESH="yes"))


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
    assert stage_config(cfg, "stage2a").index == "spike-chunks"
    assert stage_config(cfg, "confirm-a").index == "spike-chunks-confirm-a"
    assert stage_config(cfg, "confirm-b").index == "spike-chunks-confirm-b"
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


@pytest.mark.parametrize(
    "extra,sent",
    [
        ({}, {"effort": "low"}),
        ({"LLM_EFFORT": ""}, None),
        ({"SPIKE_LLM": "haiku-4-5"}, None),
    ],
)
def test_llm_request_body_follows_the_preset_and_llm_effort(extra, sent):
    from searchspike import evaluate
    from searchspike.checkpoint import MemoryStore
    from searchspike.pipeline import Ctx
    from tests.test_llm import FakeBedrock

    ctx = Ctx(cfg=Config.from_env(env(**extra)), store=MemoryStore())
    fake = FakeBedrock(["ok"])
    ctx._clients["bedrock-runtime"] = fake
    evaluate.llm_for(ctx, "stage1").complete("p", cache_key="k")
    assert fake.bodies[0].get("output_config") == sent
    assert "thinking" not in fake.bodies[0]
    assert fake.model_ids == [ctx.cfg.llm_model_id]


@pytest.mark.parametrize("name,cap", [("haiku-5-5", 3.0), ("haiku-4-5", 16.0)])
def test_llm_for_uses_the_presets_cap_and_prices(name, cap):
    from searchspike import evaluate
    from searchspike.checkpoint import MemoryStore
    from searchspike.pipeline import Ctx

    cfg = Config.from_env(env(SPIKE_LLM=name))
    ctx = Ctx(cfg=cfg, store=MemoryStore())
    ctx._clients["bedrock-runtime"] = object()
    llm = evaluate.llm_for(ctx, "stage1")
    assert llm.cap == cap
    assert llm.model_id == cfg.llm_model_id
    assert llm.price_in == pytest.approx(cfg.llm_price_in / 1e6)
    assert llm.price_out == pytest.approx(cfg.llm_price_out / 1e6)


def test_model_caps_are_per_model():
    # Haiku 4.5's stage 1 generation alone is about $6 at measured acceptance.
    assert {n: p.cap_usd for n, p in LLM_PRESETS.items()} == {"haiku-5-5": 3.0, "haiku-4-5": 16.0}


@pytest.mark.parametrize("name", LLM_PRESETS)
def test_the_model_cap_can_be_raised_on_purpose_only_to_the_ceiling(name):
    assert Config.from_env(env(SPIKE_LLM=name)).llm_cap_usd == LLM_PRESETS[name].cap_usd
    for value in ("20", "30", "0.5"):
        cfg = Config.from_env(env(SPIKE_LLM=name, SPIKE_LLM_CAP_USD=value))
        assert cfg.llm_cap_usd == float(value)
    for bad in ("30.01", "0", "-1", "nan", "inf", "", "$20"):
        with pytest.raises(ConfigError, match="SPIKE_LLM_CAP_USD"):
            Config.from_env(env(SPIKE_LLM=name, SPIKE_LLM_CAP_USD=bad))


def test_the_rerank_cap_can_be_raised_on_purpose_only_to_its_ceiling():
    assert Config.from_env(env()).rerank_cap_usd == 1.0
    for value in ("2", "3", "0.5"):
        assert Config.from_env(env(SPIKE_RERANK_CAP_USD=value)).rerank_cap_usd == float(value)
    for bad in ("3.01", "0", "-1", "nan", "inf", "", "$2"):
        with pytest.raises(ConfigError, match="SPIKE_RERANK_CAP_USD"):
            Config.from_env(env(SPIKE_RERANK_CAP_USD=bad))


def test_known_item_target_cap_defaults_and_is_configurable():
    assert Config.from_env(env()).gen_max_tried == 1000
    assert Config.from_env(env(SPIKE_GEN_MAX_TRIED="300")).gen_max_tried == 300


def test_chunk_settings_default_to_the_real_indexer_with_the_plans_deviations():
    c = Config.from_env(env()).chunking
    assert (c.unit, c.chars, c.overlap, c.elide, c.subject_vector) == (
        "slice",
        4000,
        2,
        "fixed",
        True,
    )


def test_chunk_settings_from_the_environment():
    c = Config.from_env(
        env(
            CHUNK_UNIT="paragraph",
            CHUNK_CHARS="2000",
            CHUNK_OVERLAP="1",
            CHUNK_ELIDE="exact",
            SUBJECT_VECTOR="0",
        )
    ).chunking
    assert c.scheme == "chunks1-paragraph-2000-1-exact-nosubj"


@pytest.mark.parametrize(
    "bad",
    [
        {"CHUNK_UNIT": "page"},
        {"CHUNK_ELIDE": "some"},
        {"SUBJECT_VECTOR": "yes"},
        {"CHUNK_CHARS": "0"},
    ],
)
def test_bad_chunk_settings_are_refused(bad):
    with pytest.raises(ConfigError):
        Config.from_env(env(**bad))
