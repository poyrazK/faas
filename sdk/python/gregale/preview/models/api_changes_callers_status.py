from typing import Literal

APIChangesCallersStatus = Literal["known", "not_on_plan", "unavailable"]

API_CHANGES_CALLERS_STATUS_VALUES: set[APIChangesCallersStatus] = {
    "known",
    "not_on_plan",
    "unavailable",
}


def check_api_changes_callers_status(value: str) -> APIChangesCallersStatus:
    if value in API_CHANGES_CALLERS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {API_CHANGES_CALLERS_STATUS_VALUES!r}")
