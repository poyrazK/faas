from typing import Literal

GregaleAIModelKind = Literal["chat", "embeddings"]

GREGALE_AI_MODEL_KIND_VALUES: set[GregaleAIModelKind] = {
    "chat",
    "embeddings",
}


def check_gregale_ai_model_kind(value: str) -> GregaleAIModelKind:
    if value in GREGALE_AI_MODEL_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GREGALE_AI_MODEL_KIND_VALUES!r}")
