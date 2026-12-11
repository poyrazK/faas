from typing import Literal

ExportAppDebugRequestsMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

EXPORT_APP_DEBUG_REQUESTS_METHOD_VALUES: set[ExportAppDebugRequestsMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_export_app_debug_requests_method(value: str) -> ExportAppDebugRequestsMethod:
    if value in EXPORT_APP_DEBUG_REQUESTS_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EXPORT_APP_DEBUG_REQUESTS_METHOD_VALUES!r}")
