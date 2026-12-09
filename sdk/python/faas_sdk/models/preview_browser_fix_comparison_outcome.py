from typing import Literal

PreviewBrowserFixComparisonOutcome = Literal[
    "check_changed", "check_unverified", "pending", "still_failing", "verified"
]

PREVIEW_BROWSER_FIX_COMPARISON_OUTCOME_VALUES: set[PreviewBrowserFixComparisonOutcome] = {
    "check_changed",
    "check_unverified",
    "pending",
    "still_failing",
    "verified",
}


def check_preview_browser_fix_comparison_outcome(value: str) -> PreviewBrowserFixComparisonOutcome:
    if value in PREVIEW_BROWSER_FIX_COMPARISON_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_BROWSER_FIX_COMPARISON_OUTCOME_VALUES!r}")
