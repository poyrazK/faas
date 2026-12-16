from typing import Literal

ManagedPostgresRestoreVerificationTargetState = Literal[
    "deleted", "deleting", "failed", "provisioning", "ready", "updating"
]

MANAGED_POSTGRES_RESTORE_VERIFICATION_TARGET_STATE_VALUES: set[ManagedPostgresRestoreVerificationTargetState] = {
    "deleted",
    "deleting",
    "failed",
    "provisioning",
    "ready",
    "updating",
}


def check_managed_postgres_restore_verification_target_state(
    value: str,
) -> ManagedPostgresRestoreVerificationTargetState:
    if value in MANAGED_POSTGRES_RESTORE_VERIFICATION_TARGET_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_VERIFICATION_TARGET_STATE_VALUES!r}"
    )
