from typing import Literal

RouteReleaseReviewReason = Literal["baseline_unavailable", "budgets_unconfigured"]

ROUTE_RELEASE_REVIEW_REASON_VALUES: set[RouteReleaseReviewReason] = {
    "baseline_unavailable",
    "budgets_unconfigured",
}


def check_route_release_review_reason(value: str) -> RouteReleaseReviewReason:
    if value in ROUTE_RELEASE_REVIEW_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_RELEASE_REVIEW_REASON_VALUES!r}")
