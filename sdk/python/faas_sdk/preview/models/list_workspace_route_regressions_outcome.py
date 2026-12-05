from typing import Literal

ListWorkspaceRouteRegressionsOutcome = Literal[
    "inconclusive", "open", "recovered", "still_regressed", "superseded", "waiting"
]

LIST_WORKSPACE_ROUTE_REGRESSIONS_OUTCOME_VALUES: set[ListWorkspaceRouteRegressionsOutcome] = {
    "inconclusive",
    "open",
    "recovered",
    "still_regressed",
    "superseded",
    "waiting",
}


def check_list_workspace_route_regressions_outcome(value: str) -> ListWorkspaceRouteRegressionsOutcome:
    if value in LIST_WORKSPACE_ROUTE_REGRESSIONS_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_WORKSPACE_ROUTE_REGRESSIONS_OUTCOME_VALUES!r}")
