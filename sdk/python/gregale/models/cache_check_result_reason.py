from typing import Literal

CacheCheckResultReason = Literal[
    "credentials", "different_rule", "no_cache_decision", "request_ineligible", "response_cache_control"
]

CACHE_CHECK_RESULT_REASON_VALUES: set[CacheCheckResultReason] = {
    "credentials",
    "different_rule",
    "no_cache_decision",
    "request_ineligible",
    "response_cache_control",
}


def check_cache_check_result_reason(value: str) -> CacheCheckResultReason:
    if value in CACHE_CHECK_RESULT_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_CHECK_RESULT_REASON_VALUES!r}")
