from typing import Literal

ReleaseDiffDatabaseRunStatus = Literal[
    "cancelled",
    "failed",
    "not_configured",
    "not_run",
    "pending",
    "queued",
    "restoring",
    "running",
    "succeeded",
    "timed_out",
    "unavailable",
]

RELEASE_DIFF_DATABASE_RUN_STATUS_VALUES: set[ReleaseDiffDatabaseRunStatus] = {
    "cancelled",
    "failed",
    "not_configured",
    "not_run",
    "pending",
    "queued",
    "restoring",
    "running",
    "succeeded",
    "timed_out",
    "unavailable",
}


def check_release_diff_database_run_status(value: str) -> ReleaseDiffDatabaseRunStatus:
    if value in RELEASE_DIFF_DATABASE_RUN_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_DATABASE_RUN_STATUS_VALUES!r}")
