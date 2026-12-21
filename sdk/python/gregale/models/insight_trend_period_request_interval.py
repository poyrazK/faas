from typing import Literal

InsightTrendPeriodRequestInterval = Literal["day", "week"]

INSIGHT_TREND_PERIOD_REQUEST_INTERVAL_VALUES: set[InsightTrendPeriodRequestInterval] = {
    "day",
    "week",
}


def check_insight_trend_period_request_interval(value: str) -> InsightTrendPeriodRequestInterval:
    if value in INSIGHT_TREND_PERIOD_REQUEST_INTERVAL_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_TREND_PERIOD_REQUEST_INTERVAL_VALUES!r}")
