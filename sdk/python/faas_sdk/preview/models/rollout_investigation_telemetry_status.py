from typing import Literal

RolloutInvestigationTelemetryStatus = Literal["available", "expired", "not_captured", "not_retained", "unavailable"]

ROLLOUT_INVESTIGATION_TELEMETRY_STATUS_VALUES: set[RolloutInvestigationTelemetryStatus] = {
    "available",
    "expired",
    "not_captured",
    "not_retained",
    "unavailable",
}


def check_rollout_investigation_telemetry_status(value: str) -> RolloutInvestigationTelemetryStatus:
    if value in ROLLOUT_INVESTIGATION_TELEMETRY_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROLLOUT_INVESTIGATION_TELEMETRY_STATUS_VALUES!r}")
