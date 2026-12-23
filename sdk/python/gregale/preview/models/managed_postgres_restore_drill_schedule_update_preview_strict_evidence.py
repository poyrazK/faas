from typing import Literal

ManagedPostgresRestoreDrillScheduleUpdatePreviewStrictEvidence = Literal[
    "checks_required", "fresh_run_required", "unchanged"
]

MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_UPDATE_PREVIEW_STRICT_EVIDENCE_VALUES: set[
    ManagedPostgresRestoreDrillScheduleUpdatePreviewStrictEvidence
] = {
    "checks_required",
    "fresh_run_required",
    "unchanged",
}


def check_managed_postgres_restore_drill_schedule_update_preview_strict_evidence(
    value: str,
) -> ManagedPostgresRestoreDrillScheduleUpdatePreviewStrictEvidence:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_UPDATE_PREVIEW_STRICT_EVIDENCE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_UPDATE_PREVIEW_STRICT_EVIDENCE_VALUES!r}"
    )
