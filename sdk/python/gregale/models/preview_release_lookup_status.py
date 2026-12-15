from typing import Literal

PreviewReleaseLookupStatus = Literal["choose_preview", "not_found", "preview_release", "waiting_for_preview"]

PREVIEW_RELEASE_LOOKUP_STATUS_VALUES: set[PreviewReleaseLookupStatus] = {
    "choose_preview",
    "not_found",
    "preview_release",
    "waiting_for_preview",
}


def check_preview_release_lookup_status(value: str) -> PreviewReleaseLookupStatus:
    if value in PREVIEW_RELEASE_LOOKUP_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_RELEASE_LOOKUP_STATUS_VALUES!r}")
