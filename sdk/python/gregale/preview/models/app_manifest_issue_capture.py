from typing import Literal

AppManifestIssueCapture = Literal["auto", "off"]

APP_MANIFEST_ISSUE_CAPTURE_VALUES: set[AppManifestIssueCapture] = {
    "auto",
    "off",
}


def check_app_manifest_issue_capture(value: str) -> AppManifestIssueCapture:
    if value in APP_MANIFEST_ISSUE_CAPTURE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_MANIFEST_ISSUE_CAPTURE_VALUES!r}")
