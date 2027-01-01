from typing import Literal

CreateAppRequestIssueCapture = Literal["auto", "off"]

CREATE_APP_REQUEST_ISSUE_CAPTURE_VALUES: set[CreateAppRequestIssueCapture] = {
    "auto",
    "off",
}


def check_create_app_request_issue_capture(value: str) -> CreateAppRequestIssueCapture:
    if value in CREATE_APP_REQUEST_ISSUE_CAPTURE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CREATE_APP_REQUEST_ISSUE_CAPTURE_VALUES!r}")
