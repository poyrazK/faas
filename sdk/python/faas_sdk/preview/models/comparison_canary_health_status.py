from typing import Literal

ComparisonCanaryHealthStatus = Literal["current", "historical", "pending", "stale"]

COMPARISON_CANARY_HEALTH_STATUS_VALUES: set[ComparisonCanaryHealthStatus] = {
    "current",
    "historical",
    "pending",
    "stale",
}


def check_comparison_canary_health_status(value: str) -> ComparisonCanaryHealthStatus:
    if value in COMPARISON_CANARY_HEALTH_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {COMPARISON_CANARY_HEALTH_STATUS_VALUES!r}")
