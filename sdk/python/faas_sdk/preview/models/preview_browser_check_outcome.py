from typing import Literal

PreviewBrowserCheckOutcome = Literal["failed", "passed", "running"]

PREVIEW_BROWSER_CHECK_OUTCOME_VALUES: set[PreviewBrowserCheckOutcome] = {
    "failed",
    "passed",
    "running",
}


def check_preview_browser_check_outcome(value: str) -> PreviewBrowserCheckOutcome:
    if value in PREVIEW_BROWSER_CHECK_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_BROWSER_CHECK_OUTCOME_VALUES!r}")
