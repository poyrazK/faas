#!/usr/bin/env python3
"""Generate pkg/outbound/aiprices/catalog.json (ADR-994).

Input is LiteLLM's model_prices_and_context_window.json (MIT, Copyright (c)
2023 Berri AI; see pkg/outbound/aiprices/NOTICE) at a pinned commit. The
output keeps the chat, completion, responses, embedding, image generation,
transcription and speech models of the providers the AI gateway speaks to
(ADR-994, ADR-997), in US-dollar millicents (ADR 20261019123822), rounded up
so a budget never under-counts:

- token prices (input, cached input, cache write, output, input and output
  image tokens) per million tokens;
- image prices per image;
- audio prices per minute of input audio;
- character prices per million input characters;
- video prices per second of generated video (ADR-1432), for the providers
  whose video calls the gateway meters, with a "<model>@<resolution>" row
  for each resolution LiteLLM prices apart;
- built-in tool prices (ADR-1433): per web search from LiteLLM's
  search_context_cost_per_query (the dearest context size), and for
  OpenAI and Azure OpenAI models the file search price and the price per GB
  code-interpreter container session;
- long-context tiers (--long-context): the prompt size above which a model
  costs more, and by how much, from LiteLLM's *_above_<n>k_tokens prices.

Run it with an isolated interpreter on a downloaded file kept in its own
directory, for example:

  python3 -I scripts/gen_ai_price_catalog.py \
      --input /tmp/litellm/model_prices_and_context_window.json \
      --commit <litellm commit sha> --generated 2026-10-19 \
      --output pkg/outbound/aiprices/catalog.json \\
      --max-output pkg/outbound/aiprices/max_output.json \\
      --max-input pkg/outbound/aiprices/max_input.json \\
      --long-context pkg/outbound/aiprices/long_context.json

`make ai-prices-refresh` does all of that from LiteLLM's newest commit, and
`make ai-prices-check` only says what it would change. The weekly workflow
ai-prices.yml pushes a refresh branch.
"""

import argparse
import json
import re
from decimal import ROUND_CEILING, Decimal

# Gateway provider -> (LiteLLM providers, key prefixes to strip).
PROVIDERS = {
    "openai": (("openai",), ("openai/",)),
    "anthropic": (("anthropic",), ("anthropic/",)),
    "gemini": (("gemini",), ("gemini/",)),
    "azure_openai": (("azure",), ("azure/",)),
    "bedrock": (("bedrock", "bedrock_converse"), ("bedrock/", "converse/")),
    "vertex": (
        (
            "vertex_ai",
            "vertex_ai-language-models",
            "vertex_ai-anthropic_models",
            "vertex_ai-embedding-models",
            "vertex_ai-mistral_models",
            "vertex_ai-llama_models",
            "vertex_ai-ai21_models",
            "vertex_ai-deepseek_models",
            "vertex_ai-qwen_models",
            "vertex_ai-openai_models",
            "vertex_ai-video-models",
        ),
        ("vertex_ai/",),
    ),
}
# Realtime models are priced per token like chat (ADR 20261019072722).
MODES = {"chat", "completion", "responses", "embedding", "image_generation", "audio_transcription", "audio_speech", "realtime"}
AUDIO_MODES = {"audio_transcription", "audio_speech"}
# Video generation is metered for Veo on Gemini and Vertex (ADR-1432).
VIDEO_MODE = "video_generation"
VIDEO_PROVIDERS = {"gemini", "vertex"}
VIDEO_TIER_PREFIX = "output_cost_per_second_"
# Built-in tools (ADR-1433). File search has no LiteLLM model entry: OpenAI's
# pricing page lists $2.50 per 1,000 calls (read 2026-10-16). The container
# price per GB session is LiteLLM's openai/container
# code_interpreter_cost_per_session, which prices a 1 GB container.
OPENAI_TOOL_PROVIDERS = {"openai", "azure_openai"}
FILE_SEARCH_USD_PER_CALL = "0.0025"
CONTAINER_ENTRY = "openai/container"
MAX_PRICE = 1_000_000_000  # api.MaxOutboundAIPriceMillicentsPerMTok
MAX_UNIT_PRICE = 10_000_000  # api.MaxOutboundAIPriceMillicentsPerImage, ...PerAudioMinute and ...PerVideoSecond
MILLICENTS_PER_USD = Decimal(10) ** 5
MAX_MODEL_BYTES = 128  # api.OutboundAIModelNameMaxBytes
MILLICENTS_PER_MTOK_PER_USD_PER_TOKEN = Decimal(10) ** 11


