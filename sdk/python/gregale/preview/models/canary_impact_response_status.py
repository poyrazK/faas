from typing import Literal

CanaryImpactResponseStatus = Literal[
    "available",
    "inactive",
    "incomplete_telemetry",
    "production_only",
    "sample_limited",
    "settling",
    "stable_unavailable",
]

CANARY_IMPACT_RESPONSE_STATUS_VALUES: set[CanaryImpactResponseStatus] = {
    "available",
    "inactive",
    "incomplete_telemetry",
    "production_only",
    "sample_limited",
    "settling",
    "stable_unavailable",
}


def check_canary_impact_response_status(value: str) -> CanaryImpactResponseStatus:
    if value in CANARY_IMPACT_RESPONSE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_IMPACT_RESPONSE_STATUS_VALUES!r}")
