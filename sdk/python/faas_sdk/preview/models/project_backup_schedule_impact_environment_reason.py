from typing import Literal

ProjectBackupScheduleImpactEnvironmentReason = Literal[
    "backup_policy_disabled",
    "completion_at_or_after_expiry",
    "completion_before_expiry",
    "completion_may_miss_expiry",
    "history_unavailable",
    "insufficient_history",
    "manual_verification",
    "proposed_start_at_or_after_expiry",
    "scheduled_start_uncertain",
    "verified_backup_unavailable",
]

PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_REASON_VALUES: set[ProjectBackupScheduleImpactEnvironmentReason] = {
    "backup_policy_disabled",
    "completion_at_or_after_expiry",
    "completion_before_expiry",
    "completion_may_miss_expiry",
    "history_unavailable",
    "insufficient_history",
    "manual_verification",
    "proposed_start_at_or_after_expiry",
    "scheduled_start_uncertain",
    "verified_backup_unavailable",
}


def check_project_backup_schedule_impact_environment_reason(value: str) -> ProjectBackupScheduleImpactEnvironmentReason:
    if value in PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_REASON_VALUES!r}"
    )
