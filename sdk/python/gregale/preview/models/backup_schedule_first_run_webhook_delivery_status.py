from typing import Literal

BackupScheduleFirstRunWebhookDeliveryStatus = Literal[
    "dead", "failed", "in_flight", "pending", "queued", "skipped", "succeeded", "unavailable", "waiting"
]

BACKUP_SCHEDULE_FIRST_RUN_WEBHOOK_DELIVERY_STATUS_VALUES: set[BackupScheduleFirstRunWebhookDeliveryStatus] = {
    "dead",
    "failed",
    "in_flight",
    "pending",
    "queued",
    "skipped",
    "succeeded",
    "unavailable",
    "waiting",
}


def check_backup_schedule_first_run_webhook_delivery_status(value: str) -> BackupScheduleFirstRunWebhookDeliveryStatus:
    if value in BACKUP_SCHEDULE_FIRST_RUN_WEBHOOK_DELIVERY_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_FIRST_RUN_WEBHOOK_DELIVERY_STATUS_VALUES!r}"
    )
