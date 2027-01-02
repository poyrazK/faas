from typing import Literal

OutboundAIUsageEstimateReason = Literal["no_answer", "received_text", "reserved_maximum", "run_time"]

OUTBOUND_AI_USAGE_ESTIMATE_REASON_VALUES: set[OutboundAIUsageEstimateReason] = {
    "no_answer",
    "received_text",
    "reserved_maximum",
    "run_time",
}


def check_outbound_ai_usage_estimate_reason(value: str) -> OutboundAIUsageEstimateReason:
    if value in OUTBOUND_AI_USAGE_ESTIMATE_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OUTBOUND_AI_USAGE_ESTIMATE_REASON_VALUES!r}")
