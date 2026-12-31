from typing import Literal

IssueBrowserActivityKind = Literal["navigation", "request"]

ISSUE_BROWSER_ACTIVITY_KIND_VALUES: set[IssueBrowserActivityKind] = {
    "navigation",
    "request",
}


def check_issue_browser_activity_kind(value: str) -> IssueBrowserActivityKind:
    if value in ISSUE_BROWSER_ACTIVITY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ISSUE_BROWSER_ACTIVITY_KIND_VALUES!r}")