def convert(usd_per_token):
    value = (Decimal(usd_per_token) * MILLICENTS_PER_MTOK_PER_USD_PER_TOKEN).to_integral_value(ROUND_CEILING)
    return int(value)


def convert_unit(usd_per_unit):
    value = (Decimal(usd_per_unit) * MILLICENTS_PER_USD).to_integral_value(ROUND_CEILING)
    return int(value)


def optional(entry, field, convert_fn, scale=1):
    value = entry.get(field)
    if value is None or isinstance(value, (dict, list)):
        return None
    return convert_fn(Decimal(value) * scale)


def media_prices(entry):
    """input_image, output_image, image, audio_minute, characters (ADR-997), video_second (ADR-1432)."""
    if entry.get("mode") == VIDEO_MODE:
        return [None, None, None, None, None, video_price(entry)]
    return [
        optional(entry, "input_cost_per_image_token", convert),
        optional(entry, "output_cost_per_image_token", convert),
        optional(entry, "output_cost_per_image", convert_unit),
        optional(entry, "input_cost_per_second", convert_unit, 60),
        optional(entry, "input_cost_per_character", convert),
        None,
    ]


def video_price(entry):
    """A video model's price per second at its default resolution."""
    for field in ("output_cost_per_video_per_second", "output_cost_per_second"):
        price = optional(entry, field, convert_unit)
        if price is not None:
            return price
    return None


def video_tiers(entry):
    """Resolution -> price per second, for resolutions priced apart."""
    tiers = {}
    for field, value in entry.items():
        if field.startswith(VIDEO_TIER_PREFIX) and value is not None and not isinstance(value, (dict, list)):
            resolution = field[len(VIDEO_TIER_PREFIX):].lower()
            if resolution.isascii() and resolution.isalnum():
                tiers[resolution] = convert_unit(Decimal(value))
    return tiers


def tool_prices(entry, gateway, container_usd):
    """web_search, file_search, code_session_gb (ADR-1433)."""
    web_search = None
    search = entry.get("search_context_cost_per_query")
    if isinstance(search, dict):
        values = [Decimal(value) for value in search.values() if value is not None and not isinstance(value, (dict, list))]
        if values and max(values) > 0:
            web_search = convert_unit(max(values))
    if gateway not in OPENAI_TOOL_PROVIDERS or entry.get("mode") not in {"chat", "responses"}:
        return [web_search, None, None]
    file_search = convert_unit(Decimal(FILE_SEARCH_USD_PER_CALL))
    code_session = None if container_usd is None else convert_unit(container_usd)
    return [web_search, file_search, code_session]


def audio_prices(entry):
    """input_audio, cached_input_audio, output_audio per million audio tokens (ADR 20261019072722)."""
    return [
        optional(entry, "input_cost_per_audio_token", convert),
        optional(entry, "cache_read_input_audio_token_cost", convert),
        optional(entry, "output_cost_per_audio_token", convert),
    ]


def within_limits(row):
    limits = [MAX_PRICE] * 6 + [MAX_UNIT_PRICE, MAX_UNIT_PRICE, MAX_PRICE, MAX_UNIT_PRICE] + [MAX_UNIT_PRICE] * 3 + [MAX_PRICE] * 3
    return all(value is None or 0 <= value <= limit for value, limit in zip(row, limits))


