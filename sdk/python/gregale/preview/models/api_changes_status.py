from typing import Literal

APIChangesStatus = Literal[
    "breaking", "clear", "first_release", "incomplete", "no_baseline", "no_document", "not_checked", "unavailable"
]

API_CHANGES_STATUS_VALUES: set[APIChangesStatus] = {
    "breaking",
    "clear",
    "first_release",
    "incomplete",
    "no_baseline",
    "no_document",
    "not_checked",
    "unavailable",
}


def check_api_changes_status(value: str) -> APIChangesStatus:
    if value in API_CHANGES_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {API_CHANGES_STATUS_VALUES!r}")
