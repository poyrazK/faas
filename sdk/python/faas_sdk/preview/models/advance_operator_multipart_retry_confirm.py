from typing import Literal

AdvanceOperatorMultipartRetryConfirm = Literal["true"]

ADVANCE_OPERATOR_MULTIPART_RETRY_CONFIRM_VALUES: set[AdvanceOperatorMultipartRetryConfirm] = {
    "true",
}


def check_advance_operator_multipart_retry_confirm(value: str) -> AdvanceOperatorMultipartRetryConfirm:
    if value in ADVANCE_OPERATOR_MULTIPART_RETRY_CONFIRM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ADVANCE_OPERATOR_MULTIPART_RETRY_CONFIRM_VALUES!r}")
