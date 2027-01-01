from typing import Literal

IssueAutomaticCaptureSetting = Literal["auto", "off"]

ISSUE_AUTOMATIC_CAPTURE_SETTING_VALUES: set[IssueAutomaticCaptureSetting] = {
    "auto",
    "off",
}


def check_issue_automatic_capture_setting(value: str) -> IssueAutomaticCaptureSetting:
    if value in ISSUE_AUTOMATIC_CAPTURE_SETTING_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ISSUE_AUTOMATIC_CAPTURE_SETTING_VALUES!r}")
