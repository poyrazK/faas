from typing import Literal

MigrationCheckStatus = Literal[
    "clear", "first_release", "no_baseline", "no_migrations", "not_checked", "risky", "unavailable"
]

MIGRATION_CHECK_STATUS_VALUES: set[MigrationCheckStatus] = {
    "clear",
    "first_release",
    "no_baseline",
    "no_migrations",
    "not_checked",
    "risky",
    "unavailable",
}


def check_migration_check_status(value: str) -> MigrationCheckStatus:
    if value in MIGRATION_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MIGRATION_CHECK_STATUS_VALUES!r}")
