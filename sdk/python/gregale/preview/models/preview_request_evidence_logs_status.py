from typing import Literal

PreviewRequestEvidenceLogsStatus = Literal["available", "empty", "unavailable"]

PREVIEW_REQUEST_EVIDENCE_LOGS_STATUS_VALUES: set[PreviewRequestEvidenceLogsStatus] = {
    "available",
    "empty",
    "unavailable",
}


def check_preview_request_evidence_logs_status(value: str) -> PreviewRequestEvidenceLogsStatus:
    if value in PREVIEW_REQUEST_EVIDENCE_LOGS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_REQUEST_EVIDENCE_LOGS_STATUS_VALUES!r}")
