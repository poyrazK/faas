from typing import Literal

GetAppRequestAnalyticsCompare = Literal["previous"]

GET_APP_REQUEST_ANALYTICS_COMPARE_VALUES: set[GetAppRequestAnalyticsCompare] = {
    "previous",
}


def check_get_app_request_analytics_compare(value: str) -> GetAppRequestAnalyticsCompare:
    if value in GET_APP_REQUEST_ANALYTICS_COMPARE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_REQUEST_ANALYTICS_COMPARE_VALUES!r}")