def model_name(key, prefixes):
    for prefix in prefixes:
        if key.startswith(prefix):
            key = key[len(prefix):]
            break
    # Region- or tier-scoped variants ("azure/eu/...", "bedrock/us-east-1/...")
    # are not model names a provider reports.
    if not key or "/" in key or len(key) > MAX_MODEL_BYTES or not key.isascii() or not key.isprintable():
        return None
    return key


GENERATION_MODES = {"chat", "completion", "responses"}
MAX_OUTPUT_TOKENS = 1_000_000
MAX_INPUT_TOKENS = 10_000_000


def output_limit(entry):
    """The model's longest response in tokens, or None when LiteLLM does not say."""
    for field in ("max_output_tokens", "max_tokens"):
        value = entry.get(field)
        if isinstance(value, (int, Decimal)) and not isinstance(value, bool) and 0 < value <= MAX_OUTPUT_TOKENS:
            return int(value)
    return None


def input_limit(entry):
    """The model's context window in input tokens, or None when LiteLLM does not say."""
    value = entry.get("max_input_tokens")
    if isinstance(value, (int, Decimal)) and not isinstance(value, bool) and 0 < value <= MAX_INPUT_TOKENS:
        return int(value)
    return None


# LiteLLM's base-tier long-prompt input price, e.g.
# input_cost_per_token_above_272k_tokens; _priority, _flex and _batches
# variants are other service tiers.
LONG_CONTEXT_FIELD = re.compile(r"input_cost_per_token_above_(\d+)k_tokens")
# api.OutboundAILongContext* bounds.
MIN_TIER_TOKENS, MAX_TIER_TOKENS = 1_000, 2_000_000
MAX_TIER_PERCENT = 1_000


def long_context_tier(entry):
    """[above input tokens, input percent, output percent], or None for a flat price.

    One percentage covers every input price, so it is the largest of the
    input, cache-read and cache-write ratios: a cap must not under-count.
    With several thresholds the lowest starts the dearest percentages.
    """
    thresholds = sorted(int(match[1]) for match in map(LONG_CONTEXT_FIELD.fullmatch, entry)
                        if match and entry[match[0]] is not None)
    if not thresholds:
        return None

    def percent(fields):
        ratios = [Decimal(100)]
        for field in fields:
            base = entry.get(field)
            for threshold in thresholds:
                above = entry.get(f"{field}_above_{threshold}k_tokens")
                if base and above:
                    ratios.append(Decimal(above) / Decimal(base) * 100)
        # Prices are decimals, so an exact ratio can carry division noise.
        return int(max(ratios).quantize(Decimal("0.0001")).to_integral_value(ROUND_CEILING))

    tier = [thresholds[0] * 1000,
            percent(("input_cost_per_token", "cache_read_input_token_cost", "cache_creation_input_token_cost")),
            percent(("output_cost_per_token",))]
    if not MIN_TIER_TOKENS <= tier[0] <= MAX_TIER_TOKENS or max(tier[1:]) > MAX_TIER_PERCENT or max(tier[1:]) == 100:
        return None
    return tier


def render_max_outputs(meta, max_outputs, unit="tokens: the longest response a generation model returns"):
    out = dict(meta)
    out["unit"] = unit
    out["providers"] = {gateway: dict(sorted(models.items())) for gateway, models in sorted(max_outputs.items())}
    return json.dumps(out, indent=1, sort_keys=False) + "\n"


