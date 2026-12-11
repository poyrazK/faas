from typing import Literal

GetAppExecutionPathHistoryMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

GET_APP_EXECUTION_PATH_HISTORY_METHOD_VALUES: set[GetAppExecutionPathHistoryMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_get_app_execution_path_history_method(value: str) -> GetAppExecutionPathHistoryMethod:
    if value in GET_APP_EXECUTION_PATH_HISTORY_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_EXECUTION_PATH_HISTORY_METHOD_VALUES!r}")
