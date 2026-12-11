from typing import Literal

GetAppRouteTrafficCompare = Literal["previous"]

GET_APP_ROUTE_TRAFFIC_COMPARE_VALUES: set[GetAppRouteTrafficCompare] = {
    "previous",
}


def check_get_app_route_traffic_compare(value: str) -> GetAppRouteTrafficCompare:
    if value in GET_APP_ROUTE_TRAFFIC_COMPARE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_ROUTE_TRAFFIC_COMPARE_VALUES!r}")
