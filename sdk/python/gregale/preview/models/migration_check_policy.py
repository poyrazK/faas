from typing import Literal

MigrationCheckPolicy = Literal["block", "warn"]

MIGRATION_CHECK_POLICY_VALUES: set[MigrationCheckPolicy] = {
    "block",
    "warn",
}


def check_migration_check_policy(value: str) -> MigrationCheckPolicy:
    if value in MIGRATION_CHECK_POLICY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MIGRATION_CHECK_POLICY_VALUES!r}")
