from typing import Literal

GetAppRouteReleaseReviewWindowScope = Literal["default"]

GET_APP_ROUTE_RELEASE_REVIEW_WINDOW_SCOPE_VALUES: set[GetAppRouteReleaseReviewWindowScope] = {
    "default",
}


def check_get_app_route_release_review_window_scope(value: str) -> GetAppRouteReleaseReviewWindowScope:
    if value in GET_APP_ROUTE_RELEASE_REVIEW_WINDOW_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_ROUTE_RELEASE_REVIEW_WINDOW_SCOPE_VALUES!r}")
