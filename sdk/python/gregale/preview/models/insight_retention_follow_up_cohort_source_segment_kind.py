from typing import Literal

InsightRetentionFollowUpCohortSourceSegmentKind = Literal["missing", "other", "value"]

INSIGHT_RETENTION_FOLLOW_UP_COHORT_SOURCE_SEGMENT_KIND_VALUES: set[InsightRetentionFollowUpCohortSourceSegmentKind] = {
    "missing",
    "other",
    "value",
}


def check_insight_retention_follow_up_cohort_source_segment_kind(
    value: str,
) -> InsightRetentionFollowUpCohortSourceSegmentKind:
    if value in INSIGHT_RETENTION_FOLLOW_UP_COHORT_SOURCE_SEGMENT_KIND_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {INSIGHT_RETENTION_FOLLOW_UP_COHORT_SOURCE_SEGMENT_KIND_VALUES!r}"
    )
