from typing import Literal

PostgresRestoreSwitchProbeStatus = Literal["failed", "passed", "pending", "stale", "unavailable"]

POSTGRES_RESTORE_SWITCH_PROBE_STATUS_VALUES: set[PostgresRestoreSwitchProbeStatus] = {
    "failed",
    "passed",
    "pending",
    "stale",
    "unavailable",
}


def check_postgres_restore_switch_probe_status(value: str) -> PostgresRestoreSwitchProbeStatus:
    if value in POSTGRES_RESTORE_SWITCH_PROBE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_RESTORE_SWITCH_PROBE_STATUS_VALUES!r}")
