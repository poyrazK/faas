from typing import Literal

ProjectBackupScheduleChangeReceiptStatus = Literal["applied"]

PROJECT_BACKUP_SCHEDULE_CHANGE_RECEIPT_STATUS_VALUES: set[ProjectBackupScheduleChangeReceiptStatus] = {
    "applied",
}


def check_project_backup_schedule_change_receipt_status(value: str) -> ProjectBackupScheduleChangeReceiptStatus:
    if value in PROJECT_BACKUP_SCHEDULE_CHANGE_RECEIPT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_CHANGE_RECEIPT_STATUS_VALUES!r}"
    )
