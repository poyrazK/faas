from typing import Literal

PreviewBrowserCheckRequestOutcome = Literal["failed", "passed"]

PREVIEW_BROWSER_CHECK_REQUEST_OUTCOME_VALUES: set[PreviewBrowserCheckRequestOutcome] = {
    "failed",
    "passed",
}


def check_preview_browser_check_request_outcome(value: str) -> PreviewBrowserCheckRequestOutcome:
    if value in PREVIEW_BROWSER_CHECK_REQUEST_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_BROWSER_CHECK_REQUEST_OUTCOME_VALUES!r}")
