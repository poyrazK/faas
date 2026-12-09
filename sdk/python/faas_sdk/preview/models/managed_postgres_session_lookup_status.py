from typing import Literal

ManagedPostgresSessionLookupStatus = Literal["found", "gone", "parked", "pid_reused", "unavailable"]

MANAGED_POSTGRES_SESSION_LOOKUP_STATUS_VALUES: set[ManagedPostgresSessionLookupStatus] = {
    "found",
    "gone",
    "parked",
    "pid_reused",
    "unavailable",
}


def check_managed_postgres_session_lookup_status(value: str) -> ManagedPostgresSessionLookupStatus:
    if value in MANAGED_POSTGRES_SESSION_LOOKUP_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_SESSION_LOOKUP_STATUS_VALUES!r}")
