from typing import Literal

ReleaseCauseStatus = Literal["first_release", "likely", "no_code_change", "no_failure", "unavailable", "unclear"]

RELEASE_CAUSE_STATUS_VALUES: set[ReleaseCauseStatus] = {
    "first_release",
    "likely",
    "no_code_change",
    "no_failure",
    "unavailable",
    "unclear",
}


def check_release_cause_status(value: str) -> ReleaseCauseStatus:
    if value in RELEASE_CAUSE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_CAUSE_STATUS_VALUES!r}")
