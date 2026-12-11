from typing import Literal

GetAppRouteReleaseReviewScope = Literal["default"]

GET_APP_ROUTE_RELEASE_REVIEW_SCOPE_VALUES: set[GetAppRouteReleaseReviewScope] = {
    "default",
}


def check_get_app_route_release_review_scope(value: str) -> GetAppRouteReleaseReviewScope:
    if value in GET_APP_ROUTE_RELEASE_REVIEW_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_ROUTE_RELEASE_REVIEW_SCOPE_VALUES!r}")
