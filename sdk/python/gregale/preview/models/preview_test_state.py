from typing import Literal

PreviewTestState = Literal["cancelled", "failed", "passed", "problems", "queued", "running"]

PREVIEW_TEST_STATE_VALUES: set[PreviewTestState] = {
    "cancelled",
    "failed",
    "passed",
    "problems",
    "queued",
    "running",
}


def check_preview_test_state(value: str) -> PreviewTestState:
    if value in PREVIEW_TEST_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_TEST_STATE_VALUES!r}")
