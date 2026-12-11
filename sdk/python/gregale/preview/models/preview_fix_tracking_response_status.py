from typing import Literal

PreviewFixTrackingResponseStatus = Literal["deployment_selected", "preview_closed", "waiting_for_deployment"]

PREVIEW_FIX_TRACKING_RESPONSE_STATUS_VALUES: set[PreviewFixTrackingResponseStatus] = {
    "deployment_selected",
    "preview_closed",
    "waiting_for_deployment",
}


def check_preview_fix_tracking_response_status(value: str) -> PreviewFixTrackingResponseStatus:
    if value in PREVIEW_FIX_TRACKING_RESPONSE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_FIX_TRACKING_RESPONSE_STATUS_VALUES!r}")
