from typing import Literal

PostgresDatabaseTaskStatus = Literal["cancelled", "failed", "queued", "running", "starting", "succeeded", "timed_out"]

POSTGRES_DATABASE_TASK_STATUS_VALUES: set[PostgresDatabaseTaskStatus] = {
    "cancelled",
    "failed",
    "queued",
    "running",
    "starting",
    "succeeded",
    "timed_out",
}


def check_postgres_database_task_status(value: str) -> PostgresDatabaseTaskStatus:
    if value in POSTGRES_DATABASE_TASK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_DATABASE_TASK_STATUS_VALUES!r}")
