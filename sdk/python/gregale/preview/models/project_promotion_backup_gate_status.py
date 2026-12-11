from typing import Literal

ProjectPromotionBackupGateStatus = Literal["blocked", "unavailable"]

PROJECT_PROMOTION_BACKUP_GATE_STATUS_VALUES: set[ProjectPromotionBackupGateStatus] = {
    "blocked",
    "unavailable",
}


def check_project_promotion_backup_gate_status(value: str) -> ProjectPromotionBackupGateStatus:
    if value in PROJECT_PROMOTION_BACKUP_GATE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_BACKUP_GATE_STATUS_VALUES!r}")
