from typing import Literal

ListAppRouteReleaseReviewsScope = Literal["default"]

LIST_APP_ROUTE_RELEASE_REVIEWS_SCOPE_VALUES: set[ListAppRouteReleaseReviewsScope] = {
    "default",
}


def check_list_app_route_release_reviews_scope(value: str) -> ListAppRouteReleaseReviewsScope:
    if value in LIST_APP_ROUTE_RELEASE_REVIEWS_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_APP_ROUTE_RELEASE_REVIEWS_SCOPE_VALUES!r}")
