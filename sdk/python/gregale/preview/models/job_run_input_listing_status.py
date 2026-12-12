from typing import Literal

JobRunInputListingStatus = Literal["cancelled", "empty", "failed", "listed", "listing"]

JOB_RUN_INPUT_LISTING_STATUS_VALUES: set[JobRunInputListingStatus] = {
    "cancelled",
    "empty",
    "failed",
    "listed",
    "listing",
}


def check_job_run_input_listing_status(value: str) -> JobRunInputListingStatus:
    if value in JOB_RUN_INPUT_LISTING_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {JOB_RUN_INPUT_LISTING_STATUS_VALUES!r}")
