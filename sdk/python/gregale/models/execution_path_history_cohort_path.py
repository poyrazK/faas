from typing import Literal

ExecutionPathHistoryCohortPath = Literal["fresh_boot", "snapshot_restore", "unknown", "warm"]

EXECUTION_PATH_HISTORY_COHORT_PATH_VALUES: set[ExecutionPathHistoryCohortPath] = {
    "fresh_boot",
    "snapshot_restore",
    "unknown",
    "warm",
}


def check_execution_path_history_cohort_path(value: str) -> ExecutionPathHistoryCohortPath:
    if value in EXECUTION_PATH_HISTORY_COHORT_PATH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EXECUTION_PATH_HISTORY_COHORT_PATH_VALUES!r}")
