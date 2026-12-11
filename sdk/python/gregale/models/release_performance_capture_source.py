from typing import Literal

ReleasePerformanceCaptureSource = Literal[
    "automatic_handoff", "automatic_promotion", "automatic_rollout_stage", "manual"
]

RELEASE_PERFORMANCE_CAPTURE_SOURCE_VALUES: set[ReleasePerformanceCaptureSource] = {
    "automatic_handoff",
    "automatic_promotion",
    "automatic_rollout_stage",
    "manual",
}


def check_release_performance_capture_source(value: str) -> ReleasePerformanceCaptureSource:
    if value in RELEASE_PERFORMANCE_CAPTURE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_PERFORMANCE_CAPTURE_SOURCE_VALUES!r}")
