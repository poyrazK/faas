from typing import Literal

PostgresAppRehearsalCheckStatus = Literal["failed", "missing", "passed", "pending", "stale", "unknown"]

POSTGRES_APP_REHEARSAL_CHECK_STATUS_VALUES: set[PostgresAppRehearsalCheckStatus] = {
    "failed",
    "missing",
    "passed",
    "pending",
    "stale",
    "unknown",
}


def check_postgres_app_rehearsal_check_status(value: str) -> PostgresAppRehearsalCheckStatus:
    if value in POSTGRES_APP_REHEARSAL_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_APP_REHEARSAL_CHECK_STATUS_VALUES!r}")
