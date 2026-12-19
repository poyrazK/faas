from typing import Literal

PostgresRestoreSwitchCheckStatus = Literal["failed", "missing", "passed", "pending", "stale", "unavailable"]

POSTGRES_RESTORE_SWITCH_CHECK_STATUS_VALUES: set[PostgresRestoreSwitchCheckStatus] = {
    "failed",
    "missing",
    "passed",
    "pending",
    "stale",
    "unavailable",
}


def check_postgres_restore_switch_check_status(value: str) -> PostgresRestoreSwitchCheckStatus:
    if value in POSTGRES_RESTORE_SWITCH_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_RESTORE_SWITCH_CHECK_STATUS_VALUES!r}")
