from typing import Literal

InsightTrendComparisonRequestInterval = Literal["day", "week"]

INSIGHT_TREND_COMPARISON_REQUEST_INTERVAL_VALUES: set[InsightTrendComparisonRequestInterval] = {
    "day",
    "week",
}


def check_insight_trend_comparison_request_interval(value: str) -> InsightTrendComparisonRequestInterval:
    if value in INSIGHT_TREND_COMPARISON_REQUEST_INTERVAL_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_TREND_COMPARISON_REQUEST_INTERVAL_VALUES!r}")
