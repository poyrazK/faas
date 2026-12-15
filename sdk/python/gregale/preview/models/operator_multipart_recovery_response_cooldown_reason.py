from typing import Literal

OperatorMultipartRecoveryResponseCooldownReason = Literal["provider_throttled"]

OPERATOR_MULTIPART_RECOVERY_RESPONSE_COOLDOWN_REASON_VALUES: set[OperatorMultipartRecoveryResponseCooldownReason] = {
    "provider_throttled",
}


def check_operator_multipart_recovery_response_cooldown_reason(
    value: str,
) -> OperatorMultipartRecoveryResponseCooldownReason:
    if value in OPERATOR_MULTIPART_RECOVERY_RESPONSE_COOLDOWN_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OPERATOR_MULTIPART_RECOVERY_RESPONSE_COOLDOWN_REASON_VALUES!r}"
    )
