from typing import Literal

InsightTrendSettingsMetric = Literal["cohort_percent", "event_ratio", "events", "units"]

INSIGHT_TREND_SETTINGS_METRIC_VALUES: set[InsightTrendSettingsMetric] = {
    "cohort_percent",
    "event_ratio",
    "events",
    "units",
}


def check_insight_trend_settings_metric(value: str) -> InsightTrendSettingsMetric:
    if value in INSIGHT_TREND_SETTINGS_METRIC_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_TREND_SETTINGS_METRIC_VALUES!r}")
