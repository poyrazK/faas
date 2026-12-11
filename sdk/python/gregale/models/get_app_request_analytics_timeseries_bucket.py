from typing import Literal

GetAppRequestAnalyticsTimeseriesBucket = Literal["1h", "5m"]

GET_APP_REQUEST_ANALYTICS_TIMESERIES_BUCKET_VALUES: set[GetAppRequestAnalyticsTimeseriesBucket] = {
    "1h",
    "5m",
}


def check_get_app_request_analytics_timeseries_bucket(value: str) -> GetAppRequestAnalyticsTimeseriesBucket:
    if value in GET_APP_REQUEST_ANALYTICS_TIMESERIES_BUCKET_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {GET_APP_REQUEST_ANALYTICS_TIMESERIES_BUCKET_VALUES!r}"
    )
