from typing import Literal

PreviewBuildLogPageStatus = Literal["available", "unavailable"]

PREVIEW_BUILD_LOG_PAGE_STATUS_VALUES: set[PreviewBuildLogPageStatus] = {
    "available",
    "unavailable",
}


def check_preview_build_log_page_status(value: str) -> PreviewBuildLogPageStatus:
    if value in PREVIEW_BUILD_LOG_PAGE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_BUILD_LOG_PAGE_STATUS_VALUES!r}")
