from typing import Literal

ObjectLifecycleProtectionDeferralReason = Literal["event_hold", "legal_hold", "retention"]

OBJECT_LIFECYCLE_PROTECTION_DEFERRAL_REASON_VALUES: set[ObjectLifecycleProtectionDeferralReason] = {
    "event_hold",
    "legal_hold",
    "retention",
}


def check_object_lifecycle_protection_deferral_reason(value: str) -> ObjectLifecycleProtectionDeferralReason:
    if value in OBJECT_LIFECYCLE_PROTECTION_DEFERRAL_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_PROTECTION_DEFERRAL_REASON_VALUES!r}"
    )
