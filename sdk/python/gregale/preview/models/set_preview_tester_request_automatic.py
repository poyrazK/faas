from typing import Literal

SetPreviewTesterRequestAutomatic = Literal["off", "pull_request", "push"]

SET_PREVIEW_TESTER_REQUEST_AUTOMATIC_VALUES: set[SetPreviewTesterRequestAutomatic] = {
    "off",
    "pull_request",
    "push",
}


def check_set_preview_tester_request_automatic(value: str) -> SetPreviewTesterRequestAutomatic:
    if value in SET_PREVIEW_TESTER_REQUEST_AUTOMATIC_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SET_PREVIEW_TESTER_REQUEST_AUTOMATIC_VALUES!r}")
