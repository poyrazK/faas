from typing import Literal

AnalyticsExportEventSource = Literal["app", "browser", "request", "server"]

ANALYTICS_EXPORT_EVENT_SOURCE_VALUES: set[AnalyticsExportEventSource] = {
    "app",
    "browser",
    "request",
    "server",
}


def check_analytics_export_event_source(value: str) -> AnalyticsExportEventSource:
    if value in ANALYTICS_EXPORT_EVENT_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ANALYTICS_EXPORT_EVENT_SOURCE_VALUES!r}")
