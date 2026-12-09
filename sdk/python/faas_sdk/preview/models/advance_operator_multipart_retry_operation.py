from typing import Literal

AdvanceOperatorMultipartRetryOperation = Literal["aborting", "completing", "completing_conditional", "initiating"]

ADVANCE_OPERATOR_MULTIPART_RETRY_OPERATION_VALUES: set[AdvanceOperatorMultipartRetryOperation] = {
    "aborting",
    "completing",
    "completing_conditional",
    "initiating",
}


def check_advance_operator_multipart_retry_operation(value: str) -> AdvanceOperatorMultipartRetryOperation:
    if value in ADVANCE_OPERATOR_MULTIPART_RETRY_OPERATION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ADVANCE_OPERATOR_MULTIPART_RETRY_OPERATION_VALUES!r}"
    )
