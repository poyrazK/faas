from typing import Literal

AIComparisonVerdict = Literal["fail", "inconclusive", "pass"]

AI_COMPARISON_VERDICT_VALUES: set[AIComparisonVerdict] = {
    "fail",
    "inconclusive",
    "pass",
}


def check_ai_comparison_verdict(value: str) -> AIComparisonVerdict:
    if value in AI_COMPARISON_VERDICT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_COMPARISON_VERDICT_VALUES!r}")
