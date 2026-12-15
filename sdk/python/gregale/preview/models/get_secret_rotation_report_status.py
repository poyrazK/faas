from typing import Literal

GetSecretRotationReportStatus = Literal["due_soon", "ok", "overdue"]

GET_SECRET_ROTATION_REPORT_STATUS_VALUES: set[GetSecretRotationReportStatus] = {
    "due_soon",
    "ok",
    "overdue",
}


def check_get_secret_rotation_report_status(value: str) -> GetSecretRotationReportStatus:
    if value in GET_SECRET_ROTATION_REPORT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_SECRET_ROTATION_REPORT_STATUS_VALUES!r}")
