from typing import Literal

ManagedPostgresRestoreVerificationStatus = Literal["no_evidence", "unknown", "verified"]

MANAGED_POSTGRES_RESTORE_VERIFICATION_STATUS_VALUES: set[ManagedPostgresRestoreVerificationStatus] = {
    "no_evidence",
    "unknown",
    "verified",
}


def check_managed_postgres_restore_verification_status(value: str) -> ManagedPostgresRestoreVerificationStatus:
    if value in MANAGED_POSTGRES_RESTORE_VERIFICATION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_VERIFICATION_STATUS_VALUES!r}"
    )
