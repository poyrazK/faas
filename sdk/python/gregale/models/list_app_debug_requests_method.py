from typing import Literal

ListAppDebugRequestsMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

LIST_APP_DEBUG_REQUESTS_METHOD_VALUES: set[ListAppDebugRequestsMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_list_app_debug_requests_method(value: str) -> ListAppDebugRequestsMethod:
    if value in LIST_APP_DEBUG_REQUESTS_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_APP_DEBUG_REQUESTS_METHOD_VALUES!r}")
