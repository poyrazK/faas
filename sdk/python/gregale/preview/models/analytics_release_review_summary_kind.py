from typing import Literal

AnalyticsReleaseReviewSummaryKind = Literal[
    "funnel", "funnel_deployment_comparison", "funnel_release_comparison", "retention"
]

ANALYTICS_RELEASE_REVIEW_SUMMARY_KIND_VALUES: set[AnalyticsReleaseReviewSummaryKind] = {
    "funnel",
    "funnel_deployment_comparison",
    "funnel_release_comparison",
    "retention",
}


def check_analytics_release_review_summary_kind(value: str) -> AnalyticsReleaseReviewSummaryKind:
    if value in ANALYTICS_RELEASE_REVIEW_SUMMARY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ANALYTICS_RELEASE_REVIEW_SUMMARY_KIND_VALUES!r}")
