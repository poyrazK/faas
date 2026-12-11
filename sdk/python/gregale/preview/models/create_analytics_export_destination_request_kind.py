from typing import Literal

CreateAnalyticsExportDestinationRequestKind = Literal["bucket", "webhook"]

CREATE_ANALYTICS_EXPORT_DESTINATION_REQUEST_KIND_VALUES: set[CreateAnalyticsExportDestinationRequestKind] = {
    "bucket",
    "webhook",
}


def check_create_analytics_export_destination_request_kind(value: str) -> CreateAnalyticsExportDestinationRequestKind:
    if value in CREATE_ANALYTICS_EXPORT_DESTINATION_REQUEST_KIND_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_ANALYTICS_EXPORT_DESTINATION_REQUEST_KIND_VALUES!r}"
    )
