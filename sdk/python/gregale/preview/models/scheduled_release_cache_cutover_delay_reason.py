from typing import Literal

ScheduledReleaseCacheCutoverDelayReason = Literal["cache_preparation", "candidate", "release_gate"]

SCHEDULED_RELEASE_CACHE_CUTOVER_DELAY_REASON_VALUES: set[ScheduledReleaseCacheCutoverDelayReason] = {
    "cache_preparation",
    "candidate",
    "release_gate",
}


def check_scheduled_release_cache_cutover_delay_reason(value: str) -> ScheduledReleaseCacheCutoverDelayReason:
    if value in SCHEDULED_RELEASE_CACHE_CUTOVER_DELAY_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {SCHEDULED_RELEASE_CACHE_CUTOVER_DELAY_REASON_VALUES!r}"
    )
