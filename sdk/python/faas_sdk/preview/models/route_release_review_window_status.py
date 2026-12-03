from typing import Literal

RouteReleaseReviewWindowStatus = Literal[
    "ambiguous_baseline",
    "budgets_unconfigured",
    "insufficient_shared_minutes",
    "missing_baseline",
    "open_window",
    "ready",
    "window_unavailable",
]

ROUTE_RELEASE_REVIEW_WINDOW_STATUS_VALUES: set[RouteReleaseReviewWindowStatus] = {
    "ambiguous_baseline",
    "budgets_unconfigured",
    "insufficient_shared_minutes",
    "missing_baseline",
    "open_window",
    "ready",
    "window_unavailable",
}


def check_route_release_review_window_status(value: str) -> RouteReleaseReviewWindowStatus:
    if value in ROUTE_RELEASE_REVIEW_WINDOW_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_RELEASE_REVIEW_WINDOW_STATUS_VALUES!r}")
