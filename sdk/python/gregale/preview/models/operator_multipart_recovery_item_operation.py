from typing import Literal

OperatorMultipartRecoveryItemOperation = Literal["aborting", "completing", "completing_conditional", "initiating"]

OPERATOR_MULTIPART_RECOVERY_ITEM_OPERATION_VALUES: set[OperatorMultipartRecoveryItemOperation] = {
    "aborting",
    "completing",
    "completing_conditional",
    "initiating",
}


def check_operator_multipart_recovery_item_operation(value: str) -> OperatorMultipartRecoveryItemOperation:
    if value in OPERATOR_MULTIPART_RECOVERY_ITEM_OPERATION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OPERATOR_MULTIPART_RECOVERY_ITEM_OPERATION_VALUES!r}"
    )
