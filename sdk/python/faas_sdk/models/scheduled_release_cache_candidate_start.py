from typing import Literal

ScheduledReleaseCacheCandidateStart = Literal["already_running", "failed", "started", "starting"]

SCHEDULED_RELEASE_CACHE_CANDIDATE_START_VALUES: set[ScheduledReleaseCacheCandidateStart] = {
    "already_running",
    "failed",
    "started",
    "starting",
}


def check_scheduled_release_cache_candidate_start(value: str) -> ScheduledReleaseCacheCandidateStart:
    if value in SCHEDULED_RELEASE_CACHE_CANDIDATE_START_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SCHEDULED_RELEASE_CACHE_CANDIDATE_START_VALUES!r}")
