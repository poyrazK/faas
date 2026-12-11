from typing import Literal

GetOrgSecretRotationReportStatus = Literal["due_soon", "ok", "overdue"]

GET_ORG_SECRET_ROTATION_REPORT_STATUS_VALUES: set[GetOrgSecretRotationReportStatus] = {
    "due_soon",
    "ok",
    "overdue",
}


def check_get_org_secret_rotation_report_status(value: str) -> GetOrgSecretRotationReportStatus:
    if value in GET_ORG_SECRET_ROTATION_REPORT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_ORG_SECRET_ROTATION_REPORT_STATUS_VALUES!r}")
