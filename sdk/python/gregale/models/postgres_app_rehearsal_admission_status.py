from typing import Literal

PostgresAppRehearsalAdmissionStatus = Literal["blocked", "requires_approval", "unknown"]

POSTGRES_APP_REHEARSAL_ADMISSION_STATUS_VALUES: set[PostgresAppRehearsalAdmissionStatus] = {
    "blocked",
    "requires_approval",
    "unknown",
}


def check_postgres_app_rehearsal_admission_status(value: str) -> PostgresAppRehearsalAdmissionStatus:
    if value in POSTGRES_APP_REHEARSAL_ADMISSION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_APP_REHEARSAL_ADMISSION_STATUS_VALUES!r}")
