from typing import Literal

ProjectPromotionBackupReceiptStatus = Literal["not_applicable", "ready"]

PROJECT_PROMOTION_BACKUP_RECEIPT_STATUS_VALUES: set[ProjectPromotionBackupReceiptStatus] = {
    "not_applicable",
    "ready",
}


def check_project_promotion_backup_receipt_status(value: str) -> ProjectPromotionBackupReceiptStatus:
    if value in PROJECT_PROMOTION_BACKUP_RECEIPT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_BACKUP_RECEIPT_STATUS_VALUES!r}")
