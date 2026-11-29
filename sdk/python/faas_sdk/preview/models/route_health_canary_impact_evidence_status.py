from typing import Literal

RouteHealthCanaryImpactEvidenceStatus = Literal[
    "available", "capture_unavailable", "incomplete_telemetry", "sample_limited", "settling", "stable_unavailable"
]

ROUTE_HEALTH_CANARY_IMPACT_EVIDENCE_STATUS_VALUES: set[RouteHealthCanaryImpactEvidenceStatus] = {
    "available",
    "capture_unavailable",
    "incomplete_telemetry",
    "sample_limited",
    "settling",
    "stable_unavailable",
}


def check_route_health_canary_impact_evidence_status(value: str) -> RouteHealthCanaryImpactEvidenceStatus:
    if value in ROUTE_HEALTH_CANARY_IMPACT_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ROUTE_HEALTH_CANARY_IMPACT_EVIDENCE_STATUS_VALUES!r}"
    )
