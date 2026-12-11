from typing import Literal

GetAppRouteReleasesScope = Literal["default"]

GET_APP_ROUTE_RELEASES_SCOPE_VALUES: set[GetAppRouteReleasesScope] = {
    "default",
}


def check_get_app_route_releases_scope(value: str) -> GetAppRouteReleasesScope:
    if value in GET_APP_ROUTE_RELEASES_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_ROUTE_RELEASES_SCOPE_VALUES!r}")
