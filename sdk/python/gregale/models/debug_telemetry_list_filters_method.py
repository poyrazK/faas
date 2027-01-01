from typing import Literal

DebugTelemetryListFiltersMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

DEBUG_TELEMETRY_LIST_FILTERS_METHOD_VALUES: set[DebugTelemetryListFiltersMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_debug_telemetry_list_filters_method(value: str) -> DebugTelemetryListFiltersMethod:
    if value in DEBUG_TELEMETRY_LIST_FILTERS_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_TELEMETRY_LIST_FILTERS_METHOD_VALUES!r}")
