from typing import Literal

EmailSuppressionReason = Literal["bounced", "complained", "manual"]

EMAIL_SUPPRESSION_REASON_VALUES: set[EmailSuppressionReason] = {
    "bounced",
    "complained",
    "manual",
}


def check_email_suppression_reason(value: str) -> EmailSuppressionReason:
    if value in EMAIL_SUPPRESSION_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EMAIL_SUPPRESSION_REASON_VALUES!r}")
