from typing import Literal

AnalyticsReleaseReviewRequestKind = Literal["funnel", "retention"]

ANALYTICS_RELEASE_REVIEW_REQUEST_KIND_VALUES: set[AnalyticsReleaseReviewRequestKind] = {
    "funnel",
    "retention",
}


def check_analytics_release_review_request_kind(value: str) -> AnalyticsReleaseReviewRequestKind:
    if value in ANALYTICS_RELEASE_REVIEW_REQUEST_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ANALYTICS_RELEASE_REVIEW_REQUEST_KIND_VALUES!r}")
