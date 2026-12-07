from typing import Literal

ComparisonCanaryHealthSampleStatus = Literal["insufficient", "observed"]

COMPARISON_CANARY_HEALTH_SAMPLE_STATUS_VALUES: set[ComparisonCanaryHealthSampleStatus] = {
    "insufficient",
    "observed",
}


def check_comparison_canary_health_sample_status(
    value: str,
) -> ComparisonCanaryHealthSampleStatus:
    if value in COMPARISON_CANARY_HEALTH_SAMPLE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {COMPARISON_CANARY_HEALTH_SAMPLE_STATUS_VALUES!r}")
