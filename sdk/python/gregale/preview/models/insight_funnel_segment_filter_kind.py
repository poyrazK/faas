from typing import Literal

InsightFunnelSegmentFilterKind = Literal["missing", "other", "value"]

INSIGHT_FUNNEL_SEGMENT_FILTER_KIND_VALUES: set[InsightFunnelSegmentFilterKind] = {
    "missing",
    "other",
    "value",
}


def check_insight_funnel_segment_filter_kind(value: str) -> InsightFunnelSegmentFilterKind:
    if value in INSIGHT_FUNNEL_SEGMENT_FILTER_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_FUNNEL_SEGMENT_FILTER_KIND_VALUES!r}")
