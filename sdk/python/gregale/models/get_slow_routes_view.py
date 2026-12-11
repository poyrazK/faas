from typing import Literal

GetSlowRoutesView = Literal["recent", "regression_impact"]

GET_SLOW_ROUTES_VIEW_VALUES: set[GetSlowRoutesView] = {
    "recent",
    "regression_impact",
}


def check_get_slow_routes_view(value: str) -> GetSlowRoutesView:
    if value in GET_SLOW_ROUTES_VIEW_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_SLOW_ROUTES_VIEW_VALUES!r}")
