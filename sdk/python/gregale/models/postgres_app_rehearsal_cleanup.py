from typing import Literal

PostgresAppRehearsalCleanup = Literal["complete", "pending"]

POSTGRES_APP_REHEARSAL_CLEANUP_VALUES: set[PostgresAppRehearsalCleanup] = {
    "complete",
    "pending",
}


def check_postgres_app_rehearsal_cleanup(value: str) -> PostgresAppRehearsalCleanup:
    if value in POSTGRES_APP_REHEARSAL_CLEANUP_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_APP_REHEARSAL_CLEANUP_VALUES!r}")
