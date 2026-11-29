from typing import Literal

WorkspaceRouteRegressionOutcome = Literal[
    "inconclusive", "open", "recovered", "still_regressed", "superseded", "waiting"
]

WORKSPACE_ROUTE_REGRESSION_OUTCOME_VALUES: set[WorkspaceRouteRegressionOutcome] = {
    "inconclusive",
    "open",
    "recovered",
    "still_regressed",
    "superseded",
    "waiting",
}


def check_workspace_route_regression_outcome(value: str) -> WorkspaceRouteRegressionOutcome:
    if value in WORKSPACE_ROUTE_REGRESSION_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {WORKSPACE_ROUTE_REGRESSION_OUTCOME_VALUES!r}")
