from typing import Literal

OutboundAIRequestLogEntryUsageEstimate = Literal["no_answer", "received_text", "reserved_maximum", "run_time"]

OUTBOUND_AI_REQUEST_LOG_ENTRY_USAGE_ESTIMATE_VALUES: set[OutboundAIRequestLogEntryUsageEstimate] = {
    "no_answer",
    "received_text",
    "reserved_maximum",
    "run_time",
}


def check_outbound_ai_request_log_entry_usage_estimate(value: str) -> OutboundAIRequestLogEntryUsageEstimate:
    if value in OUTBOUND_AI_REQUEST_LOG_ENTRY_USAGE_ESTIMATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OUTBOUND_AI_REQUEST_LOG_ENTRY_USAGE_ESTIMATE_VALUES!r}"
    )
