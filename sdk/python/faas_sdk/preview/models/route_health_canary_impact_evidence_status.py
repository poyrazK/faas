from enum import Enum


class RouteHealthCanaryImpactEvidenceStatus(str, Enum):
    AVAILABLE = "available"
    CAPTURE_UNAVAILABLE = "capture_unavailable"
    INCOMPLETE_TELEMETRY = "incomplete_telemetry"
    SAMPLE_LIMITED = "sample_limited"
    SETTLING = "settling"
    STABLE_UNAVAILABLE = "stable_unavailable"

    def __str__(self) -> str:
        return str(self.value)
