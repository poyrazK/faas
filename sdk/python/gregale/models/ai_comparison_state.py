from typing import Literal

AIComparisonState = Literal["done", "failed", "pending", "ready", "running"]

AI_COMPARISON_STATE_VALUES: set[AIComparisonState] = {
    "done",
    "failed",
    "pending",
    "ready",
    "running",
}


def check_ai_comparison_state(value: str) -> AIComparisonState:
    if value in AI_COMPARISON_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_COMPARISON_STATE_VALUES!r}")
