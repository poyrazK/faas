from typing import Literal

CacheInspectResultReason = Literal[
    "cache_changed",
    "gateway_unavailable",
    "prepared_cache_unavailable",
    "request_policy",
    "routing_unavailable",
    "rule_mismatch",
    "shared_cache_unavailable",
]

CACHE_INSPECT_RESULT_REASON_VALUES: set[CacheInspectResultReason] = {
    "cache_changed",
    "gateway_unavailable",
    "prepared_cache_unavailable",
    "request_policy",
    "routing_unavailable",
    "rule_mismatch",
    "shared_cache_unavailable",
}


def check_cache_inspect_result_reason(value: str) -> CacheInspectResultReason:
    if value in CACHE_INSPECT_RESULT_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_INSPECT_RESULT_REASON_VALUES!r}")
