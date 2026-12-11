from typing import Literal

PreviewConfigurationReportStatus = Literal["blocked", "provisioning", "ready", "unknown"]

PREVIEW_CONFIGURATION_REPORT_STATUS_VALUES: set[PreviewConfigurationReportStatus] = {
    "blocked",
    "provisioning",
    "ready",
    "unknown",
}


def check_preview_configuration_report_status(value: str) -> PreviewConfigurationReportStatus:
    if value in PREVIEW_CONFIGURATION_REPORT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_CONFIGURATION_REPORT_STATUS_VALUES!r}")
