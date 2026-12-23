from typing import Literal

PostgresRestoreSwitchCheckCurrentTarget = Literal["changed", "matched", "not_checked", "unavailable"]

POSTGRES_RESTORE_SWITCH_CHECK_CURRENT_TARGET_VALUES: set[PostgresRestoreSwitchCheckCurrentTarget] = {
    "changed",
    "matched",
    "not_checked",
    "unavailable",
}


def check_postgres_restore_switch_check_current_target(value: str) -> PostgresRestoreSwitchCheckCurrentTarget:
    if value in POSTGRES_RESTORE_SWITCH_CHECK_CURRENT_TARGET_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_RESTORE_SWITCH_CHECK_CURRENT_TARGET_VALUES!r}"
    )
