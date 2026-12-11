from typing import Literal

DebugRouteRecoveryEvidenceCoverage = Literal["observed_only", "unavailable"]

DEBUG_ROUTE_RECOVERY_EVIDENCE_COVERAGE_VALUES: set[DebugRouteRecoveryEvidenceCoverage] = {
    "observed_only",
    "unavailable",
}


def check_debug_route_recovery_evidence_coverage(value: str) -> DebugRouteRecoveryEvidenceCoverage:
    if value in DEBUG_ROUTE_RECOVERY_EVIDENCE_COVERAGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_ROUTE_RECOVERY_EVIDENCE_COVERAGE_VALUES!r}")
