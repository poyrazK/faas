from typing import Literal

RecordOrganicConversionBodyEngine = Literal["chatgpt", "claude", "copilot", "gemini", "google", "other", "perplexity"]

RECORD_ORGANIC_CONVERSION_BODY_ENGINE_VALUES: set[RecordOrganicConversionBodyEngine] = {
    "chatgpt",
    "claude",
    "copilot",
    "gemini",
    "google",
    "other",
    "perplexity",
}


def check_record_organic_conversion_body_engine(value: str) -> RecordOrganicConversionBodyEngine:
    if value in RECORD_ORGANIC_CONVERSION_BODY_ENGINE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RECORD_ORGANIC_CONVERSION_BODY_ENGINE_VALUES!r}")
