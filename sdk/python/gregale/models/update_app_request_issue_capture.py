from typing import Literal

UpdateAppRequestIssueCapture = Literal["auto", "off"]

UPDATE_APP_REQUEST_ISSUE_CAPTURE_VALUES: set[UpdateAppRequestIssueCapture] = {
    "auto",
    "off",
}


def check_update_app_request_issue_capture(value: str) -> UpdateAppRequestIssueCapture:
    if value in UPDATE_APP_REQUEST_ISSUE_CAPTURE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {UPDATE_APP_REQUEST_ISSUE_CAPTURE_VALUES!r}")
