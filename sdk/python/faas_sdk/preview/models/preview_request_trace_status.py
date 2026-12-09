from typing import Literal

PreviewRequestTraceStatus = Literal["captured", "unavailable"]

PREVIEW_REQUEST_TRACE_STATUS_VALUES: set[PreviewRequestTraceStatus] = {
    "captured",
    "unavailable",
}


def check_preview_request_trace_status(value: str) -> PreviewRequestTraceStatus:
    if value in PREVIEW_REQUEST_TRACE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_REQUEST_TRACE_STATUS_VALUES!r}")
