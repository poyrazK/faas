from typing import Literal

ManagedPostgresRestoreDrillCheckCode = Literal[
    "restore_drill_evidence_missing",
    "restore_drill_evidence_stale",
    "restore_drill_evidence_unavailable",
    "restore_drill_failed",
    "restore_drill_fresh",
    "restore_drill_pending",
]

MANAGED_POSTGRES_RESTORE_DRILL_CHECK_CODE_VALUES: set[ManagedPostgresRestoreDrillCheckCode] = {
    "restore_drill_evidence_missing",
    "restore_drill_evidence_stale",
    "restore_drill_evidence_unavailable",
    "restore_drill_failed",
    "restore_drill_fresh",
    "restore_drill_pending",
}


def check_managed_postgres_restore_drill_check_code(value: str) -> ManagedPostgresRestoreDrillCheckCode:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_CHECK_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_CHECK_CODE_VALUES!r}")
