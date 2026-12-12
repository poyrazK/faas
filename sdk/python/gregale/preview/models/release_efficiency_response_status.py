from typing import Literal

ReleaseEfficiencyResponseStatus = Literal[
    "available",
    "incomplete_telemetry",
    "insufficient_traffic",
    "metering_incomplete",
    "mixed_traffic",
    "mixed_workload",
    "no_previous_release",
    "outside_retention",
    "rollout_window_unavailable",
    "sample_limited",
    "settling",
    "sole_production_required",
    "traffic_changed",
]

RELEASE_EFFICIENCY_RESPONSE_STATUS_VALUES: set[ReleaseEfficiencyResponseStatus] = {
    "available",
    "incomplete_telemetry",
    "insufficient_traffic",
    "metering_incomplete",
    "mixed_traffic",
    "mixed_workload",
    "no_previous_release",
    "outside_retention",
    "rollout_window_unavailable",
    "sample_limited",
    "settling",
    "sole_production_required",
    "traffic_changed",
}


def check_release_efficiency_response_status(value: str) -> ReleaseEfficiencyResponseStatus:
    if value in RELEASE_EFFICIENCY_RESPONSE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EFFICIENCY_RESPONSE_STATUS_VALUES!r}")
