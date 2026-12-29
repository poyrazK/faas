from typing import Literal

AISuppliedModelOutputLimitField = Literal["max_completion_tokens", "max_tokens"]

AI_SUPPLIED_MODEL_OUTPUT_LIMIT_FIELD_VALUES: set[AISuppliedModelOutputLimitField] = {
    "max_completion_tokens",
    "max_tokens",
}


def check_ai_supplied_model_output_limit_field(value: str) -> AISuppliedModelOutputLimitField:
    if value in AI_SUPPLIED_MODEL_OUTPUT_LIMIT_FIELD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_SUPPLIED_MODEL_OUTPUT_LIMIT_FIELD_VALUES!r}")