def build(data, max_outputs=None, max_inputs=None, tiers=None):
    container = data.get(CONTAINER_ENTRY, {}).get("code_interpreter_cost_per_session")
    container_usd = None if container is None else Decimal(container)
    providers = {}
    for gateway, (sources, prefixes) in PROVIDERS.items():
        models = {}
        for key, entry in data.items():
            if not isinstance(entry, dict) or entry.get("litellm_provider") not in sources:
                continue
            video = entry.get("mode") == VIDEO_MODE
            if (video and gateway not in VIDEO_PROVIDERS) or (not video and entry.get("mode") not in MODES):
                continue
            name = model_name(key, prefixes)
            if name is None:
                continue
            media = media_prices(entry)
            token_input = entry.get("input_cost_per_token")
            if token_input is None and not any(media):
                continue
            # Audio models bill audio tokens as input; the dearer of the two
            # input prices keeps a cap from under-counting.
            if entry.get("mode") in AUDIO_MODES and entry.get("input_cost_per_audio_token") is not None:
                token_input = max(Decimal(token_input or 0), Decimal(entry["input_cost_per_audio_token"]))
            input_price = 0 if token_input is None else convert(token_input)
            cached = entry.get("cache_read_input_token_cost")
            write = entry.get("cache_creation_input_token_cost")
            output = entry.get("output_cost_per_token")
            row = [
                input_price,
                input_price if cached is None else convert(cached),
                input_price if write is None else convert(write),
                0 if output is None else convert(output),
            ] + media + tool_prices(entry, gateway, container_usd) + audio_prices(entry)
            # Free experimental entries say nothing about spend; without a
            # row the call stays unpriced exactly as before the catalog.
            if not within_limits(row) or not any(row):
                continue
            # The same model under two LiteLLM providers keeps the dearer
            # entry: a spend cap must not under-count.
            if name not in models or price_weight(row) > price_weight(models[name]):
                models[name] = row
                # The tier belongs to the entry whose prices are used.
                if tiers is not None and not video:
                    tier = long_context_tier(entry)
                    if tier is None:
                        tiers.setdefault(gateway, {}).pop(name, None)
                    else:
                        tiers.setdefault(gateway, {})[name] = tier
            # A generation model's longest response: the gateway reserves it
            # when a call names no output ceiling (cost-control review
            # 2026-11-19, N17). The larger of two entries never under-counts.
            if max_outputs is not None and entry.get("mode") in GENERATION_MODES:
                limit = output_limit(entry)
                if limit is not None and limit > max_outputs.setdefault(gateway, {}).get(name, 0):
                    max_outputs[gateway][name] = limit
            # Its context window: a call that continues context stored at
            # the provider (previous_response_id, a conversation, cached
            # content) reserves it, since its body does not show that input.
            if max_inputs is not None and entry.get("mode") in GENERATION_MODES:
                limit = input_limit(entry)
                if limit is not None and limit > max_inputs.setdefault(gateway, {}).get(name, 0):
                    max_inputs[gateway][name] = limit
            if video:
                for resolution, price in video_tiers(entry).items():
                    tier_name = name + "@" + resolution
                    tier_row = [0, 0, 0, 0, None, None, None, None, None, price, None, None, None, None, None, None]
                    if len(tier_name) <= MAX_MODEL_BYTES and within_limits(tier_row) and (
                            tier_name not in models or price_weight(tier_row) > price_weight(models[tier_name])):
                        models[tier_name] = tier_row
        providers[gateway] = dict(sorted(models.items()))
    return providers


def keep_previous(previous, current):
    """current plus every model previous has and current lacks, per provider."""
    if not previous:
        return current
    merged = {gateway: dict(models) for gateway, models in current.items()}
    for gateway, models in previous.items():
        target = merged.setdefault(gateway, {})
        for name, value in models.items():
            target.setdefault(name, value)
    return {gateway: dict(sorted(models.items())) for gateway, models in sorted(merged.items())}


def keep_tiers(previous, tiers, listed):
    """tiers plus the previous tiers of models LiteLLM no longer lists.

    A model it still lists without a tier lost its surcharge, so its old tier
    goes.
    """
    gone = {gateway: {name: tier for name, tier in models.items() if name not in listed.get(gateway, {})}
            for gateway, models in (previous or {}).items()}
    return {gateway: models for gateway, models in keep_previous(gone, tiers).items() if models}


