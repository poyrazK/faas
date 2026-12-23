from typing import Literal

ManagedPostgresRestoreDrillRowCheckKind = Literal["row_absent", "row_exists"]

MANAGED_POSTGRES_RESTORE_DRILL_ROW_CHECK_KIND_VALUES: set[ManagedPostgresRestoreDrillRowCheckKind] = {
    "row_absent",
    "row_exists",
}


def check_managed_postgres_restore_drill_row_check_kind(value: str) -> ManagedPostgresRestoreDrillRowCheckKind:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_ROW_CHECK_KIND_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_ROW_CHECK_KIND_VALUES!r}"
    )
