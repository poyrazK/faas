from typing import Literal

AppHealthTriageCode = Literal[
    "failed_release",
    "health_check_failed",
    "health_check_warning",
    "healthy",
    "idle",
    "request_errors",
    "request_evidence_stale",
    "stale",
    "unavailable",
    "unconfirmed",
]

APP_HEALTH_TRIAGE_CODE_VALUES: set[AppHealthTriageCode] = {
    "failed_release",
    "health_check_failed",
    "health_check_warning",
    "healthy",
    "idle",
    "request_errors",
    "request_evidence_stale",
    "stale",
    "unavailable",
    "unconfirmed",
}


def check_app_health_triage_code(value: str) -> AppHealthTriageCode:
    if value in APP_HEALTH_TRIAGE_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_HEALTH_TRIAGE_CODE_VALUES!r}")