def price_weight(row):
    return sum(value for value in row if value is not None)


def render(meta, providers):
    lines = ["{"]
    for key, value in meta.items():
        lines.append(f"  {json.dumps(key)}: {json.dumps(value)},")
    lines.append('  "providers": {')
    names = list(providers)
    for index, provider in enumerate(names):
        lines.append(f"    {json.dumps(provider)}: {{")
        models = list(providers[provider].items())
        for model_index, (model, row) in enumerate(models):
            comma = "," if model_index < len(models) - 1 else ""
            lines.append(f"      {json.dumps(model)}: {json.dumps(row)}{comma}")
        lines.append("    }" + ("," if index < len(names) - 1 else ""))
    lines.append("  }")
    lines.append("}")
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--input", required=True)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--generated", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--max-output", help="also write each generation model's longest response here (max_output.json)")
    parser.add_argument("--max-input", help="also write each generation model's context window here (max_input.json)")
    parser.add_argument("--long-context", help="also write each model's long-context tier here (long_context.json)")
    parser.add_argument("--keep", action="store_true",
                        help="keep the rows of models already in the output files that LiteLLM no longer lists: "
                             "dropping one would refuse its calls under a cost cap")
    args = parser.parse_args()
    with open(args.input, encoding="utf-8") as handle:
        data = json.load(handle, parse_float=Decimal)
    meta = {
        "source": "https://github.com/BerriAI/litellm/blob/" + args.commit + "/model_prices_and_context_window.json",
        "license": "MIT, Copyright (c) 2023 Berri AI; see NOTICE",
        "generated": args.generated,
        "currency": "USD",
        "unit": "USD millicents, rounded up: per million tokens or characters, per image, per audio minute, per second of video, "
                "per web search, per file search, per GB container session, per million audio tokens",
        "fields": ["input", "cached_input", "cache_write", "output", "input_image", "output_image", "image", "audio_minute", "characters",
                   "video_second", "web_search", "file_search", "code_session_gb", "input_audio", "cached_input_audio", "output_audio"],
    }
    previous = {}
    if args.keep:
        for name, path in (("catalog", args.output), ("max_output", args.max_output), ("max_input", args.max_input),
                           ("long_context", args.long_context)):
            try:
                with open(path, encoding="utf-8") as handle:
                    previous[name] = json.load(handle)["providers"]
            except (TypeError, OSError, ValueError, KeyError):
                previous[name] = None
    with open(args.output, "w", encoding="utf-8") as handle:
        max_outputs = {} if args.max_output else None
        max_inputs = {} if args.max_input else None
        tiers = {}
        providers = build(data, max_outputs, max_inputs, tiers)
        if args.keep:
            tiers = keep_tiers(previous.get("long_context"), tiers, providers)
        if args.keep:
            providers = keep_previous(previous.get("catalog"), providers)
        handle.write(render(meta, providers))
    limits_meta = {key: meta[key] for key in ("source", "license", "generated")}
    if args.max_output:
        with open(args.max_output, "w", encoding="utf-8") as handle:
            handle.write(render_max_outputs(limits_meta, keep_previous(previous.get("max_output"), max_outputs)))
    if args.max_input:
        with open(args.max_input, "w", encoding="utf-8") as handle:
            handle.write(render_max_outputs(limits_meta, keep_previous(previous.get("max_input"), max_inputs),
                                            "tokens: the context window of a generation model"))
    if args.long_context:
        with open(args.long_context, "w", encoding="utf-8") as handle:
            handle.write(render(dict(limits_meta, fields=["above_input_tokens", "input_percent", "output_percent"]),
                                {gateway: dict(sorted(models.items())) for gateway, models in sorted(tiers.items())}))


if __name__ == "__main__":
    main()
