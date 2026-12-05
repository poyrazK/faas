from typing import Literal

SaveAppRouteReleaseReviewScope = Literal["default"]

SAVE_APP_ROUTE_RELEASE_REVIEW_SCOPE_VALUES: set[SaveAppRouteReleaseReviewScope] = {
    "default",
}


def check_save_app_route_release_review_scope(value: str) -> SaveAppRouteReleaseReviewScope:
    if value in SAVE_APP_ROUTE_RELEASE_REVIEW_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SAVE_APP_ROUTE_RELEASE_REVIEW_SCOPE_VALUES!r}")
