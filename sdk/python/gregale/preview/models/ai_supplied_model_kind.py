from typing import Literal

AISuppliedModelKind = Literal["chat", "embeddings"]

AI_SUPPLIED_MODEL_KIND_VALUES: set[AISuppliedModelKind] = {
    "chat",
    "embeddings",
}


def check_ai_supplied_model_kind(value: str) -> AISuppliedModelKind:
    if value in AI_SUPPLIED_MODEL_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_SUPPLIED_MODEL_KIND_VALUES!r}")
