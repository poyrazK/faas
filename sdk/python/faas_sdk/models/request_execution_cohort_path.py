from typing import Literal

RequestExecutionCohortPath = Literal["fresh_boot", "snapshot_restore", "unknown", "warm"]

REQUEST_EXECUTION_COHORT_PATH_VALUES: set[RequestExecutionCohortPath] = {
    "fresh_boot",
    "snapshot_restore",
    "unknown",
    "warm",
}


def check_request_execution_cohort_path(value: str) -> RequestExecutionCohortPath:
    if value in REQUEST_EXECUTION_COHORT_PATH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {REQUEST_EXECUTION_COHORT_PATH_VALUES!r}")
