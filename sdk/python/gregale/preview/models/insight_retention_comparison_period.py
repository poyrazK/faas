from typing import Literal

InsightRetentionComparisonPeriod = Literal["day", "week"]

INSIGHT_RETENTION_COMPARISON_PERIOD_VALUES: set[InsightRetentionComparisonPeriod] = {
    "day",
    "week",
}


def check_insight_retention_comparison_period(value: str) -> InsightRetentionComparisonPeriod:
    if value in INSIGHT_RETENTION_COMPARISON_PERIOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_RETENTION_COMPARISON_PERIOD_VALUES!r}")
