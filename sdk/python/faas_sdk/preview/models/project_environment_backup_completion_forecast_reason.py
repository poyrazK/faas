from typing import Literal

ProjectEnvironmentBackupCompletionForecastReason = Literal[
    "completion_at_or_after_expiry",
    "completion_before_expiry",
    "completion_may_miss_expiry",
    "history_unavailable",
    "insufficient_history",
    "manual_verification",
    "scheduled_start_uncertain",
]

PROJECT_ENVIRONMENT_BACKUP_COMPLETION_FORECAST_REASON_VALUES: set[ProjectEnvironmentBackupCompletionForecastReason] = {
    "completion_at_or_after_expiry",
    "completion_before_expiry",
    "completion_may_miss_expiry",
    "history_unavailable",
    "insufficient_history",
    "manual_verification",
    "scheduled_start_uncertain",
}


def check_project_environment_backup_completion_forecast_reason(
    value: str,
) -> ProjectEnvironmentBackupCompletionForecastReason:
    if value in PROJECT_ENVIRONMENT_BACKUP_COMPLETION_FORECAST_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_COMPLETION_FORECAST_REASON_VALUES!r}"
    )
