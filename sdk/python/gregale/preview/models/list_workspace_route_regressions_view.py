from typing import Literal

ListWorkspaceRouteRegressionsView = Literal["history", "open"]

LIST_WORKSPACE_ROUTE_REGRESSIONS_VIEW_VALUES: set[ListWorkspaceRouteRegressionsView] = {
    "history",
    "open",
}


def check_list_workspace_route_regressions_view(value: str) -> ListWorkspaceRouteRegressionsView:
    if value in LIST_WORKSPACE_ROUTE_REGRESSIONS_VIEW_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_WORKSPACE_ROUTE_REGRESSIONS_VIEW_VALUES!r}")
