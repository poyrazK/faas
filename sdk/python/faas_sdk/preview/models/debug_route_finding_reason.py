from typing import Literal

DebugRouteFindingReason = Literal[
    "http_5xx_threshold_met",
    "insufficient_error_samples",
    "insufficient_traffic",
    "route_attribution_incomplete",
]

DEBUG_ROUTE_FINDING_REASON_VALUES: set[DebugRouteFindingReason] = {
    "http_5xx_threshold_met",
    "insufficient_error_samples",
    "insufficient_traffic",
    "route_attribution_incomplete",
}


def check_debug_route_finding_reason(value: str) -> DebugRouteFindingReason:
    if value in DEBUG_ROUTE_FINDING_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {DEBUG_ROUTE_FINDING_REASON_VALUES!r}"
    )
