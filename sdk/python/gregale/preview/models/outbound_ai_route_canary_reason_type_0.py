from typing import Literal

OutboundAIRouteCanaryReasonType0 = Literal["cost_per_call", "error_rate", "flagged_rate", "latency"]

OUTBOUND_AI_ROUTE_CANARY_REASON_TYPE_0_VALUES: set[OutboundAIRouteCanaryReasonType0] = {
    "cost_per_call",
    "error_rate",
    "flagged_rate",
    "latency",
}


def check_outbound_ai_route_canary_reason_type_0(value: str) -> OutboundAIRouteCanaryReasonType0:
    if value in OUTBOUND_AI_ROUTE_CANARY_REASON_TYPE_0_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OUTBOUND_AI_ROUTE_CANARY_REASON_TYPE_0_VALUES!r}")
