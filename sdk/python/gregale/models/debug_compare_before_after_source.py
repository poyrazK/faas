from typing import Literal

DebugCompareBeforeAfterSource = Literal["manual", "recorded_handoff", "recorded_promotion"]

DEBUG_COMPARE_BEFORE_AFTER_SOURCE_VALUES: set[DebugCompareBeforeAfterSource] = {
    "manual",
    "recorded_handoff",
    "recorded_promotion",
}


def check_debug_compare_before_after_source(value: str) -> DebugCompareBeforeAfterSource:
    if value in DEBUG_COMPARE_BEFORE_AFTER_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_COMPARE_BEFORE_AFTER_SOURCE_VALUES!r}")
