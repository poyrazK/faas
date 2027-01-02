from typing import Literal

PreviewTesterAutomatic = Literal["off", "pull_request", "push"]

PREVIEW_TESTER_AUTOMATIC_VALUES: set[PreviewTesterAutomatic] = {
    "off",
    "pull_request",
    "push",
}


def check_preview_tester_automatic(value: str) -> PreviewTesterAutomatic:
    if value in PREVIEW_TESTER_AUTOMATIC_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_TESTER_AUTOMATIC_VALUES!r}")
