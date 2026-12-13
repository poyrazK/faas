from typing import Literal

JobRunInputListingErrorCode = Literal[
    "input_listing_failed", "job_prefix_too_large", "job_prefix_too_many_tasks", "job_prefix_unavailable"
]

JOB_RUN_INPUT_LISTING_ERROR_CODE_VALUES: set[JobRunInputListingErrorCode] = {
    "input_listing_failed",
    "job_prefix_too_large",
    "job_prefix_too_many_tasks",
    "job_prefix_unavailable",
}


def check_job_run_input_listing_error_code(value: str) -> JobRunInputListingErrorCode:
    if value in JOB_RUN_INPUT_LISTING_ERROR_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {JOB_RUN_INPUT_LISTING_ERROR_CODE_VALUES!r}")
