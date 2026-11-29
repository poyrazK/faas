from enum import Enum


class RouteRegressionRollbackCheckReason(str, Enum):
    CUTOVER_UNAVAILABLE = "cutover_unavailable"
    INCOMPLETE_TELEMETRY = "incomplete_telemetry"
    INSUFFICIENT_REQUESTS = "insufficient_requests"
    ROUTE_BUDGET_CHANGED = "route_budget_changed"
    SAMPLE_LIMITED = "sample_limited"
    SERVING_RELEASE_CHANGED = "serving_release_changed"
    UNCERTAIN_BREACH_COUNT = "uncertain_breach_count"

    def __str__(self) -> str:
        return str(self.value)
