from typing import Literal

GetAppRequestExecutionPathsMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

GET_APP_REQUEST_EXECUTION_PATHS_METHOD_VALUES: set[GetAppRequestExecutionPathsMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_get_app_request_execution_paths_method(value: str) -> GetAppRequestExecutionPathsMethod:
    if value in GET_APP_REQUEST_EXECUTION_PATHS_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_REQUEST_EXECUTION_PATHS_METHOD_VALUES!r}")
