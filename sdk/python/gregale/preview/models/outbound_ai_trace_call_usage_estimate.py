from typing import Literal

OutboundAITraceCallUsageEstimate = Literal["no_answer", "received_text", "reserved_maximum", "run_time"]

OUTBOUND_AI_TRACE_CALL_USAGE_ESTIMATE_VALUES: set[OutboundAITraceCallUsageEstimate] = {
    "no_answer",
    "received_text",
    "reserved_maximum",
    "run_time",
}


def check_outbound_ai_trace_call_usage_estimate(value: str) -> OutboundAITraceCallUsageEstimate:
    if value in OUTBOUND_AI_TRACE_CALL_USAGE_ESTIMATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OUTBOUND_AI_TRACE_CALL_USAGE_ESTIMATE_VALUES!r}")
