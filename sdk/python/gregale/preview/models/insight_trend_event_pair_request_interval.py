from typing import Literal

InsightTrendEventPairRequestInterval = Literal["day", "week"]

INSIGHT_TREND_EVENT_PAIR_REQUEST_INTERVAL_VALUES: set[InsightTrendEventPairRequestInterval] = {
    "day",
    "week",
}


def check_insight_trend_event_pair_request_interval(value: str) -> InsightTrendEventPairRequestInterval:
    if value in INSIGHT_TREND_EVENT_PAIR_REQUEST_INTERVAL_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_TREND_EVENT_PAIR_REQUEST_INTERVAL_VALUES!r}")
