from typing import Literal

StagedPreviewRouteStatus = Literal["failed", "passed", "pending", "unavailable"]

STAGED_PREVIEW_ROUTE_STATUS_VALUES: set[StagedPreviewRouteStatus] = {
    "failed",
    "passed",
    "pending",
    "unavailable",
}


def check_staged_preview_route_status(value: str) -> StagedPreviewRouteStatus:
    if value in STAGED_PREVIEW_ROUTE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {STAGED_PREVIEW_ROUTE_STATUS_VALUES!r}")
