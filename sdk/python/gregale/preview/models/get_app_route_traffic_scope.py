from typing import Literal

GetAppRouteTrafficScope = Literal["default"]

GET_APP_ROUTE_TRAFFIC_SCOPE_VALUES: set[GetAppRouteTrafficScope] = {
    "default",
}


def check_get_app_route_traffic_scope(value: str) -> GetAppRouteTrafficScope:
    if value in GET_APP_ROUTE_TRAFFIC_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_ROUTE_TRAFFIC_SCOPE_VALUES!r}")
