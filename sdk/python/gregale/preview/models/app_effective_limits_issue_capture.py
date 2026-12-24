from typing import Literal

AppEffectiveLimitsIssueCapture = Literal["auto", "off"]

APP_EFFECTIVE_LIMITS_ISSUE_CAPTURE_VALUES: set[AppEffectiveLimitsIssueCapture] = {
    "auto",
    "off",
}


def check_app_effective_limits_issue_capture(value: str) -> AppEffectiveLimitsIssueCapture:
    if value in APP_EFFECTIVE_LIMITS_ISSUE_CAPTURE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_EFFECTIVE_LIMITS_ISSUE_CAPTURE_VALUES!r}")
