from typing import Literal

DebugRouteLatencyFindingBaselineBasis = Literal["before_rollout", "preceding_window"]

DEBUG_ROUTE_LATENCY_FINDING_BASELINE_BASIS_VALUES: set[
    DebugRouteLatencyFindingBaselineBasis
] = {
    "before_rollout",
    "preceding_window",
}


def check_debug_route_latency_finding_baseline_basis(
    value: str,
) -> DebugRouteLatencyFindingBaselineBasis:
    if value in DEBUG_ROUTE_LATENCY_FINDING_BASELINE_BASIS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {DEBUG_ROUTE_LATENCY_FINDING_BASELINE_BASIS_VALUES!r}"
    )
