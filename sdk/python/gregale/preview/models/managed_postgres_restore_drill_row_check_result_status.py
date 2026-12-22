from typing import Literal

ManagedPostgresRestoreDrillRowCheckResultStatus = Literal["error", "failed", "not_run", "passed", "pending"]

MANAGED_POSTGRES_RESTORE_DRILL_ROW_CHECK_RESULT_STATUS_VALUES: set[ManagedPostgresRestoreDrillRowCheckResultStatus] = {
    "error",
    "failed",
    "not_run",
    "passed",
    "pending",
}


def check_managed_postgres_restore_drill_row_check_result_status(
    value: str,
) -> ManagedPostgresRestoreDrillRowCheckResultStatus:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_ROW_CHECK_RESULT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_ROW_CHECK_RESULT_STATUS_VALUES!r}"
    )
