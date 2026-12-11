from typing import Literal

AnalyticsExportDestinationKind = Literal["bucket", "webhook"]

ANALYTICS_EXPORT_DESTINATION_KIND_VALUES: set[AnalyticsExportDestinationKind] = {
    "bucket",
    "webhook",
}


def check_analytics_export_destination_kind(value: str) -> AnalyticsExportDestinationKind:
    if value in ANALYTICS_EXPORT_DESTINATION_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ANALYTICS_EXPORT_DESTINATION_KIND_VALUES!r}")
